package main

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestWithoutMCPServersKeepsTheRest(t *testing.T) {
	config := `model_provider = "proxy"
mcp_servers.inline = { command = "inline" }
"mcp_servers".quotedroot = { command = "quotedroot" }
keptlist = [
  ["a"],
  ["b"],
]
projects = {
  "/a" = { trust_level = "trusted" },
}
projects_note = "kept"

[model_providers.proxy]
base_url = "http://proxy.invalid/v1"
projects = "kept: only the root table's keys are dropped"

[mcp_servers.sentry]
command = "sentry"

[[mcp_servers_extra]]
name = "kept"

[mcp_servers.sentry.env]
TOKEN = "x"

[projects."/a"]
trust_level = "trusted"

["mcp_servers".quoted]
command = "quoted"

[mcp_servers] # review tools
sentry = { command = "sentry" }

["projects"."/b"]
trust_level = "trusted"

[notice]
note = "see [this, and {that"  # a [comment
instructions = """
[mcp_servers.in_a_string]
"""

["mcp\u005fservers".escaped]
command = "escaped"

[notice.more]
quotes = ["""ends in quotes"""", '''and so''''']
literal = 'it\'
single = "a \" [b"
escaped = """x\"[y\\"""

[mcp_servers.after_the_quotes]
command = "after"

[projects."/after"]
trust_level = "trusted"

[tui]
theme = "dark"
`
	want := `model_provider = "proxy"
keptlist = [
  ["a"],
  ["b"],
]
projects_note = "kept"

[model_providers.proxy]
base_url = "http://proxy.invalid/v1"
projects = "kept: only the root table's keys are dropped"

[[mcp_servers_extra]]
name = "kept"

[notice]
note = "see [this, and {that"  # a [comment
instructions = """
[mcp_servers.in_a_string]
"""

[notice.more]
quotes = ["""ends in quotes"""", '''and so''''']
literal = 'it\'
single = "a \" [b"
escaped = """x\"[y\\"""

[tui]
theme = "dark"
`
	if got := string(withoutMCPServers(config)); got != want {
		t.Errorf("withoutMCPServers gave:\n%s\nwant:\n%s", got, want)
	}
}

func TestWithoutMCPServersSurvivesAConfigThatIsNotClosed(t *testing.T) {
	if got := withoutMCPServers("\"\n"); string(got) != "\"\n" {
		t.Errorf("got %q", got)
	}
}

// A review's Codex home holds the user's global instructions, from CODEX_HOME
// or ~/.codex, and nothing else of theirs that could start a server.
func TestReviewCodexHomeHoldsTheUsersGlobalInstructions(t *testing.T) {
	for _, tc := range []struct {
		name         string
		codexHomeSet bool
		instructions []string
	}{
		{"from CODEX_HOME", true, []string{"AGENTS.md"}},
		{"from ~/.codex when CODEX_HOME isn't set", false, []string{"AGENTS.md"}},
		{"an override beside the file it overrides", true, []string{"AGENTS.override.md", "AGENTS.md"}},
		{"none to hold", true, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			user := t.TempDir()
			t.Setenv("HOME", user)
			real := filepath.Join(user, ".codex")
			t.Setenv("CODEX_HOME", "")
			if tc.codexHomeSet {
				real = t.TempDir()
				t.Setenv("CODEX_HOME", real)
			}
			files := map[string]string{
				"config.toml":                     "model = \"m\"\n[mcp_servers.sentry]\ncommand = \"sentry\"\n[projects.\"/a\"]\ntrust_level = \"trusted\"\n",
				"plugins/cache/p/p/1/plugin.json": "{}",
			}
			for _, name := range tc.instructions {
				files[name] = "instructions in " + name + "\n"
			}
			addFiles(t, real, files)

			home, err := newReviewCodexHome("")
			if err != nil {
				t.Fatal(err)
			}
			defer home.remove()

			entries, err := os.ReadDir(home.dir)
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{}
			for _, e := range entries {
				b, err := os.ReadFile(filepath.Join(home.dir, e.Name()))
				if err != nil {
					t.Fatal(err)
				}
				got[e.Name()] = string(b)
			}
			want := map[string]string{"config.toml": `model = "m"`}
			for _, name := range tc.instructions {
				want[name] = files[name]
			}
			if !maps.Equal(got, want) {
				t.Errorf("the review's home holds %q; want %q", got, want)
			}
		})
	}
}

