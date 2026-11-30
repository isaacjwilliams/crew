package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A Codex that starts and then goes quiet is stopped once the stall limit
// passes, and crew codex exits 124. The rest of crew codex is tested in
// tests/crew-e2e.sh, with tests/stubs/codex.
func TestCodexStopsAStalledCodex(t *testing.T) {
	dir := t.TempDir()
	stub := "#!/bin/sh\necho '{\"type\":\"thread.started\",\"thread_id\":\"0199a3b2-1c2d-7e3f-8a9b-0c1d2e3f4a5b\"}'\nexec sleep 60\n"
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte(stub), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("HOME", dir)
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CREW_PROJECT", allProjects)
	prompt := filepath.Join(dir, "prompt.md")
	os.WriteFile(prompt, []byte("Review this.\n"), 0o644)
	c := &Crew{Home: dir, Settings: Settings{"CODEX_MODEL": "gpt-test", "CODEX_MODEL_EFFORT": "high"}}

	defer func(limit time.Duration) { codexStallLimit = limit }(codexStallLimit)
	codexStallLimit = 500 * time.Millisecond
	began := time.Now()
	out := filepath.Join(dir, "out", "answer-0")
	err := cmdCodex(c, []string{dir, prompt, out})
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %s to stop a Codex that went quiet; want about the stall limit", took)
	}
	var exit *exitError
	if !errors.As(err, &exit) || exit.code != exitCodexStalled {
		t.Errorf("crew codex returned %v; want exit %d for a stall", err, exitCodexStalled)
	}
	if !isFile(out + ".cost") {
		t.Error("a stalled run left no .cost file")
	}
}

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
			`{"type":"turn.completed","usage":{"input_tokens":1500,"cached_input_tokens":400,"output_tokens":200}}`,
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
	if got := f.fakes.codex.Prompt; got != "Review this.\n" {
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
			out, err := runFakeCodex(t, f)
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
