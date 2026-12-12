package main

// The live view's t key runs crew tick now: the tick the timer runs, for every
// project. Each system runs it as it runs the timer's (runTimersTick, in
// services_linux.go and services_darwin.go): systemd on Linux, crew itself on a
// Mac. Either way it runs to its end whatever happens to the view: q, Ctrl-C,
// or its terminal closing. What it prints goes where the timer's tick writes,
// never to the terminal the view draws on. While it runs, the bar says so; once
// it ends, the view reads everything again, as r does, and says why if the tick
// failed.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
)

// tickLog is where a Mac's tick writes what it prints, in the home: the timer's
// (launchd/crew-tick.plist) and the one t runs (runTickToLog).
const tickLog = "logs/crew-tick.log"

// errTickRunning: another tick held crew tick's lock, so none started.
var errTickRunning = errors.New("another crew tick is running")

// tickRan: the tick t started has ended, with err nil when it succeeded.
type tickRan struct{ err error }

// runTick runs the timer's tick now and returns once it ends: nil when it
// succeeded, errTickRunning when another tick held the lock, or why it failed,
// in the tick's own words.
func (c *Crew) runTick() error {
	// Only so the view can say another tick is running: crew tick takes this
	// lock itself, and when another tick holds it, it does nothing and exits 0.
	// A tick that starts between this look and ours still runs alone. Any other
	// error is left to crew tick, which says why it couldn't take the lock.
	if lock, err := flock(c.path(".crew-tick.lock"), 0, time.Sleep); errors.Is(err, errLocked) {
		return errTickRunning
	} else if err == nil {
		lock.Close()
	}
	return c.runTimersTick()
}

// runTickToLog runs the home's bin/crew tick, as a Mac's timer does, with its
// output appended to logs/crew-tick.log, where the timer's goes, and returns
// once it ends: nil when it succeeded, or why it failed. It leaves out the
// timer's --service: launchd doesn't run this tick, so it doesn't show that
// the service ticks.
//
// It runs the home's bin/crew, as the timer does, so a view opened before crew
// upgrade runs the new version's tick: the upgrade removes the binary the view
// runs. It doesn't go through the call runner (calls.go), which ends every call
// when crew exits, and it runs in a session of its own, so a closed terminal's HUP
// doesn't reach it either. Its output is a file, not a pipe, so the tick never
// writes to a reader that's gone once the view has.
func (c *Crew) runTickToLog() error {
	if err := os.MkdirAll(c.path("logs"), 0o755); err != nil {
		return err
	}
	log, err := os.OpenFile(c.path(tickLog), os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer log.Close()
	fmt.Fprintf(log, "crew tick, run from crew status at %s\n", time.Now().Format(time.DateTime))
	// Where this run's lines start: the log is only appended to.
	runStart, err := log.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	tick := exec.Command(c.path("bin/crew"), "tick")
	tick.Stdout, tick.Stderr = log, log
	tick.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err = tick.Run()
	if err == nil {
		return nil
	}
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return err
	}
	// The tick wrote through log's own offset, so that's where its lines end,
	// whatever another tick has appended to the file since. An offset before
	// the run's start means someone emptied the log while the tick ran, so
	// where its lines start is lost.
	runEnd, seekErr := log.Seek(0, io.SeekCurrent)
	if seekErr != nil || runEnd < runStart {
		return err
	}
	lines := make([]byte, runEnd-runStart)
	if _, readErr := log.ReadAt(lines, runStart); readErr != nil {
		return err
	}
	return whyTickFailed(string(lines), err, exit.Exited())
}

// whyTickFailed says why a tick that failed did, from the lines it printed and
// how it ended. A tick that exits with an error says why in its last line:
// crew's own "crew: <why>", or the message of a tool it ran, such as git's.
// When it didn't exit (it was killed), said nothing, or panicked, whose last line
// is an indented line of its stack trace, the why is how it ended.
func whyTickFailed(lines string, ended error, exited bool) error {
	if !exited {
		return ended
	}
	_, why := splitRefusal(lines)
	if strings.TrimSpace(why) == "" || strings.TrimLeft(why, " \t") != why {
		return ended
	}
	return errors.New(why)
}

// tickNow runs crew tick in the background, unless the tick t started last is
// still running.
func (m *liveStatus) tickNow() tea.Cmd {
	if m.runningTick {
		m.say("the tick t started is still running")
		return nil
	}
	m.runningTick = true
	tick := m.feed.tick
	return func() tea.Msg { return tickRan{tick()} }
}

// afterTick reads everything again once the tick has ended, so the view shows
// what it changed, and says why when it failed. A tick that never started,
// since another was running, changed nothing to read.
func (m *liveStatus) afterTick(err error) tea.Cmd {
	m.runningTick = false
	switch {
	case errors.Is(err, errTickRunning):
		m.say("another crew tick is running, so t started none")
		return nil
	case err != nil:
		m.say("crew tick failed: " + err.Error())
	}
	return m.refresh()
}
