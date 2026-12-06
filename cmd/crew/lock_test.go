package main

import (
	"testing"
	"time"
)

// A command waits about 30 seconds for the ledger lock another command holds,
// then gives up.
func TestTakeLockGivesUpAfterThirtySeconds(t *testing.T) {
	fakes := newFakes(t)
	c := &Crew{Home: t.TempDir(), tools: tools{fake: fakes}}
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
