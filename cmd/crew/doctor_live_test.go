package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// doctor starts every live check at once: one that can't finish until the
// check after it has started passes.
func TestLiveChecksRunAtOnce(t *testing.T) {
	newTestCrew(t, "git")
	started := make(chan struct{})
	waits := liveCheck{"waits for the next", func(ctx context.Context, _ string) error {
		select {
		case <-started:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}}
	starts := liveCheck{"starts", func(context.Context, string) error { close(started); return nil }}

	printed := watchTerminal(t)
	(&doctor{}).runLive([]liveCheck{waits, starts}, 5*time.Second)
	if out, want := printed(), "  ok   waits for the next\n  ok   starts\n"; out != want {
		t.Errorf("doctor printed:\n%s\nwant:\n%s", out, want)
	}
}

// A check that fails and one whose call hangs, started as doctor starts its
// calls, leave the others to finish. The one that hangs fails at the checks'
// time limit, and nothing is left of any: no process, no scratch directory.
func TestLiveChecksFinishWhenOneFailsAndOneHangs(t *testing.T) {
	requireGroups(t)
	allOnPath(t)
	f := newTestCrew(t, "git")
	files := func() string { return gitOut(t, f.Home, "status", "--porcelain", "--ignored") }
	before := files()
	pidsFile := filepath.Join(t.TempDir(), "pids")
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("CREW_TEST_SLEEP", sleepPath)
	// This binary stands in for claude: it starts a sleep that gets away from
	// the call, and echoes the prompt but never ends its turn.
	f.tools = tools{toolset: claudeStoodIn{pidsFile: pidsFile}}
	hangs := f.liveChecks()[slices.IndexFunc(agent.Contract, func(c agent.Check) bool { return c.Obligation == "A14" })]
	checks := []liveCheck{failingCheck, hangs, passingCheck}

	printed := watchTerminal(t)
	began := time.Now()
	(&doctor{}).runLive(checks, 3*time.Second)
	took := time.Since(began)
	out := printed()

	// The hung check's line says it timed out, then what its call said.
	lines := strings.SplitAfter(out, "\n")
	timedOut := "  FAIL " + hangs.name + " — timed out after 3s: "
	if len(lines) != 4 || lines[0] != "  FAIL fails — it broke\n" || lines[2] != "  ok   passes\n" ||
		!strings.HasPrefix(lines[1], timedOut) || len(lines[1]) <= len(timedOut)+1 {
		t.Errorf("doctor printed:\n%s\nwant the failing check's line, then %q and its call's error, then the passing check's", out, timedOut)
	}
	// The limit, and the moments it takes to end the hung call's group.
	if took > 10*time.Second {
		t.Errorf("the checks took %s", took)
	}
	pids, err := readPids(pidsFile)
	if err != nil {
		t.Fatalf("the hung call didn't start: %v", err)
	}
	killAtCleanup(t, pids...)
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d of the hung call still runs:\n%s", pid, psOf(pids))
		}
	}
	nothingLeftIn(t, temp)
	nothingLeftIn(t, os.Getenv("HOME"))
	if after := files(); after != before {
		t.Errorf("the crew home changed from:\n%s\nto:\n%s", before, after)
	}
}

// Two live checks that settle at once, for tests of what doctor does with
// their results.
var (
	passingCheck = liveCheck{"passes", func(context.Context, string) error { return nil }}
	failingCheck = liveCheck{"fails", func(context.Context, string) error { return errors.New("it broke") }}
)

// The live checks fail together when any one fails, and pass when none does.
func TestLiveChecksFailWhenOneFails(t *testing.T) {
	ownHome(t)
	f := newTestCrew(t, "git")
	for _, tc := range []struct {
		name   string
		checks []liveCheck
		last   string
		exit   int
	}{
		{"none fails", []liveCheck{passingCheck}, "Claude Code's checks passed.", 0},
		{"one fails", []liveCheck{passingCheck, failingCheck}, "Some of Claude Code's checks failed.", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			printed := watchTerminal(t)
			err := f.checkAgents(tc.checks)
			out := printed()
			if exitCode(err) != tc.exit {
				t.Errorf("it exited %d (%v), want %d", exitCode(err), err, tc.exit)
			}
			if lines := strings.Split(strings.TrimSpace(out), "\n"); lines[len(lines)-1] != tc.last {
				t.Errorf("the live checks printed:\n%s\nwant them to end %q", out, tc.last)
			}
		})
	}
}

