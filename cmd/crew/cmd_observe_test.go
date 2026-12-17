package main

import (
	"errors"
	"path/filepath"
	"slices"
	"testing"
)

// crew observe runs the casual observer, with the read-only settings, on the
// change from base in the directory it's given, and prints its report.
func TestObserveRunsTheObserverOnTheChangeAndPrintsItsReport(t *testing.T) {
	f := newTestCrew(t, "git")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.claude.PrintSays = "Nothing to dig into.\n"
	if got := crewPrints(t, f.Crew, "observe", dir, "--base", "origin/main"); got != "Nothing to dig into." {
		t.Errorf("observe printed %q, want the observer's report", got)
	}
	want := []string{"-p", "--agent", "casual-observer", "--permission-mode", "default", "--permission-prompts", "none",
		"--settings", f.path("config/readonly-settings.json"), "Review the change origin/main...HEAD in this repository."}
	if run := f.fakes.claude.Prints; len(run) != 1 || !slices.Equal(run[0], want) {
		t.Fatalf("claude ran %q, want once with %q", run, want)
	}
	if got := f.fakes.claude.PrintDirs[0]; got != dir {
		t.Errorf("the observer ran in %q, want %q", got, dir)
	}
}

// When the observer fails, crew observe exits with its exit code.
func TestObserveExitsAsTheObserverDid(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.PrintExit = 3
	_, err := runCrew(t, f.Crew, "observe", t.TempDir())
	var exit *exitError
	if !errors.As(err, &exit) || exit.code != 3 {
		t.Errorf("observe returned %v, want exit 3", err)
	}
}
