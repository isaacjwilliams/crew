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

func TestDispatchRefusesADependencyInAnotherProjectThatMatchesNoTask(t *testing.T) {
	for _, tc := range []struct{ dep, want string }{
		{"q/9", "010-waiting depends on 'q/9', which doesn't match exactly one task in q"},
		{"nowhere/1", "010-waiting depends on 'nowhere/1', which doesn't match exactly one task in p"},
	} {
		t.Run(tc.dep, func(t *testing.T) {
			f := newTestCrew(t, "git")
			writeFile(t, f.Crew, "", "projects", "q", "project.env")
			reportTask(t, f.Crew, "q", "001-checkout", false, "status: merged")
			waiting := reportTask(t, f.Crew, "p", "010-waiting", false, "status: ready", "depends_on: "+tc.dep)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			err = f.dispatchChecks(p, waiting, byHand)
			var refused *exitError
			if !errors.As(err, &refused) || refused.code != 1 || refused.msg != tc.want {
				t.Errorf("got %v, want it refused: %s", err, tc.want)
			}
		})
	}
}
