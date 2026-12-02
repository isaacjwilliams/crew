package main

import "testing"

func TestGoAheadOnATaskInAnotherProject(t *testing.T) {
	c := twoProjects(t)
	other := reportTask(t, c, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready", "go_ahead: q/001-checkout merged")
	g, err := waiting.GoAhead()
	if err != nil {
		t.Fatal(err)
	}
	if g.After.Path != other.Path || g.Status != Merged {
		t.Errorf("go-ahead waits for %s to be %s, want %s merged", g.After.Path, g.Status, other.Path)
	}
	for value, want := range map[string]string{
		"nowhere/001-checkout merged": "go_ahead 'nowhere/001-checkout merged' isn't a task in this project and a status",
		"q/009-gone merged":           "go_ahead 'q/009-gone merged' isn't a task in q and a status",
	} {
		waiting.Set("go_ahead", value)
		if _, err := waiting.GoAhead(); err == nil || err.Error() != want {
			t.Errorf("reading go_ahead %q: %v, want %q", value, err, want)
		}
	}
}
