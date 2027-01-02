package main

import (
	"errors"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// tickHome is a home whose bin/crew marks that it ran, in bin/ran, and then
// runs this test binary, which runs crew's steps as runAsStep says.
func tickHome(t *testing.T) *Crew {
	t.Helper()
	c := &Crew{Home: t.TempDir()}
	exe, err := os.Executable()
	if err == nil {
		err = os.Mkdir(c.path("bin"), 0o755)
	}
	if err == nil {
		err = os.WriteFile(c.path("bin/crew"), []byte("#!/bin/sh\ntouch \"${0%/*}/ran\"\nexec '"+exe+"' \"$@\"\n"), 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// On a Mac, t runs the home's bin/crew tick, the timer's command, for every
// project, so a view opened before crew upgrade, which removes the binary the
// view runs, runs the new version's tick. It runs in a session of its own, so
// it leads a process group of its own, which a closed terminal's HUP to the
// view's group doesn't reach. (The test checks the group: a Mac's ps can't show
// a session.) What it prints, warnings included, goes to the home's
// logs/crew-tick.log, under a line naming the run, and none of it to crew's own
// stdout or stderr, which the view's terminal shows.
func TestRunTickToLogRunsTheTimersTickOffTheScreen(t *testing.T) {
	c := tickHome(t)
	steps := recordSteps(t)
	stepDoes(t, `echo "001-task: dispatched"; echo "crew: couldn't push the ledger to origin; the next tick tries again" >&2; ps -o pid= -o pgid= -p $PPID >`+c.path("group"))
	said := watchTerminal(t)
	err := c.runTickToLog()
	if out := said(); out != "" {
		t.Errorf("the tick wrote over the view:\n%s", out)
	}
	if err != nil {
		t.Errorf("a tick that succeeded gave %v", err)
	}
	if got := steps(); !slices.Equal(got, []string{"tick"}) {
		t.Errorf("t ran crew %q, want the timer's crew tick, once", got)
	}
	if _, err := os.Stat(c.path("bin/ran")); err != nil {
		t.Errorf("t didn't run the home's bin/crew: %v", err)
	}
	group, _ := os.ReadFile(c.path("group"))
	if ids := strings.Fields(string(group)); len(ids) != 2 || ids[0] != ids[1] {
		t.Errorf("the tick's pid and process group are %q, want a group it leads", group)
	}
	log, _ := os.ReadFile(c.path(tickLog))
	want := "crew tick, run from crew status at "
	if lines := strings.Split(strings.TrimSpace(string(log)), "\n"); len(lines) != 3 || !strings.HasPrefix(lines[0], want) ||
		lines[1] != "001-task: dispatched" || lines[2] != "crew: couldn't push the ledger to origin; the next tick tries again" {
		t.Errorf("%s holds\n%s\nwant a line naming the run, then what the tick printed", tickLog, log)
	}
}

// A tick that exits with an error says why in its last line, crew's or a
// tool's, as git's is when crew passes git's failure on. A tick crew stopped
// at its limit says so last, after whatever its sync had said. A tick that was
// killed, said nothing or panicked gives how it ended.
func TestWhyTickFailed(t *testing.T) {
	why := "crew runs on tower; this machine can only read"
	for _, tc := range []struct {
		name, lines, ended string
		exited             bool
		want               string
	}{
		{"said why", "synced\ncrew: " + why + "\n", "exit status 1", true, why},
		{"was stopped at crew's limit mid-sync", "crew: 001-other: couldn't read https://github.com/o/r/pull/7\ncrew: crew tick ran past its 30m limit, so crew stopped it, with 'crew sync', 'gh pr view https://github.com/o/r/pull/12 --json state,isDr…'\n", "exit status 1", true,
			"crew tick ran past its 30m limit, so crew stopped it, with 'crew sync', 'gh pr view https://github.com/o/r/pull/12 --json state,isDr…'"},
		{"git said why", "synced\nfatal: a branch named 'lost/tower' already exists\n", "exit status 128", true, "fatal: a branch named 'lost/tower' already exists"},
		{"said nothing", "", "exit status 3", true, "exit status 3"},
		{"said only a blank line", "\n", "exit status 3", true, "exit status 3"},
		{"was killed", "001-task: dispatched\n", "signal: killed", false, "signal: killed"},
		{"panicked", "panic: boom\n\ngoroutine 1 [running]:\nmain.main()\n\t/crew/cmd_tick.go:2 +0x25\n", "exit status 2", true, "exit status 2"},
	} {
		if err := whyTickFailed(tc.lines, errors.New(tc.ended), tc.exited); err == nil || err.Error() != tc.want {
			t.Errorf("a tick that failed and %s gave %v, want %q", tc.name, err, tc.want)
		}
	}
}

// On a Mac, why a tick failed comes from its own lines in crew-tick.log, not
// an earlier run's or a line another writer appends later, and from how it
// ended: its exit, or the signal that killed it. When someone empties the log
// while the tick runs, how it ended is all there is to give.
func TestRunTickToLogSaysWhyTheTickFailed(t *testing.T) {
	c := tickHome(t)
	recordSteps(t)
	why := "crew runs on tower; this machine can only read"
	for _, tc := range []struct{ name, does, want string }{
		{"said why, then another tick wrote", `echo "crew: ` + why + `" >&2; echo "another crew tick is running" >>` + c.path(tickLog) + `; exit 1`, why},
		{"said nothing", "exit 3", "exit status 3"},
		{"was killed", "echo 001-task: dispatched; kill -9 $PPID", "signal: killed"},
		{"said why in a log someone emptied as it ran", `: >` + c.path(tickLog) + `; echo "crew: ` + why + `"; exit 1`, "exit status 1"},
	} {
		stepDoes(t, tc.does)
		if err := c.runTickToLog(); err == nil || err.Error() != tc.want {
			t.Errorf("a tick that failed and %s gave %v, want %q", tc.name, err, tc.want)
		}
	}
}

// While another tick holds crew tick's lock, t starts none and says so. PATH
// holds nothing, so a tick t tried to start through systemctl fails rather than
// start the real unit; steps sees a tick only a Mac starts, through bin/crew.
func TestRunTickStartsNoTickWhileAnotherHoldsItsLock(t *testing.T) {
	c := tickHome(t)
	steps := recordSteps(t)
	onlyOnPath(t)
	lock, err := flock(c.path(".crew-tick.lock"), 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := c.runTick(); !errors.Is(err, errTickRunning) {
		t.Errorf("with the lock held, runTick gave %v, want errTickRunning", err)
	}
	if got := steps(); got != nil {
		t.Errorf("with the lock held, t ran crew %q", got)
	}
}

// readCounts counts the reads a view's feed makes, and its ticks.
type readCounts struct {
	pulls, sessions, branches, prs, timer, builds, ticks atomic.Int32
}

// reads are the counts of the pull and the reads that r asks for.
func (n *readCounts) reads() [5]int32 {
	return [5]int32{n.pulls.Load(), n.sessions.Load(), n.branches.Load(), n.prs.Load(), n.timer.Load()}
}

// countingView is the live view of p in statusLedger, with a feed that counts
// what it reads and runs its tick with tick. Its clock stands still, so it
// reads again only when asked to.
func countingView(t *testing.T, tick func() error) (*liveStatus, *readCounts) {
	t.Helper()
	r := readReport(statusLedger(t), "p")
	n := &readCounts{}
	m := newLiveStatus(statusFeed{
		pullLedger:   func() { n.pulls.Add(1) },
		listSessions: func() *sessionList { n.sessions.Add(1); return nil },
		readBranches: func() branchReads { n.branches.Add(1); return nil },
		readPRs:      func() prReads { n.prs.Add(1); return nil },
		readTick:     func() *tickRead { n.timer.Add(1); return &tickRead{} },
		build:        func(statusReads) (statusReport, error) { n.builds.Add(1); return r, nil },
		tick:         func() error { n.ticks.Add(1); return tick() },
	})
	m.now = func() time.Time { return tenOClock }
	settle(m, m.Init())
	return m, n
}

// While the tick t started runs, the bar says so and the other keys work. t
// again starts no second tick, and says why.
func TestLiveStatusSaysATickIsRunningAndKeepsTakingKeys(t *testing.T) {
	end := make(chan error)
	m, n := countingView(t, func() error { return <-end })
	msgs := make(chan tea.Msg)
	inBackground(press(m, "t"), msgs)
	if bar := m.bar(); !strings.Contains(bar, ", tick running") {
		t.Errorf("while the tick runs, the bar says %q", bar)
	}
	cursor := m.cursor
	if press(m, "down"); m.cursor != cursor+1 {
		t.Errorf("while the tick runs, down left the cursor on line %d", m.cursor)
	}
	if cmd := press(m, "t"); cmd != nil {
		t.Error("t again, while the tick runs, gave the view something to run")
	}
	if want := "the tick t started is still running"; m.said != want {
		t.Errorf("t again, while the tick runs, says %q, want %q", m.said, want)
	}
	end <- nil
	settle(m, func() tea.Msg { return next(t, msgs) })
	if ticks := n.ticks.Load(); ticks != 1 {
		t.Errorf("t ran %d ticks, want 1", ticks)
	}
	if bar := m.bar(); strings.Contains(bar, "tick running") {
		t.Errorf("once the tick has ended, the bar still says %q", bar)
	}
}

// Once the tick ends, the view reads everything again, as r does, and builds
// what it read, with no key pressed. A tick that succeeded adds nothing to
// say; one that failed says why.
func TestLiveStatusReadsEverythingAgainOnceTheTickEnds(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		says string
	}{
		{"succeeded", nil, ""},
		{"failed", errors.New("crew runs on tower; this machine can only read"), "crew tick failed: crew runs on tower; this machine can only read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, n := countingView(t, func() error { return tc.err })
			before, builds := n.reads(), n.builds.Load()
			settle(m, press(m, "t"))
			if want := [5]int32{before[0] + 1, before[1] + 1, before[2] + 1, before[3] + 1, before[4] + 1}; n.reads() != want {
				t.Errorf("after the tick, the view pulled and read %v times, want %v: each once more", n.reads(), want)
			}
			if n.builds.Load() <= builds {
				t.Error("after the tick, the view built no report from what it read")
			}
			if m.said != tc.says {
				t.Errorf("after a tick that %s, the view says %q, want %q", tc.name, m.said, tc.says)
			}
		})
	}
}

// When another tick holds the lock, the view says so, and reads nothing
// again: no tick ran to change anything.
func TestLiveStatusSaysWhenAnotherTickIsRunning(t *testing.T) {
	m, n := countingView(t, func() error { return errTickRunning })
	before := n.reads()
	settle(m, press(m, "t"))
	if want := "another crew tick is running, so t started none"; m.said != want {
		t.Errorf("with another tick running, t says %q, want %q", m.said, want)
	}
	if n.reads() != before {
		t.Errorf("with another tick running, t read %v times, want %v", n.reads(), before)
	}
	if m.runningTick {
		t.Error("with another tick running, the view still says its own is")
	}
}
