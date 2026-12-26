package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestGoAheadOnATaskInAnotherProject(t *testing.T) {
	c := twoProjects(t)
	other := reportTask(t, c, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready", "go_ahead: q/001-checkout merged")
	g, err := waiting.GoAhead()
	if err != nil {
		t.Fatal(err)
	}
	if len(g.After) != 1 || g.After[0].Path != other.Path || g.Status != Merged {
		t.Errorf("go-ahead waits for %v to be %s, want %s merged", g.After, g.Status, other.Path)
	}
	for value, want := range map[string]string{
		"nowhere/001-checkout merged": "go_ahead 'nowhere/001-checkout merged' names 'nowhere/001-checkout', which isn't a task in this project",
		"q/009-gone merged":           "go_ahead 'q/009-gone merged' names 'q/009-gone', which isn't a task in q",
	} {
		waiting.Set("go_ahead", value)
		if _, err := waiting.GoAhead(); err == nil || err.Error() != want {
			t.Errorf("reading go_ahead %q: %v, want %q", value, err, want)
		}
	}
}

func TestAGoAheadOnSeveralTasksIsMetOnceEachHasReachedItsStatus(t *testing.T) {
	c := twoProjects(t)
	first := reportTask(t, c, "p", "001-first", false, "status: working")
	second := reportTask(t, c, "q", "002-second", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready", "go_ahead: 001-first q/002-second pr-open")
	met := func() bool {
		t.Helper()
		g, err := waiting.GoAhead()
		if err != nil {
			t.Fatal(err)
		}
		met, err := g.Met()
		if err != nil {
			t.Fatal(err)
		}
		return met
	}
	if err := second.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	if met() {
		t.Error("met with only q/002-second pr-open, want it to wait for 001-first too")
	}
	if err := first.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	if !met() {
		t.Error("not met with both pr-open")
	}
}

// The driver's hand-over meets a go-ahead on a task being pr-open, and a round
// that starts before crew tick looks doesn't take that back.
func TestAGoAheadOnADrivenTaskIsMetFromItsFirstHandOver(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	g := GoAhead{After: []Task{task}, Status: PROpen}
	for _, c := range []struct {
		move string
		step worker.Step
		want bool
	}{
		{"NoReview", worker.HandingOver{}, false},
		{"HandedOver", worker.WithUser{}, true},
		{"Comments", worker.Answering{}, true},
	} {
		f.moves(t, task, c.move, c.step)
		if met, err := g.Met(); err != nil || met != c.want {
			t.Errorf("at %s, the go-ahead is met: %t (%v), want %t", c.step.Name(), met, err, c.want)
		}
	}
}
