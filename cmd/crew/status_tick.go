package main

// The live view's t key runs crew tick now: the command the timer runs, for
// every project. The tick is a process of its own, in a session of its own, so
// it runs to its end whatever happens to the view: q, Ctrl-C, or its terminal
// closing. What it prints goes to logs/crew-tick.log, never to the terminal the
// view draws on. While it runs, the bar says so; once it ends, the view reads
// everything again, as r does, and says why if the tick failed.

import (
	"cmp"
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

// tickLog is where a tick run from the live view writes what it prints, in the
// home. On a Mac, the timer's tick writes there too (launchd/crew-tick.plist).
const tickLog = "logs/crew-tick.log"

// errTickRunning: another tick held crew tick's lock, so none started.
var errTickRunning = errors.New("another crew tick is running")

// tickEnded: the tick t started has ended, with err nil when it succeeded.
type tickEnded struct{ err error }

// runTick runs crew tick and returns once it ends: nil when it succeeded,
// errTickRunning when another tick held the lock, or why it failed, in the
// tick's own words.
//
// It doesn't go through the call runner (calls.go), which ends every call when
// crew exits, and it runs in a session of its own, so a closed terminal's HUP
// doesn't reach it either. Its output is a file, not a pipe, so the tick never
// writes to a reader that's gone once the view has.
func (c *Crew) runTick() error {
	// crew tick takes this lock too, and when another tick holds it, it does
	// nothing and exits 0, which would leave the view nothing to say.
	if lock, err := flock(c.path(".crew-tick.lock"), 0, time.Sleep); errors.Is(err, errLocked) {
		return errTickRunning
	} else if err == nil {
		lock.Close()
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(c.path("logs"), 0o755); err != nil {
		return err
	}
	log, err := os.OpenFile(c.path(tickLog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer log.Close()
	fmt.Fprintf(log, "crew tick, run from crew status at %s\n", time.Now().Format(time.DateTime))
	from, err := log.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	tick := exec.Command(exe, "tick")
	tick.Stdout, tick.Stderr = log, log
	tick.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := tick.Run(); err != nil {
		return c.tickFailure(from, err)
	}
	return nil
}

// tickFailure says why the tick that wrote tickLog from offset from failed:
// its last line, which is crew's error, or err when it wrote nothing.
func (c *Crew) tickFailure(from int64, err error) error {
	log, readErr := os.ReadFile(c.path(tickLog))
	if readErr != nil || int64(len(log)) < from {
		return err
	}
	_, why := splitRefusal(string(log[from:]))
	return errors.New(cmp.Or(strings.TrimSpace(why), err.Error()))
}

// tickNow runs crew tick in the background, unless the tick t started last is
// still running.
func (m *liveStatus) tickNow() tea.Cmd {
	if m.ticking {
		m.say("the tick t started is still running")
		return nil
	}
	m.ticking = true
	tick := m.feed.tick
	return func() tea.Msg { return tickEnded{tick()} }
}

// tickEnded reads everything again once the tick has ended, so the view shows
// what it changed, and says why when it failed. A tick that never started,
// since another was running, changed nothing to read.
func (m *liveStatus) tickEnded(err error) tea.Cmd {
	m.ticking = false
	switch {
	case errors.Is(err, errTickRunning):
		m.say("another crew tick is running, so t started none")
		return nil
	case err != nil:
		m.say("crew tick failed: " + err.Error())
	}
	return m.refresh()
}
