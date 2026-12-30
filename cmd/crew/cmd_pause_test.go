package main

import (
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestResumeLeavesItsCallerHoldingTheLedgerLock(t *testing.T) {
	f := newTestCrew(t, "git")
	pause(t, f, "p")
	p, err := f.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.lock(); err != nil {
		t.Fatal(err)
	}
	defer f.unlock()
	if err := f.Crew.resume([]*Project{p}); err != nil {
		t.Fatal(err)
	}
	if _, err := flock(f.path(".crew.lock"), 0, nil); !errors.Is(err, errLocked) {
		t.Errorf("another command taking the ledger lock got %v, want %v", err, errLocked)
	}
}

// duringTheWait runs do once, while crew pause waits for the turns to end: as it
// first lists the sessions with the project p marked paused. It can't use onSleep,
// since crew pause waits on the real clock.
func (f testCrew) duringTheWait(do func()) {
	var once sync.Once
	f.fakes.onRun = func(args []string) {
		if slices.Equal(args[:2], []string{"claude", "agents"}) && isFile(f.path("projects", "p", "paused")) {
			once.Do(do)
		}
	}
}

// pausing runs crew pause on the project p, with flags, and returns what crew said
// and the claude jobs it stopped.
func (f testCrew) pausing(t *testing.T, flags ...string) (said string, stopped []string, err error) {
	t.Helper()
	said, err = runCrew(t, f.Crew, append([]string{"pause", "--project", "p"}, flags...)...)
	for _, cmd := range f.fakes.ran {
		if job, ok := strings.CutPrefix(cmd, "claude stop "); ok {
			stopped = append(stopped, job)
		}
	}
	return said, stopped, err
}

// crew pause marks the goal of a goal lead mid-turn interrupted, waits for it, and
// stops it once the wait is over. An idle goal lead is left alone.
func TestPauseStopsAGoalLeadStillMidTurnAfterTheWait(t *testing.T) {
	f := newTestCrew(t, "git")
	f.Settings["WRAP_UP_SECONDS"] = "1"
	busy := f.goalLed(t, "001-busy", GoalRunning, busyLead("g1"))
	left := f.goalLed(t, "002-idle", GoalRunning, idleLead("g2"))
	marked := false
	f.duringTheWait(func() { marked = busy.Get("interrupted") != "" })

	said, stopped, err := f.pausing(t)
	if err != nil {
		t.Fatal(err)
	}
	if want := "waiting up to 1 second for 1 session(s) to wrap up: goal 001-busy\nstopped 1 session(s): goal 001-busy\n"; !strings.Contains(said, want) {
		t.Errorf("crew pause said\n%s\nwant\n%s", said, want)
	}
	if !marked {
		t.Error("the goal wasn't marked interrupted while crew pause waited")
	}
	if !slices.Equal(stopped, []string{"g1"}) {
		t.Errorf("crew pause stopped %q, want g1 alone", stopped)
	}
	if got := lastLineOf(t, busy.Path, "## Log"); !strings.HasSuffix(got, "stopped by crew pause before it ended its turn") {
		t.Errorf("the goal's Log ends %q, want why its goal lead was stopped", got)
	}
	if got := left.Get("interrupted"); got != "" {
		t.Errorf("the idle goal lead's goal was marked interrupted at %s", got)
	}
}

// A goal lead whose turn ends during the wait needs no stop, and one whose project
// is resumed goes on.
func TestPauseStopsNoGoalLeadThatNeedsNoStopAfterTheWait(t *testing.T) {
	for says, meanwhile := range map[string]func(t *testing.T, f testCrew){
		"goal 001-g ended its turn": func(t *testing.T, f testCrew) {
			f.fakes.change(func() { f.fakes.claude.Jobs[0] = idleLead("g1") })
		},
		"p was resumed; goal 001-g goes on": func(t *testing.T, f testCrew) { unpause(t, f, "p") },
	} {
		t.Run(says, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.Settings["WRAP_UP_SECONDS"] = "1"
			f.goalLed(t, "001-g", GoalRunning, busyLead("g1"))
			f.duringTheWait(func() { meanwhile(t, f) })

			said, stopped, err := f.pausing(t)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(said, "\n"+says+"\n") {
				t.Errorf("crew pause said\n%s\nwant %q", said, says)
			}
			if len(stopped) > 0 {
				t.Errorf("crew pause stopped %q, want none", stopped)
			}
		})
	}
}

// A goal lead that crew can't stop is named, and nothing is logged as if it had
// stopped.
func TestPauseNamesAGoalLeadThatDoesntStop(t *testing.T) {
	f := newTestCrew(t, "git")
	f.Settings["WRAP_UP_SECONDS"] = "0"
	stuck := busyLead("g1")
	stuck.Stuck = true
	g := f.goalLed(t, "001-g", GoalRunning, stuck)
	log := g.Section("## Log")

	said, _, err := f.pausing(t)
	if want := "1 session(s) didn't stop: goal 001-g; stop them in claude agents"; err == nil || err.Error() != want {
		t.Errorf("crew pause said %v, want %q", err, want)
	}
	if strings.Contains(said, "stopped") || g.Section("## Log") != log {
		t.Errorf("crew pause said\n%s\nand logged\n%s\nwant neither to say it stopped", said, g.Section("## Log"))
	}
}

// crew pause --force stops every goal lead with an open process at once, idle or
// not. It marks their goals interrupted, but for one that's over: nothing will
// carry that work on.
func TestForcedPauseStopsEveryOpenGoalLead(t *testing.T) {
	f := newTestCrew(t, "git")
	busy := f.goalLed(t, "001-busy", GoalRunning, busyLead("g1"))
	idle := f.goalLed(t, "002-idle", GoalRunning, idleLead("g2"))
	over := f.goalLed(t, "003-over", GoalAbandoned, busyLead("g3"))

	said, stopped, err := f.pausing(t, "--force")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(said, "waiting") {
		t.Errorf("crew pause --force said\n%s\nwant no wait", said)
	}
	if !slices.Equal(stopped, []string{"g1", "g2", "g3"}) {
		t.Errorf("crew pause --force stopped %q, want all three", stopped)
	}
	for g, interrupted := range map[Goal]bool{busy: true, idle: true, over: false} {
		if got := lastLineOf(t, g.Path, "## Log"); !strings.HasSuffix(got, "stopped by crew pause --force") {
			t.Errorf("%s's Log ends %q, want why its goal lead was stopped", g.ID(), got)
		}
		if got := g.Get("interrupted") != ""; got != interrupted {
			t.Errorf("%s is marked interrupted: %v, want %v", g.ID(), got, interrupted)
		}
	}
}

// What a goal lead left running in its checkout outlives its process, so crew pause
// --force ends that, whether it stops the goal lead or finds it closed.
func TestForcedPauseEndsWhatAGoalLeadLeftRunning(t *testing.T) {
	for name, lead := range map[string]fakeJob{"stopped": idleLead("g1"), "already closed": closedLead("g1")} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			g := f.goalLed(t, "001-g", GoalRunning, lead)
			checkout := t.TempDir()
			if err := g.Set("checkout", checkout); err != nil {
				t.Fatal(err)
			}
			exited := startIn(t, checkout, "exec "+sleepPath+" 60")

			if _, _, err := f.pausing(t, "--force"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
			case <-time.After(10 * time.Second):
				t.Error("the process it left in its checkout still runs")
			}
		})
	}
}
