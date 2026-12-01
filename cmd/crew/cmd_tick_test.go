package main

import "testing"

func TestWaitsForSaysWhatATaskWaitsForNext(t *testing.T) {
	c := goalLedger(t, boardsGoal...)
	deps := newDependencies(c, c.branches("p"))
	for id, want := range map[string]string{
		"166": "it comes after 242",
		"243": "it's stacked on 148, which hasn't been dispatched yet",
	} {
		task, err := c.resolveTask(id)
		if err != nil {
			t.Fatal(err)
		}
		if got := waitsFor(deps, task); got != want {
			t.Errorf("%s waits for %q, want %q", id, got, want)
		}
	}
}

func TestWaitsForNamesATaskInAnotherProjectWithItsProject(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready", "depends_on: q/1")
	if got, want := waitsFor(newDependencies(c, c.branches("")), waiting), "it comes after q/001"; got != want {
		t.Errorf("waits for %q, want %q", got, want)
	}
}

func TestTickDispatchesOnceAGoAheadInAnotherProjectIsMet(t *testing.T) {
	c := twoProjects(t)
	other := reportTask(t, c, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready", "go_ahead: q/001-checkout pr-open")
	if c.tickDispatches(waiting) {
		t.Error("dispatched while q's task is working")
	}
	if err := other.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	if !c.tickDispatches(waiting) {
		t.Error("not dispatched once q's task is pr-open")
	}
}
