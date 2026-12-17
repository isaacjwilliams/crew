package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// crew observe starts the casual observer, with the read-only settings and no
// limit, on the change from base in the directory it's given.
func TestObserveRunsTheObserverOnTheChange(t *testing.T) {
	f := newTestCrew(t, "git")
	inALeadsSession(t)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	claude := &f.fakes.claude
	claude.StreamSays = recordedSummary(t)
	crewPrints(t, f.Crew, "observe", dir, "--base", "origin/main")
	if len(claude.Prints) != 1 {
		t.Fatalf("claude ran with %q, want it run once", claude.Prints)
	}
	args := claude.Prints[0]
	options := args[slices.Index(args, "--session-id")+2:] // what comes before is how crew speaks with any call
	want := []string{"--agent", "casual-observer", "--permission-mode", "default", "--permission-prompts", "none",
		"--settings", f.path("config/readonly-settings.json")}
	if !slices.Equal(options, want) {
		t.Errorf("the observer ran with %q, want %q", options, want)
	}
	if prompt := `"Review the change origin/main...HEAD in this repository."`; !strings.Contains(claude.StreamHeard, prompt) {
		t.Errorf("the observer was asked %q, want %s", claude.StreamHeard, prompt)
	}
	if claude.PrintDirs[0] != dir {
		t.Errorf("the observer ran in %q, want %q", claude.PrintDirs[0], dir)
	}
	if got := claude.PrintLimits[0]; got.after != 0 {
		t.Errorf("the observer has %s, want no limit", got)
	}
	checkClaudesEnv(t, f.Crew, claude.PrintEnvs[0])
}

// crew observe prints the observer's report alone on stdout, and what claude
// wrote to stderr on stderr.
func TestObservePrintsTheObserversReport(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.StreamSays = "Your sign-in ends soon.\n" + recordedSummary(t)
	stdout, stderr := os.Stdout, os.Stderr
	t.Cleanup(func() { os.Stdout, os.Stderr = stdout, stderr })
	dir := t.TempDir()
	var outErr, errErr error
	os.Stdout, outErr = os.Create(filepath.Join(dir, "stdout"))
	os.Stderr, errErr = os.Create(filepath.Join(dir, "stderr"))
	if err := errors.Join(outErr, errErr); err != nil {
		t.Fatal(err)
	}
	if err := cmdObserve(f.Crew, []string{t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"stdout": summaryRecorded + "\n", "stderr": "Your sign-in ends soon.\n"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); string(got) != want || err != nil {
			t.Errorf("observe's %s is %q, %v; want %q", name, got, err, want)
		}
	}
}

// When the observer fails, crew observe passes on what claude wrote to stderr,
// and exits with claude's exit code.
func TestObserveFailsAsTheObserverDid(t *testing.T) {
	f := newTestCrew(t, "git")
	claude := &f.fakes.claude
	claude.StreamSays, claude.StreamDies, claude.PrintExit = "Error: not logged in\n", true, 3
	printed, err := runCrew(t, f.Crew, "observe", t.TempDir())
	if want := "Error: not logged in\n"; printed != want {
		t.Errorf("observe printed %q, want %q", printed, want)
	}
	var exit *exitError
	if want := (exitError{3, "the observer didn't finish: the call exited before its turn ended (exit status 3)"}); !errors.As(err, &exit) || *exit != want {
		t.Errorf("observe returned %#v, want %#v", err, want)
	}
}
