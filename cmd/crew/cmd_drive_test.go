package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// A task with no step on record has a background session for a worker. Nothing drives
// it, and no command that steers a driver resumes that session.
func TestATaskWithNoStepOnRecordIsNeitherDrivenNorSteered(t *testing.T) {
	for _, args := range [][]string{
		{"drive", testTask},
		{"stop", testTask},
		{"release", testTask},
		{"followup", testTask, "--note", testNote},
		{"followup", testTask, "--now", "--note", testNote},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newTestCrew(t, "git")
			refuses(t, f, f.task(t), "001-task has no step on record, so it has no driver: its worker is a background session", args...)
			f.sessionsLeftAlone(t)
			if len(f.fakes.claude.Prints) != 0 {
				t.Errorf("claude ran %q, want no call", f.fakes.claude.Prints)
			}
		})
	}
}

// A driver's calls run with the settings a worker has, which hold crew's guard and its
// deny rules, whatever role the call has. The observer is the exception: it
// reads, with the options its other calls have. No call has a time limit or ends with
// crew.
func TestADriversCallsRunWithAWorkersSettings(t *testing.T) {
	f := newTestCrew(t, "git")
	f.setting(t, "WORKER_PERMISSION_MODE=acceptEdits")
	f.setting(t, "WORKER_AUTOCOMPACT_WINDOW=123k")
	writeFile(t, f.Crew, `{"mcpServers": {}}`, "projects", "p", "mcp.json")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	worker, err := f.workerSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	a, err := f.driverAgent(p)
	if err != nil {
		t.Fatal(err)
	}
	type options struct{ profile, mode, compacts, settings, servers string }
	servers := f.path("projects/p/mcp.local.json")
	for role, want := range map[agent.Role]options{
		agent.Implementer: {"implementer", "acceptEdits", "123k", worker.loaded, servers},
		agent.Reviewer:    {"reviewer", "acceptEdits", "123k", worker.loaded, servers},
		"":                {"", "acceptEdits", "123k", worker.loaded, servers},
		agent.Observer:    {"casual-observer", "default", "", readOnlySettings, ""},
	} {
		args := runAs(t, f, a, role)
		got := options{flagValue(args, "--agent"), flagValue(args, "--permission-mode"), flagValue(args, "--autocompact"), flagValue(args, "--settings"), flagValue(args, "--mcp-config")}
		if got != want {
			t.Errorf("a call as %q ran with %+v, want %+v", role, got, want)
		}
		limits := f.fakes.claude.PrintLimits
		if l := limits[len(limits)-1]; l != (limit{}) {
			t.Errorf("a call as %q ran with the limit %+v, want none", role, l)
		}
	}
}

// A driver tells its call to wrap up at a pause itself, and drops what the call returns
// then. If the pause hook stopped the call first, its half-done work would be taken as
// the step's result.
func TestADriversCallsDontRunThePauseHook(t *testing.T) {
	f := newTestCrew(t, "git")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	a, err := f.driverAgent(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []agent.Role{agent.Implementer, agent.Reviewer, agent.Observer, ""} {
		if settings := flagValue(runAs(t, f, a, role), "--settings"); strings.Contains(settings, "pause --hook") {
			t.Errorf("a call as %q runs crew pause --hook", role)
		}
	}
}

// runAs runs a call of a's as role to its end, and returns the arguments claude got.
func runAs(t *testing.T, f testCrew, a agent.Agent, role agent.Role) []string {
	t.Helper()
	dir := t.TempDir()
	call, err := a.Start(agent.Spec{Role: role, Session: "s1", Prompt: "hi",
		Output: filepath.Join(dir, "output"), Group: proc.Group{Name: "call", Dir: dir}})
	if err != nil {
		t.Fatalf("role %q: %v", role, err)
	}
	call.CloseInput()
	call.Wait()
	prints := f.fakes.claude.Prints
	return prints[len(prints)-1]
}

// crew turns your own setup off in a driver's calls, so a change to it leaves their
// fingerprint as it was.
func TestADriversCallsKeepTheirFingerprintWhenYourSetupChanges(t *testing.T) {
	f := newTestCrew(t, "git")
	home := fakeYourSetup(t)
	fingerprint := func() string {
		p, err := f.loadProject("p")
		if err != nil {
			t.Fatal(err)
		}
		a, err := f.driverAgent(p)
		if err != nil {
			t.Fatal(err)
		}
		return a.Fingerprint(agent.Implementer)
	}
	before := fingerprint()
	writeFile(t, &Crew{Home: home}, "Tidy it.", ".claude/skills/tidy/SKILL.md")
	if after := fingerprint(); after != before {
		t.Errorf("a new skill of yours moved the fingerprint from %s to %s", before, after)
	}
}
