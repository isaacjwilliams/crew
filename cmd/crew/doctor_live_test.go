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
	waits := liveCheck{"waits for the next", func(ctx context.Context, _ string) (bool, error) {
		select {
		case <-started:
			return true, nil
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}}
	starts := liveCheck{"starts", func(context.Context, string) (bool, error) { close(started); return true, nil }}

	printed := watchTerminal(t)
	runLive(t.Context(), []liveCheck{waits, starts}, 5*time.Second)
	if out, want := printed(), "  ok   waits for the next\n  ok   starts\n"; out != want {
		t.Errorf("doctor printed:\n%s\nwant:\n%s", out, want)
	}
}

// A check that fails and one whose call hangs, started as doctor starts its
// calls, leave the others to finish. The one that hangs is tried again after them,
// and fails at the checks' time limit the second time. Nothing is left of any: no
// process, no scratch directory.
func TestLiveChecksFinishWhenOneFailsAndOneHangs(t *testing.T) {
	requireGroups(t)
	path := os.Getenv("PATH")
	f := newTestCrew(t, "git")
	t.Setenv("PATH", path) // for systemd-run, which puts a call in its group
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
	runLive(t.Context(), checks, 3*time.Second)
	took := time.Since(began)
	out := printed()

	// The hung check's line says it timed out, then what its call said.
	settled := "  FAIL fails — it broke\n  ok   passes\nTrying again what ran out of time (1)\n"
	timedOut := "  FAIL " + hangs.name + " — timed out after 3s: "
	if last, found := strings.CutPrefix(out, settled+timedOut); !found || len(last) <= 1 || strings.Count(last, "\n") != 1 {
		t.Errorf("doctor printed:\n%s\nwant:\n%s%s and its call's error", out, settled, timedOut)
	}
	// The limit twice, and the moments it takes to end each hung call's group.
	if took > 15*time.Second {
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
	if changed := gitOut(t, f.Home, "status", "--porcelain", "--ignored"); changed != "" {
		t.Errorf("the crew home changed:\n%s", changed)
	}
}

// Two live checks that settle at once, for tests of what doctor does with
// their results.
var (
	passingCheck = liveCheck{"passes", func(context.Context, string) (bool, error) { return true, nil }}
	failingCheck = liveCheck{"fails", func(context.Context, string) (bool, error) { return true, errors.New("it broke") }}
	outageCheck  = liveCheck{"has no service", func(context.Context, string) (bool, error) {
		return false, agent.NoService{Why: "Not logged in"}
	}}
)

// hangsTimes is a live check that reaches its limit the first times it runs, and
// passes after.
func hangsTimes(name string, times int) liveCheck {
	return liveCheck{name, func(ctx context.Context, _ string) (bool, error) {
		if times--; times >= 0 {
			<-ctx.Done()
			return false, ctx.Err()
		}
		return true, nil
	}}
}

// A check that runs out of time is tried once more when the service worked for any
// check, itself included, and fails when it runs out again. When it worked for
// none, the service is what hangs, and no check can be judged.
func TestALiveCheckThatRunsOutOfTimeIsTriedOnceMore(t *testing.T) {
	newTestCrew(t, "git")
	const within = 100 * time.Millisecond
	const timedOut = "timed out after 100ms: context deadline exceeded"
	const noAnswer = "Claude Code answered no check within 100ms"
	passes := liveResult{name: passingCheck.name}
	// Its call used a tool, and then a command of the call's never returned.
	hangsAtWork := liveCheck{"h", func(ctx context.Context, _ string) (bool, error) {
		<-ctx.Done()
		return true, ctx.Err()
	}}
	for name, c := range map[string]struct {
		checks []liveCheck
		want   []liveResult
	}{
		"one hangs once":          {[]liveCheck{hangsTimes("h", 1), passingCheck}, []liveResult{passes, {name: "h"}}},
		"one always hangs":        {[]liveCheck{hangsTimes("h", 2), passingCheck}, []liveResult{passes, {name: "h", failed: timedOut}}},
		"one of each hangs":       {[]liveCheck{hangsTimes("h", 2), hangsTimes("i", 1), passingCheck}, []liveResult{passes, {name: "h", failed: timedOut}, {name: "i"}}},
		"every one hangs at work": {[]liveCheck{hangsAtWork}, []liveResult{{name: "h", failed: timedOut}}},
		"every one hangs":         {[]liveCheck{hangsTimes("h", 1), hangsTimes("i", 1)}, []liveResult{{name: "h", unjudged: noAnswer}, {name: "i", unjudged: noAnswer}}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := runLive(t.Context(), c.checks, within); !slices.Equal(got, c.want) {
				t.Errorf("the run found %+v, want %+v", got, c.want)
			}
		})
	}
}

