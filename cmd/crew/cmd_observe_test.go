package main

import (
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// crew observe starts the casual observer, with the read-only settings and no
// limit, on the change from base in the directory it's given. It's no session
// of a project's, so it names none.
func TestObserveRunsTheObserverOnTheChange(t *testing.T) {
	f := newTestCrew(t, "git")
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("CREW_PROJECT", "p")
	if _, err := runCrew(t, f.Crew, "observe", dir, "--base", "origin/main"); err != nil {
		t.Fatal(err)
	}
	claude := &f.fakes.claude
	want := []string{"-p", "--agent", "casual-observer", "--permission-mode", "default", "--permission-prompts", "none",
		"--settings", f.path("config/readonly-settings.json"), "Review the change origin/main...HEAD in this repository."}
	if !reflect.DeepEqual(claude.Prints, [][]string{want}) {
		t.Fatalf("claude ran with %q, want %q once", claude.Prints, want)
	}
	if claude.PrintDirs[0] != dir || claude.PrintLimits[0] != (limit{}) {
		t.Errorf("the observer ran in %q with the limit %+v, want %q and none", claude.PrintDirs[0], claude.PrintLimits[0], dir)
	}
	if env := claude.PrintEnvs[0]; slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "CREW_PROJECT=") }) {
		t.Errorf("the observer's environment names a project: %q", env)
	}
}

// crew observe prints the observer's report, below what claude wrote to
// stderr.
func TestObservePrintsTheObserversReport(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.PrintWarns = "Your sign-in ends soon.\n"
	f.fakes.claude.PrintSays = "Nothing to dig into.\n"
	if got, want := crewPrints(t, f.Crew, "observe", t.TempDir()), "Your sign-in ends soon.\nNothing to dig into."; got != want {
		t.Errorf("observe printed %q, want %q", got, want)
	}
}

// When the observer fails, crew observe exits with its exit code, and claude's
// words say why.
func TestObserveFailsAsTheObserverDid(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.PrintWarns = "Error: not logged in\n"
	f.fakes.claude.PrintExit = 3
	printed, err := runCrew(t, f.Crew, "observe", t.TempDir())
	if want := "Error: not logged in\n"; printed != want {
		t.Errorf("observe printed %q, want %q", printed, want)
	}
	var exit *exitError
	if !errors.As(err, &exit) || exit.code != 3 || exit.msg != "" {
		t.Errorf("observe returned %#v, want exit 3 with no message of crew's", err)
	}
}
