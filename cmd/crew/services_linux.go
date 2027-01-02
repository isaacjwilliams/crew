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
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// crewServices are the units crew host up enables and handing over disables.
var crewServices = []string{"crew-tick.timer", "crew-gardener.timer"}

// enableServices starts the crew's units now, and at every boot.
func (t tools) enableServices() { t.systemctlNow("enable") }

// disableServices stops the crew's units now, and keeps them off.
func (t tools) disableServices() { t.systemctlNow("disable") }

func (t tools) systemctlNow(action string) {
	if t.run(exec.Command("systemctl", append([]string{"--user", action, "--now"}, crewServices...)...), limit{}) != nil {
		warn("couldn't %s %s (systemctl --user)", action, strings.Join(crewServices, " "))
	}
}

// serviceEnabled: crew host up has turned the unit on here (systemctl
// is-enabled).
func (t tools) serviceEnabled(unit string) bool {
	return t.run(exec.Command("systemctl", "--user", "is-enabled", "--quiet", unit), askLimit) == nil
}

// readTickService is what systemd says of crew tick's units: whether the
// timer is on, how the service's last run went, and, when the timer will start
// it, when. A failed run's why is in its own words, from its journal lines.
// Someone waits on it, so its calls together take no longer than
// statusReadLimit: each has the time left of it, and none starts once that's
// spent.
func (c *Crew) readTickService() (tickService, error) {
	// Units crew install didn't install are off on purpose, so systemd isn't
	// asked: a machine with no user manager to ask says nothing either.
	if _, err := os.Stat(unitFile(tickTimerUnit)); err != nil {
		return tickService{off: tickTimerUnit + " isn't installed", uninstalled: true}, nil
	}
	by := time.Now().Add(statusReadLimit.after)
	read := func(args ...string) ([]byte, error) {
		l := statusReadLimit
		if l.after = time.Until(by); l.after <= 0 {
			// The zero limit would be none at all.
			return nil, timedOut{statusReadLimit}
		}
		return c.tools.output(exec.Command(args[0], args[1:]...), l)
	}
	show, err := read(append([]string{"systemctl", "--user"}, tickShow...)...)
	if err != nil {
		return tickService{}, fmt.Errorf("systemctl --user show: %w", err)
	}
	s, run, err := tickServiceOf(show)
	if err != nil {
		return s, err
	}
	if run.failed {
		// Without its lines, how it ended says why.
		lines, _ := read("journalctl", "--user", "_SYSTEMD_INVOCATION_ID="+run.invocation, "--output=cat", "--no-pager")
		s.failed = whyTickFailed(string(lines), run.ended, run.exited)
	}
	// Only a well tick, its timer on and waiting, has a next run to count down
	// to: show doesn't say when, so list-timers does.
	if s.off == "" && !s.ticking && s.failed == nil {
		timers, err := read("systemctl", "--user", "list-timers", tickTimerUnit, "--output=json")
		if err != nil {
			return s, fmt.Errorf("systemctl --user list-timers: %w", err)
		}
		if s.next, err = nextTickOf(timers); err != nil {
			return s, err
		}
	}
	return s, nil
}

// runTimersTick starts crew-tick.service, the unit the timer starts, and returns
// once its run ends: nil when it succeeded, or why it failed. systemd runs the
// tick, with the timer's PATH and limits, and what it prints goes to the journal
// with the timer's ticks' (journalctl --user -u crew-tick). It does so even when
// the timer is off, as on a machine that doesn't run the crew, where the tick
// refuses. When a run is already under way, systemd waits on it rather than
// start another.
func (c *Crew) runTimersTick() error {
	var said bytes.Buffer
	start := exec.Command("systemctl", "--user", "start", tickServiceUnit)
	start.Stderr = &said
	err := c.tools.runUnwatched(start)
	if err == nil {
		return nil
	}
	// This read and the journal's have no limit: one cut short would lose why the
	// tick failed.
	show, _ := c.tools.output(exec.Command("systemctl", "--user", "show", tickServiceUnit, "-p", tickRunProperties), limit{})
	run := tickRunOf(unitProperties(string(show)))
	if !run.failed {
		// No run failed, so systemctl couldn't start one: say why, as it did.
		if _, why := splitRefusal(said.String()); why != "" {
			return errors.New(why)
		}
		return err
	}
	lines, _ := c.tools.output(exec.Command("journalctl", "--user", "_SYSTEMD_INVOCATION_ID="+run.invocation, "--output=cat", "--no-pager"), limit{})
	return whyTickFailed(string(lines), run.ended, run.exited)
}

// servicePath is the PATH an enabled unit runs crew with: service is what runs
// (crew-tick.timer starts crew-tick.service), and fix says how to add a
// directory to it.
func (c *Crew) servicePath(unit string) (service, path, fix string) {
	service = strings.TrimSuffix(unit, filepath.Ext(unit)) + ".service"
	out, _ := c.tools.output(exec.Command("systemctl", "--user", "show", service, "-p", "Environment", "--value"), askLimit)
	for _, kv := range strings.Fields(string(out)) {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
	}
	return service, path, "add its directory to PATH: systemctl --user edit " + service
}

// userUnits is where crew install puts the crew's units.
func userUnits() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config/systemd/user")
}

func unitFile(unit string) string { return filepath.Join(userUnits(), unit) }

// installServices installs the home's systemd/ units, and removes the ones it no
// longer ships, disabling them first.
func (in *installer) installServices() error {
	say("Installing the crew's systemd units → ~/.config/systemd/user/")
	dir := userUnits()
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
		in.tools.runUnwatched(exec.Command("systemctl", "--user", "disable", "--now", filepath.Base(path)))
	})
	in.tools.runUnwatched(exec.Command("systemctl", "--user", "daemon-reload"))
	return nil
}
