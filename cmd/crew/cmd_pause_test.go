package main

import (
	"errors"
	"testing"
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