// runFakeCodex runs crew codex against the fake Codex, in a dir that holds the
// prompt, and returns the prefix of the files it wrote and what it returned.
func runFakeCodex(t *testing.T, f testCrew) (out string, err error) {
	t.Helper()
	t.Setenv("CODEX_HOME", t.TempDir())
	t.Setenv("CREW_PROJECT", allProjects)
	prompt := filepath.Join(t.TempDir(), "prompt.md")
	if err := os.WriteFile(prompt, []byte("Review this.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out = filepath.Join(t.TempDir(), "answer-0")
	return out, cmdCodex(f.Crew, []string{t.TempDir(), prompt, out})
}

// crew codex keeps Codex's final message, writes its events down, and reads the
// tokens a review used out of the turns those events report.
func TestCodexReadsTheTokensFromTheEventsItWrote(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.codex = fakeCodex{
		Events: []string{
			`{"type":"thread.started","thread_id":"0199a3b2"}`,
			codexTurn,
			`{"type":"turn.completed","usage":{"input_tokens":500,"cached_input_tokens":100,"output_tokens":50}}`,
		},
		Final: "Looks fine.\n",
	}
	out, err := runFakeCodex(t, f)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(out + ".md"); string(got) != "Looks fine.\n" {
		t.Errorf("final message = %q", got)
	}
	if got := codexTokens(out + ".events.jsonl"); got == nil || got.(codexUsage).total() != 2250 {
		t.Errorf("tokens read from the events file = %v; want 2,250 in total", got)
	}
	cost, _ := os.ReadFile(out + ".cost")
	if !strings.Contains(string(cost), "2,000 input including 500 cache read, 250 output") {
		t.Errorf("cost = %q; want the two turns added up", cost)
	}
	if got := f.fakes.codex.Received[0].Prompt; got != "Review this.\n" {
		t.Errorf("Codex was given the prompt %q", got)
	}
}

// crew codex exits with the status Codex did, and with 124 for a Codex it
// stopped for going quiet.
func TestCodexExitStatus(t *testing.T) {
	defer func(limit time.Duration) { codexStallLimit = limit }(codexStallLimit)
	codexStallLimit = 50 * time.Millisecond
	for name, tc := range map[string]struct {
		codex fakeCodex
		want  int
	}{
		"a failure": {fakeCodex{Exit: 3}, 3},
		"a stall":   {fakeCodex{Events: []string{`{"type":"thread.started"}`}, Stalls: true}, exitCodexStalled},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.codex = tc.codex
			began := time.Now()
			out, err := runFakeCodex(t, f)
			if took := time.Since(began); took > 10*time.Second {
				t.Errorf("crew codex took %s; want it back within about the stall limit", took)
			}
			var exit *exitError
			if !errors.As(err, &exit) || exit.code != tc.want {
				t.Errorf("crew codex returned %v; want exit %d", err, tc.want)
			}
			if !isFile(out + ".cost") {
				t.Error("the run left no .cost file")
			}
		})
	}
}

// crew codex says that it stopped a Codex gone quiet, and prints the cost it
// wrote down.
func TestCodexSaysItStoppedAStalledRun(t *testing.T) {
	defer func(limit time.Duration) { codexStallLimit = limit }(codexStallLimit)
	codexStallLimit = 50 * time.Millisecond
	f := newTestCrew(t, "git")
	f.fakes.codex = fakeCodex{Stalls: true}
	said := watchTerminal(t)
	out, _ := runFakeCodex(t, f)
	got := said()
	cost, err := os.ReadFile(out + ".cost")
	if err != nil {
		t.Fatal(err)
	}
	want := "crew: Codex wrote nothing for 50ms and was stopped\nfinal message: " + out + ".md\ncost: " + string(cost)
	if got != want {
		t.Errorf("crew codex said:\n%s\nwant:\n%s", got, want)
	}
}

// startsCodex is a run of Codex that a test starts itself, with a prompt.
func startsCodex(t *testing.T) codexCall {
	t.Helper()
	t.Setenv("CODEX_HOME", t.TempDir())
	dir := t.TempDir()
	addFiles(t, dir, map[string]string{"prompt.md": "Review this.\n"})
	return codexCall{root: dir, prompt: filepath.Join(dir, "prompt.md"), out: filepath.Join(dir, "answer"), model: "m", effort: "high"}
}

// Codex's temporary files go in the folder it's given, and so does the home crew makes it,
// so a crew that's killed leaves neither elsewhere. Without one, they go where crew's own do.
func TestRunCodexKeepsItsFilesInItsTempFolder(t *testing.T) {
	system := t.TempDir()
	t.Setenv("TMPDIR", system)
	for _, temp := range []string{"", t.TempDir()} {
		f := newTestCrew(t, "git")
		call := startsCodex(t)
		call.temp = temp
		if _, err := f.tools.runCodex(t.Context(), call); err != nil {
			t.Fatal(err)
		}
		ran, want := f.fakes.codex.Received[0], cmp.Or(temp, system)
		if ran.Temp != want || filepath.Dir(ran.Home) != want {
			t.Errorf("given %q, Codex ran with TMPDIR %s and its home at %s, want both in %s", temp, ran.Temp, ran.Home, want)
		}
	}
}

func TestRunCodexHoldsItsFinalMessageToASchema(t *testing.T) {
	f := newTestCrew(t, "git")
	call := startsCodex(t)
	call.schema = filepath.Join(call.root, "schema.json")
	addFiles(t, call.root, map[string]string{"schema.json": `{"type":"object"}`})
	if _, err := f.tools.runCodex(t.Context(), call); err != nil {
		t.Fatal(err)
	}
	if got := f.fakes.codex.Received[0].Schema; got != `{"type":"object"}` {
		t.Errorf("Codex was held to the schema %q", got)
	}
}

func TestRunCodexStopsWhenItsContextIsDone(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.codex = fakeCodex{Stalls: true} // for a minute, unless it's stopped
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	began := time.Now()
	run, err := f.tools.runCodex(ctx, startsCodex(t))
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 10*time.Second || run.status == exitCodexStalled {
		t.Errorf("runCodex came back after %s with %+v; want Codex stopped at once, and not for going quiet", took, run)
	}
}

// The time a run took is all the time until it was stopped, though Codex had gone
// quiet as it began.
func TestRunCodexCountsTheTimeCodexWasQuiet(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.codex = fakeCodex{Events: []string{codexTurn}, Stalls: true}
	call := startsCodex(t)
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		run, err := f.tools.runCodex(ctx, call)
		if err != nil || run.cost.took != 40*time.Second {
			t.Errorf("the run is %+v, %v, want one that took 40s", run, err)
		}
	})
}

// A Codex stopped at its limit has no status of its own, so it exits 1, like
// one ended by a signal.
func TestExitStatusOfACodexStoppedAtItsLimit(t *testing.T) {
	if got, err := exitStatus(timedOut{limit{after: time.Hour}}); got != 1 || err != nil {
		t.Errorf("exitStatus = %d, %v; want 1 and no error", got, err)
	}
}
