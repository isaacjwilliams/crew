package main

import (
	"errors"
	"testing"
)

func TestDispatchHoldsATaskBackUntilItsDependencyInAnotherProjectMerges(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	other := reportTask(t, f.Crew, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, f.Crew, "p", "010-waiting", false, "status: ready", "depends_on: q/1")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	err = f.dispatchChecks(p, waiting, byHand)
	var held *exitError
	if want := "010-waiting depends on q/001-checkout, which is 'working' (must be merged or done)"; !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("while q's task is working: %v, want it held back: %s", err, want)
	}
	other.SetStatus(Merged)
	if err := f.dispatchChecks(p, waiting, byHand); err != nil {
		t.Errorf("once q's task merged: %v, want it dispatched", err)
	}
}