// What a check's calls showed, in order, decides whether Claude Code's service
// worked for it, and whether an outage is why it failed or never saw that.
func TestWhatACheckMakesOfItsCallsEvents(t *testing.T) {
	broke := errors.New("it broke")
	signedOut, limited := agent.NoService{Why: "Not logged in"}, agent.UsageLimit{}
	unreachable := agent.NoService{Why: "it was still trying to reach its service"}
	turn := func(err error) agent.Event { return agent.TurnEnded{Return: agent.Return{Err: err}} }
	for name, c := range map[string]struct {
		events []agent.Event
		worked bool
		passed error // what the check ends with when it passed
		failed error // and when it failed with broke
	}{
		"nothing":                       {nil, false, nil, broke},
		"words alone":                   {[]agent.Event{agent.Said{}}, false, nil, broke},
		"a tool call":                   {[]agent.Event{agent.ToolCall{}}, true, nil, broke},
		"a turn that ended well":        {[]agent.Event{turn(nil)}, true, nil, broke},
		"a turn that failed":            {[]agent.Event{turn(broke)}, false, nil, broke},
		"an interrupted turn":           {[]agent.Event{turn(agent.ErrInterrupted)}, false, nil, broke},
		"a session it can't resume":     {[]agent.Event{turn(agent.ErrCannotResume)}, false, nil, broke},
		"retries":                       {[]agent.Event{agent.Retrying{}}, false, unreachable, unreachable},
		"a turn with no service":        {[]agent.Event{turn(signedOut)}, false, signedOut, signedOut},
		"a turn at a usage limit":       {[]agent.Event{turn(limited)}, false, limited, limited},
		"retries, then words":           {[]agent.Event{agent.Retrying{}, agent.Said{}}, false, nil, broke},
		"retries, then a tool call":     {[]agent.Event{agent.Retrying{}, agent.ToolCall{}}, true, nil, broke},
		"retries, then a good turn":     {[]agent.Event{agent.Retrying{}, turn(nil)}, true, nil, broke},
		"retries, then a failed turn":   {[]agent.Event{agent.Retrying{}, turn(broke)}, false, nil, broke},
		"retries, then an interruption": {[]agent.Event{agent.Retrying{}, turn(agent.ErrInterrupted)}, false, unreachable, unreachable},
		"retries, then no resume":       {[]agent.Event{agent.Retrying{}, turn(agent.ErrCannotResume)}, false, unreachable, unreachable},
		"a tool call, then retries":     {[]agent.Event{agent.ToolCall{}, agent.Retrying{}}, true, nil, unreachable},
		"a good turn, then a failed":    {[]agent.Event{turn(nil), turn(broke)}, true, nil, broke},
	} {
		t.Run(name, func(t *testing.T) {
			var service serviceWatch
			for _, e := range c.events {
				service.note([]agent.Event{e}) // each in a read of its own
			}
			for _, end := range []struct{ with, want error }{{nil, c.passed}, {broke, c.failed}} {
				if worked, err := service.judge(end.with); worked != c.worked || err != end.want {
					t.Errorf("ended with %v, the check gives %v, %v, want %v, %v", end.with, worked, err, c.worked, end.want)
				}
			}
		})
	}
}

// The live checks fail together when any one fails, and pass when none does.
func TestLiveChecksFailWhenOneFails(t *testing.T) {
	f := newTestCrew(t, "git")
	for _, tc := range []struct {
		name   string
		checks []liveCheck
		last   string
		exit   int
	}{
		{"none fails", []liveCheck{passingCheck}, "Claude Code's checks passed.", 0},
		{"one fails", []liveCheck{passingCheck, failingCheck}, "Some of Claude Code's checks failed.", 1},
		{"one couldn't be judged", []liveCheck{passingCheck, outageCheck}, "Some of Claude Code's checks couldn't be judged.", 1},
		{"one of each", []liveCheck{outageCheck, failingCheck}, "Some of Claude Code's checks failed.", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			printed := watchTerminal(t)
			err := f.checkAgents(t.Context(), tc.checks)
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
	_, err := check.run(t.Context(), dir)
	return err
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
