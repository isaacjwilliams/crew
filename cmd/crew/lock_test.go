package main

import (
	"slices"
	"testing"
	"time"
)

// A command waits about 30 seconds for the ledger lock another command holds,
// then gives up.
func TestTakeLockGivesUpAfterThirtySeconds(t *testing.T) {
	fakes := newFakes(t)
	c := &Crew{Home: t.TempDir(), tools: tools{toolset: fakes}}
	held, err := flock(c.path(".crew.lock"), 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := c.takeLock(); err == nil || err.Error() != "ledger is locked by another crew command" {
		t.Errorf("takeLock = %v, want it to give up", err)
	}
	if fakes.slept != 30*time.Second {
		t.Errorf("takeLock waited %v, want 30s", fakes.slept)
	}
}

// Work beside c's own waits for the ledger lock while c holds it, and has it once
// c lets go.
func TestWithOwnLockTakesTurnsAtTheLedgerLock(t *testing.T) {
	c := &Crew{Home: t.TempDir(), tools: tools{toolset: newFakes(t)}}
	if err := c.takeLock(); err != nil {
		t.Fatal(err)
	}
	beside := c.withOwnLock()
	if err := beside.takeLock(); err == nil {
		t.Error("the work beside took the lock while c held it")
	}
	c.unlock()
	if err := beside.takeLock(); err != nil {
		t.Errorf("takeLock once c let go = %v, want the lock", err)
	}
	beside.unlock()
}

// logMeanwhile runs crew log on the task as another crew command would, while
// the test holds one of crew's calls to the network, a session or a hook. It
// fails t unless that command took the ledger lock at once, and gives back a
// func, for once crew's command has ended, that fails t unless the line it
// logged is still in the task's Log.
func (f testCrew) logMeanwhile(t *testing.T, task Task) (landed func()) {
	t.Helper()
	fakes := newFakes(t)
	other := &Crew{Home: f.Home, Settings: f.Settings, Host: f.Host, tools: tools{toolset: fakes}}
	const line = "logged while crew waited"
	err := cmdLog(other, []string{task.ID(), line})
	other.unlock()
	if err != nil || fakes.slept != 0 {
		t.Errorf("crew log while crew waited = %v, after %v waiting for the ledger lock; want it to take the lock at once", err, fakes.slept)
	}
	return func() {
		t.Helper()
		if !logged(task, line) {
			t.Errorf("the task's Log lost %q, which another crew command logged while crew waited", line)
		}
	}
}

// logged says whether the task's Log has an entry that says msg.
func logged(task Task, msg string) bool {
	return slices.ContainsFunc(task.LogEntries(), func(e logEntry) bool { return e.msg == msg })
}
