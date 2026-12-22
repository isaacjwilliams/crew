package main

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The user ends a task by merging its PR, in a step that has the machine's
// Merged move or one that doesn't, or by abandoning it.
var endings = map[string]struct {
	step worker.Step
	to   Status
	move string
	why  string
}{
	"a merge during a review":            {worker.Reviewing{Review: 1}, Merged, "Merged", "the task was merged"},
	"a merge as it gathers its evidence": {worker.GatheringEvidence{}, Merged, "Merged", "the task was merged"},
	"an abandon":                         {worker.AddressingObserver{}, Abandoned, "Abandon", "the task was abandoned"},
}

// callsUnread lets the driver make the calls of steps whose readings are still
// to come, for a test whose calls never return.
func callsUnread(t *testing.T) {
	t.Helper()
	read := readingOf
	t.Cleanup(func() { readingOf = read })
	readingOf = func(worker.Step) reading {
		return func(json.RawMessage) (returned, error) { return returned{}, errors.New("no reading yet") }
	}
}

// Once the user ends a task, its call is ended, by its own driver or by the one
// that picks the call up, then the task makes its last move. Nothing it
// returned counts, and it never runs again.
func TestDriverEndsTheCallOfATaskThatsOver(t *testing.T) {
	for name, end := range endings {
		for _, driver := range []string{"its driver alive", "its driver dead"} {
			t.Run(name+", "+driver, func(t *testing.T) {
				f := newTestCrew(t, "git")
				allowGroups(t)
				watchSoon(t)
				callsUnread(t)
				task := f.taskAt(t, end.step)
				a := watched(t, agenttest.Holds())
				over := func() {
					waitForGroup(t, a.started[0].Group)
					add(t, task, Record{Payload: &StatusChanged{To: end.to}})
				}
				if driver == "its driver dead" {
					f.driveUntilDead(t, task, a, func() { waitForGroup(t, a.started[0].Group) })
					over()
				} else {
					a.during = over
				}
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, a.started[0].Prompt}})
				if ended := callEnds(t, task)[0]; ended.Why != end.why || ended.Died {
					t.Errorf("the call ended %+v, want it cut short since %s", ended, end.why)
				}
				if pids, err := a.started[0].Group.Running(); err != nil || len(pids) > 0 {
					t.Errorf("processes %v of the call still run (%v)", pids, err)
				}
				wantMoves(t, task, end.move)

				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				if len(a.started) != 1 {
					t.Errorf("a driver started later made another call")
				}
			})
		}
	}
}

// A call that returned as the user merged its PR makes no move, and crew does
// none of its work: a push, say, would bring back a branch GitHub deleted.
func TestDriverDropsTheReturnOfATaskThatsOver(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundOne))
	a.exit = func(err error) error {
		add(t, task, Record{Payload: &StatusChanged{To: Merged}})
		return err
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(worker.Observing{})}})
	wantMoves(t, task, "Merged")
}

// A task the user ends where it makes no call makes its last move at the next
// driver, with no call, even once crew cleanup has removed its worktree.
func TestDriverMakesTheLastMoveOfATaskWithNoCall(t *testing.T) {
	stopped, blocked := worker.Stop(worker.Observing{}), worker.Asked(worker.Observing{}, "aaaaaaaa")
	for name, c := range map[string]struct {
		step    worker.Step
		to      Status
		cleaned bool
		move    string
	}{
		"a merge of a stopped task":               {stopped, Merged, false, "Merged"},
		"an abandon of a stopped task":            {stopped, Abandoned, false, "Abandon"},
		"a merge while a question waits":          {blocked, Merged, false, "Merged"},
		"a merge whose worktree crew has removed": {worker.Observing{}, Merged, true, "Merged"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step)
			add(t, task, Record{Payload: &StatusChanged{To: c.to}})
			if c.cleaned {
				if err := os.RemoveAll(task.Worktree()); err != nil {
					t.Fatal(err)
				}
			}
			a := watched(t)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if len(a.started) > 0 {
				t.Errorf("the driver made a call")
			}
			wantMoves(t, task, c.move)
		})
	}
}

// A task the user ends just before its next call starts makes its last move
// instead.
func TestDriverStartsNoCallForATaskThatsJustOver(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t)
	// Asking for the prompt comes after the driver has looked where the task is.
	err := f.drive(task, a, func(worker.Caller) string {
		add(t, task, Record{Payload: &StatusChanged{To: Abandoned}})
		return testPrompt("observing")
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls := callsMade(t, task, a); len(calls) > 0 {
		t.Errorf("the driver made the calls %q", calls)
	}
	wantMoves(t, task, "Abandon")
}

// A call whose driver died may be left in a stopped task that the user then
// merges or abandons: that's why it ended, and the task makes its last move.
func TestDriverEndsTheLeftCallOfAStoppedTaskThatsOver(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Exits())
	f.driveUntilDead(t, task, a, func() { <-a.exited })
	f.enter(t, task, worker.Stop(worker.Observing{}))
	add(t, task, Record{Payload: &StatusChanged{To: Merged}})
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	ends := callEnds(t, task)
	want := CallEnded{Call: ends[0].Call, Outcome: callCutShort, Why: "the task was merged", Usage: agent.Usage{}}
	if len(ends) != 1 || !reflect.DeepEqual(*ends[0], want) {
		t.Errorf("the call ended %+v, want %+v", *ends[0], want)
	}
	wantMoves(t, task, "dispatch", "Merged")
}
