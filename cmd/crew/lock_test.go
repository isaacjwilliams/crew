package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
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

// A look at a lock sees who holds it, and changes nothing: it makes no lock file, and
// another look at the same moment isn't taken for a holder.
func TestALookAtALockOnlyLooks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	shownHeld := func() bool {
		t.Helper()
		held, err := flocked(path)
		if err != nil {
			t.Fatal(err)
		}
		return held
	}
	if shownHeld() {
		t.Error("a lock nobody has taken shows as held")
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the look left a lock file (%v), want none", err)
	}
	held, err := flock(path, 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	if !shownHeld() {
		t.Error("a held lock shows as free")
	}
	held.Close()
	look, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer look.Close()
	if err := syscall.Flock(int(look.Fd()), syscall.LOCK_SH); err != nil {
		t.Fatal(err)
	}
	if shownHeld() {
		t.Error("another look at the lock shows as its holder")
	}
}

// A lock is free once it's closed, though a process crew is starting still has a copy of
// its file: a second descriptor here, as a child has until it execs.
func TestAClosedLockIsFreeWhileAnotherProcessStarts(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	held, err := flock(path, 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	copied, err := syscall.Dup(int(held.file.Fd()))
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(copied)
	held.Close()
	again, err := flock(path, 0, time.Sleep)
	if err != nil {
		t.Fatalf("taking the lock once it's closed: %v, want it free", err)
	}
	again.Close()
}

// A look that fails says so: crew pause must not take a lock it can't look at for a free
// one, and leave a call running.
func TestALookAtALockSaysWhenItFails(t *testing.T) {
	notADir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notADir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if held, err := flocked(filepath.Join(notADir, "lock")); held || !errors.Is(err, syscall.ENOTDIR) {
		t.Errorf("flocked = %v, %v; want not held, and ENOTDIR", held, err)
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
