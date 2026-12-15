package main

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
)

// crew observe starts the casual observer, with the read-only settings, on the
// change from base in the directory it's given.
func TestObserveRunsTheObserverOnTheChange(t *testing.T) {
	f := newTestCrew(t, "git")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inALeadsSession(t)
	runCrew(t, f.Crew, "observe", dir, "--base", "origin/main")
	call := theCall(t, f)
	want := []string{"--agent", "casual-observer", "--permission-mode", "default", "--permission-prompts", "none",
		"--settings", f.path("config/readonly-settings.json")}
	if !slices.Equal(call.Args, want) {
		t.Errorf("claude ran with %q, want %q", call.Args, want)
	}
	if call.Dir != dir || call.Prompt != "Review the change origin/main...HEAD in this repository." {
		t.Errorf("the observer ran in %q, asked %q; want %q, asked to review origin/main...HEAD", call.Dir, call.Prompt, dir)
	}
}

// crew observe prints the observer's report.
func TestObservePrintsTheObserversReport(t *testing.T) {
	f := newTestCrew(t, "git")
	a := agenttest.New()
	a.Then(agenttest.Answers("Nothing to dig into."))
	f.Crew.agent = a
	if got := crewPrints(t, f.Crew, "observe", t.TempDir()); got != "Nothing to dig into." {
		t.Errorf("observe printed %q, want the observer's report", got)
	}
}

// When the observer fails, crew observe exits with its exit code.
func TestObserveExitsAsTheObserverDid(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.CallExit = 3
	_, err := runCrew(t, f.Crew, "observe", t.TempDir())
	var exit *exitError
	if !errors.As(err, &exit) || exit.code != 3 {
		t.Errorf("observe returned %v, want exit 3", err)
	}
}
