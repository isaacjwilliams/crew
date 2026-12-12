package main

// The crew's services on Linux: systemd user units, installed in
// ~/.config/systemd/user/ from the home's systemd/. These functions are the only
// place crew runs systemctl for its services; package proc runs it for a
// group's scope. services_darwin.go has the same ones for launchd.
// Callers use the names in crewServices only to pass back to these functions.

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// crewServices are the units crew host up enables and handing over disables.
var crewServices = []string{"crew-tick.timer", "crew-gardener.timer"}

// enableServices starts the crew's units now, and at every boot.
func enableServices() { systemctlNow("enable") }

// disableServices stops the crew's units now, and keeps them off.
func disableServices() { systemctlNow("disable") }

func systemctlNow(action string) {
	if exec.Command("systemctl", append([]string{"--user", action, "--now"}, crewServices...)...).Run() != nil {
		warn("couldn't %s %s (systemctl --user)", action, strings.Join(crewServices, " "))
	}
}

// serviceEnabled: crew host up has turned the unit on here (systemctl
// is-enabled).
func serviceEnabled(unit string) bool {
	return exec.Command("systemctl", "--user", "is-enabled", "--quiet", unit).Run() == nil
}

// readTickTimer is what systemd says of crew tick's timer: whether it's on,
// and when it starts the tick next.
func readTickTimer() (tickTimer, error) {
	const unit = "crew-tick.timer"
	out, err := outputWithin(exec.Command("systemctl", "--user", "list-timers", "--state=active", unit, "--output=json"), statusReadLimit)
	if err != nil {
		return tickTimer{}, fmt.Errorf("systemctl --user list-timers: %w", err)
	}
	return tickTimerOf(out, unit)
}

// thisSystem: Linux keeps no time of the machine's last wake, only how long it
// has slept since it booted.
var thisSystem = tickSystem{timer: readTickTimer, sleepCountedFrom: bootTime, slept: sleptSinceBoot}

// bootTime is when this machine booted, or zero if the kernel won't say.
func bootTime() time.Time {
	sinceBoot := clock(7) // CLOCK_BOOTTIME
	if sinceBoot == 0 {
		return time.Time{}
	}
	return time.Now().Add(-sinceBoot)
}

// sleptSinceBoot is how long this machine has slept since it booted: the
// kernel's CLOCK_BOOTTIME counts time asleep, and its CLOCK_MONOTONIC doesn't.
// It's zero if the kernel won't say.
func sleptSinceBoot() time.Duration {
	awake, sinceBoot := clock(1), clock(7) // CLOCK_MONOTONIC, CLOCK_BOOTTIME
	if awake == 0 || sinceBoot == 0 {
		return 0
	}
	return sinceBoot - awake
}

// clock reads the kernel's clock id, or 0 if it can't. Go's own time keeps
// CLOCK_MONOTONIC from its callers, and has no CLOCK_BOOTTIME.
func clock(id uintptr) time.Duration {
	var ts syscall.Timespec
	if _, _, errno := syscall.Syscall(syscall.SYS_CLOCK_GETTIME, id, uintptr(unsafe.Pointer(&ts)), 0); errno != 0 {
		return 0
	}
	return time.Duration(ts.Nano())
}

// runTimersTick starts crew-tick.service, the unit the timer starts, and returns
// once its run ends: nil when it succeeded, or why it failed. systemd runs the
// tick, with the timer's PATH and limits, and what it prints goes to the journal
// with the timer's ticks' (journalctl --user -u crew-tick). It does so even when
// the timer is off, as on a machine that doesn't run the crew, where the tick
// refuses. When a run is already under way, systemd waits on it rather than
// start another.
func (c *Crew) runTimersTick() error {
	const unit = "crew-tick.service"
	var said bytes.Buffer
	start := exec.Command("systemctl", "--user", "start", unit)
	start.Stderr = &said
	err := start.Run()
	if err == nil {
		return nil
	}
	show, _ := exec.Command("systemctl", "--user", "show", unit, "-p", "ActiveState,Result,ExecMainStatus,InvocationID").Output()
	run := tickRunOf(show)
	if !run.failed {
		// No run failed, so systemctl couldn't start one: say why, as it did.
		if _, why := splitRefusal(said.String()); why != "" {
			return errors.New(why)
		}
		return err
	}
	lines, _ := exec.Command("journalctl", "--user", "_SYSTEMD_INVOCATION_ID="+run.invocation, "--output=cat", "--no-pager").Output()
	return whyTickFailed(string(lines), run.ended, run.exited)
}

// servicePath is the PATH an enabled unit runs crew with: service is what runs
// (crew-tick.timer starts crew-tick.service), and fix says how to add a
// directory to it.
func (c *Crew) servicePath(unit string) (service, path, fix string) {
	service = strings.TrimSuffix(unit, filepath.Ext(unit)) + ".service"
	out, _ := exec.Command("systemctl", "--user", "show", service, "-p", "Environment", "--value").Output()
	for _, kv := range strings.Fields(string(out)) {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	return service, path, "add its directory to PATH: systemctl --user edit " + service
}

// installServices installs the home's systemd/ units, and removes the ones it no
// longer ships, disabling them first.
func (in *installer) installServices() error {
	say("Installing the crew's systemd units → ~/.config/systemd/user/")
	dir := filepath.Join(in.home, ".config/systemd/user")
	// The units name ~/crew, the usual home. Only a home elsewhere needs its path
	// written into them.
	custom := in.Home != filepath.Join(in.home, "crew")
	units, _ := filepath.Glob(in.path("systemd", "*"))
	for _, f := range units {
		var content []byte
		if strings.HasSuffix(f, ".service") && custom {
			content = renderUnit(f, in.Home)
		}
		if err := in.installContent("systemd", f, content, filepath.Join(dir, filepath.Base(f))); err != nil {
			return err
		}
	}
	in.prune("systemd", dir, func(path string) {
		exec.Command("systemctl", "--user", "disable", "--now", filepath.Base(path)).Run()
	})
	exec.Command("systemctl", "--user", "daemon-reload").Run()
	return nil
}