// loadsCheckOf is doctor's check of what p's workers load, run in dir, with f's
// home, on calls that load what loads names: the first, which shows what Claude
// Code ships, nothing.
func loadsCheckOf(t *testing.T, f testCrew, dir, loads string) error {
	t.Helper()
	calls := 0
	f.fakes.claude.StreamAnswers = func(string) string { // the check's calls run one after the other
		if calls++; calls == 1 {
			return `{"type":"system","subtype":"init","skills":["new-in-claude-code"],"plugins":[],"mcp_servers":[]}` + "\n"
		}
		return `{"type":"system","subtype":"init",` + loads + "}\n"
	}
	checks := f.liveChecks()
	check := checks[len(checks)-1]
	if want := "p: a worker's call loads nothing of yours that crew turns off"; check.name != want {
		t.Fatalf("doctor's last check is %q, want %q", check.name, want)
	}
	return check.run(t.Context(), dir)
}

// Doctor judges what a project's workers load by the project's own settings:
// KEEP_LOADED keeps docx and worker-settings.json stripe, and nothing keeps the
// rest. Workers use simplify, and Claude Code ships new-in-claude-code.
// TestWhatAWorkerKeepsOfYours has every way to keep a thing.
func TestDoctorsCheckOfWhatWorkersLoadGoesByTheProjectsSettings(t *testing.T) {
	f := newTestCrew(t, "git")
	fakeYourSetup(t)
	f.setting(t, "KEEP_LOADED=docx")
	writeFile(t, f.Crew, `{"enabledPlugins":{"stripe@claude-plugins-official":true}}`, "projects", "p", "worker-settings.json")
	err := loadsCheckOf(t, f, t.TempDir(), `"skills":["new-in-claude-code","anthropic-skills:docx","codex-review","simplify"],`+
		`"plugins":[{"name":"stripe","source":"stripe@claude-plugins-official"}],`+
		`"mcp_servers":[{"name":"chrome-devtools"},{"name":"claude.ai Gmail"}]`)
	if want := "the call loaded what should be off: the skill codex-review, the MCP server chrome-devtools, the claude.ai connectors"; err == nil || err.Error() != want {
		t.Errorf("the check gave %v, want %q", err, want)
	}
}

// The call has the settings of the project's workers, but runs no hook, isn't
// given the project's servers, and leaves nothing: no memory folder, no
// transcript, no file of crew's or the project's.
func TestDoctorsCheckOfWhatWorkersLoadChangesNothing(t *testing.T) {
	f := newTestCrew(t, "git")
	fakeYourSetup(t)
	writeFile(t, f.Crew, `{"mcpServers":{"billing":{"command":"billing-server","env":{"KEY":"a-secret"}}}}`, "projects", "p", "mcp.json")
	status := func() string {
		return gitOut(t, f.Home, "status", "--porcelain", "--ignored") + gitOut(t, f.repo, "status", "--porcelain", "--ignored")
	}
	before, dir := status(), t.TempDir()
	if err := loadsCheckOf(t, f, dir, `"skills":[],"plugins":[],"mcp_servers":[]`); err != nil {
		t.Fatal(err)
	}
	if after := status(); after != before {
		t.Errorf("the check changed the home or the repo:\n%s\nwant:\n%s", after, before)
	}

	claude := f.fakes.claude
	if len(claude.Prints) != 2 || claude.PrintDirs[0] != dir || claude.PrintDirs[1] != dir {
		t.Fatalf("the check made calls in %q, want two in its scratch directory %s", claude.PrintDirs, dir)
	}
	for _, args := range claude.Prints {
		if !slices.Contains(args, "--no-session-persistence") || strings.Contains(strings.Join(args, " "), "billing") {
			t.Errorf("a call ran as %q, want it to save no session and hear nothing of the project's server", args)
		}
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	workers, err := f.workerSettings(p)
	if err != nil {
		t.Fatal(err)
	}
	want, err := parseJSON([]byte(workers.loaded))
	if err != nil {
		t.Fatal(err)
	}
	want.(*object).set("disableAllHooks", true)
	want.(*object).set("autoMemoryEnabled", false)
	args := claude.Prints[1]
	if got := args[slices.Index(args, "--settings")+1]; got != encodeJSON(want, false) {
		t.Errorf("the call's settings are:\n%s\nwant its workers', with no hooks and no memory:\n%s", got, encodeJSON(want, false))
	}
}

// A project whose workers can't start for its settings fails the check with
// why. One that isn't cloned here has no check.
func TestDoctorChecksWhatWorkersLoadOnlyWhereTheyCanStart(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	f.setting(t, "WORKER_AUTOCOMPACT_WINDOW=lots")
	err := loadsCheckOf(t, f, t.TempDir(), "")
	if want := "WORKER_AUTOCOMPACT_WINDOW must be auto or a token count like 400k, not 'lots'"; err == nil || err.Error() != want {
		t.Errorf("the check gave %v, want %q", err, want)
	}
}
