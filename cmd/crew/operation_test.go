package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// What an operation says in-process goes to its caller, and nothing to the terminal.
func TestAnOperationInProcessWritesNothingToTheTerminal(t *testing.T) {
	f := newTestCrew(t, "git")
	said := watchTerminal(t)
	did, warnings, err := runInProcess(f.Crew, func(c *Crew) (string, error) {
		c.printf("done\n")
		c.warn("mind the %s", "gap")
		return "did it", fail("but not all")
	})
	if out := said(); out != "" {
		t.Errorf("the operation wrote to the terminal:\n%s", out)
	}
	if did != "did it" || !slices.Equal(warnings, []string{"mind the gap"}) || err == nil || err.Error() != "but not all" {
		t.Errorf("runInProcess = %q, %q, %v; want what the operation returned and its warning", did, warnings, err)
	}
}

// With noOutput, what an operation did isn't printed, and its warnings still are.
func TestAnOperationWithNoOutputPrintsOnlyItsWarnings(t *testing.T) {
	c := Crew{noOutput: true}
	said := watchStreams(t)
	c.printf("done\n")
	c.warn("mind the %s", "gap")
	if stdout, stderr := said(); stdout != "" || stderr != "crew: mind the gap\n" {
		t.Errorf("the operation printed %q, and %q on stderr; want only its warning, on stderr", stdout, stderr)
	}
}

// A call that an operation in-process makes past its limit is the operation's to report:
// crew's own report of it doesn't reach the terminal.
func TestAnOperationInProcessKeepsAStoppedCallOffTheTerminal(t *testing.T) {
	f := newTestCrew(t, "git")
	gitRepo{t, f.repo}.git("remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
	shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
	said := watchTerminal(t)
	_, _, err := runInProcess(f.Crew, func(*Crew) (any, error) { return nil, fetchOrigin(f.repo) })
	if out := said(); out != "" {
		t.Errorf("the stopped call wrote to the terminal:\n%s", out)
	}
	if !unanswered(err) {
		t.Errorf("the fetch ended with %v, want it stopped at its limit", err)
	}
}

// An operation that took the ledger lock lets it go when it returns.
func TestAnOperationInProcessLetsGoOfTheLedgerLock(t *testing.T) {
	f := newTestCrew(t, "git")
	if _, _, err := runInProcess(f.Crew, func(c *Crew) (any, error) { return nil, c.lock() }); err != nil {
		t.Fatal(err)
	}
	lock, err := flock(f.path(".crew.lock"), 0, time.Sleep)
	if err != nil {
		t.Fatalf("the ledger lock is still held: %v", err)
	}
	lock.Close()
}

// A long-lived process outlives a change to crew.env, so each operation reads it again.
func TestEachOperationInProcessReadsCrewEnv(t *testing.T) {
	f := newTestCrew(t, "git")
	workers := func(c *Crew) (string, error) { return c.Settings["MAX_WORKERS"], nil }
	for _, max := range []string{"5", "7"} {
		writeFile(t, f.Crew, "MAX_WORKERS="+max+"\n", "config", "crew.env")
		if got, _, err := runInProcess(f.Crew, workers); got != max || err != nil {
			t.Errorf("the operation has MAX_WORKERS %q, %v; want %s", got, err, max)
		}
	}
	writeFile(t, f.Crew, "not a setting\n", "config", "crew.env")
	if _, _, err := runInProcess(f.Crew, workers); err == nil || !strings.Contains(err.Error(), "crew.env") {
		t.Errorf("with a crew.env it can't read, runInProcess gave %v, want crew.env's error", err)
	}
}
