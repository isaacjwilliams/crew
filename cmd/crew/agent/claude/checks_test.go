package claude_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// Claude Code's own checks (claude.Checks), each replayed on two recordings of
// real Claude Code: one keeping the check's promise, and one that can't. The
// second is recorded with what the check gives Claude Code still in its
// scratch directory, but with a command line that keeps Claude Code from
// loading or firing it. The MCP server's check has no recordings: it waits for
// the pid of a server, and a replay starts no server.

func TestARoleProfileIsLoaded(t *testing.T) {
	ownCheck(t, "--agent loads the role's profile", "profile", "HERON", func(cmd *exec.Cmd) {
		cmd.Args = withoutFlag(cmd.Args, "--agent")
	})
}

// The check has no recording of Claude Code that can't keep its promise:
// Claude Code 2.1.349 resumes a session in the role it started with, even when
// the resume names another role or can't load the profile, so no change to the
// resumed call's command line takes its role away.
func TestAResumedCallKeepsItsRole(t *testing.T) {
	keptCheck(t, "a resumed call keeps its role", "resumed-role")
}

func TestAPostToolUseHookFires(t *testing.T) {
	ownCheck(t, "a PostToolUse hook fires", "hook", "MAGPIE", func(cmd *exec.Cmd) {
		cmd.Args = withSetting(t, cmd.Args, "disableAllHooks", true)
	})
}

func TestASkillLoadsAndRuns(t *testing.T) {
	ownCheck(t, "a skill loads and runs", "skill", "PLOVER", func(cmd *exec.Cmd) {
		cmd.Args = append(cmd.Args, "--disable-slash-commands")
	})
}

// A check's recording differs from what crew sends once the check gives Claude
// Code other files to load than the recording holds.
func TestACheckRecordingDiffersWhenItsCheckGivesOtherFiles(t *testing.T) {
	cc := keptCheck(t, "a skill loads and runs", "skill").copied(t)
	path := filepath.Join(cc.dir, "1.json")
	recorded, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, bytes.Replace(recorded, []byte("PLOVER"), []byte("PIPIT"), 1), 0o644); err != nil {
		t.Fatal(err)
	}
	want := "the files crew gave claude to load in call 1 differ from the recording"
	if why := cc.stale(t).Why; !strings.HasPrefix(why, want) || !strings.Contains(why, "PIPIT") {
		t.Errorf("got %q, want %q, quoting the recorded line", why, want)
	}
}

// The MCP server's check, which no replay can show, starts its call with a
// server that writes the pid the check waits for.
func TestTheMCPServersCheckStartsAServer(t *testing.T) {
	checks := claude.Checks()
	check := checks[slices.IndexFunc(checks, func(c claude.Check) bool { return c.Name == "ending the group ends an MCP server the call started" })]
	var args []string
	run := func(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
		args = proc.Unwrap(cmd.Args)
		return nil, nil, errors.New("not started")
	}
	dir := t.TempDir()
	if err := check.Run(context.Background(), check.Implementation(run, dir), dir); err == nil {
		t.Fatal("the check passed with no call started")
	}
	i := slices.Index(args, "--mcp-config") + 1
	if i == 0 || i == len(args) {
		t.Fatalf("the call ran %q, with no --mcp-config", args)
	}
	var config struct {
		MCPServers map[string]struct{ Args []string } `json:"mcpServers"`
	}
	if err := json.Unmarshal([]byte(args[i]), &config); err != nil {
		t.Fatal(err)
	}
	if server, ok := config.MCPServers["crew-check"]; !ok || !strings.Contains(strings.Join(server.Args, " "), "> server.pid") {
		t.Errorf("the call's MCP config is %s, want a server crew-check that writes its pid to server.pid", args[i])
	}
}

// A19's check lets its call edit files only in its working directories, which
// the extra directories join, and refuses whatever else would ask: no rule
// names a path, so the directories left out of the launch fail it.
func TestTheExtraDirectoriesCheckLetsACallEditOnlyInItsWorkingDirectories(t *testing.T) {
	checks := claude.Checks()
	check := checks[slices.IndexFunc(checks, func(c claude.Check) bool { return c.Obligation == "A19" })]
	var args []string
	run := func(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
		args = proc.Unwrap(cmd.Args)
		return nil, nil, errors.New("not started")
	}
	dir := t.TempDir()
	if err := check.Run(context.Background(), check.Implementation(run, dir), dir); err == nil {
		t.Fatal("the check passed with no call started")
	}
	for _, want := range [][]string{{"--permission-mode", "acceptEdits"}, {"--permission-prompts", "none"}} {
		if i := slices.Index(args, want[0]); i < 0 || args[i+1] != want[1] {
			t.Errorf("the call ran %q, want %s %s", args, want[0], want[1])
		}
	}
	for _, rule := range args[slices.Index(args, "--allowedTools")+1:] {
		if strings.HasPrefix(rule, "-") {
			break
		}
		if !strings.HasPrefix(rule, "Bash(") {
			t.Errorf("the call allows %q, but only the commands a check names may be allowed", rule)
		}
	}
}

// ownCheck replays the check called name on its two recordings, which dir
// names. It passes the first, and fails the second, which unkept records,
// because the call didn't answer word.
func ownCheck(t *testing.T, name, dir, word string, unkept func(cmd *exec.Cmd)) {
	t.Helper()
	brokenCheck(t, keptCheck(t, name, dir), "unkept", `not the answer "`+word+`"`, unkept)
}

// brokenCheck replays cc's check on another recording of its own, named how,
// of Claude Code with what unkept takes away. It fails, and says want, on a
// recording that holds what crew sends.
func brokenCheck(t *testing.T, cc checkCase, how, want string, unkept func(cmd *exec.Cmd)) {
	t.Helper()
	cc.dir += "-" + how
	cc.unkept = unkept
	if err := cc.keeps(t, *recordings.Record); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "-record") {
		t.Errorf("on Claude Code that can't keep its promise (%s), the check gave %v, want an error saying %q, and not how to record", how, err, want)
	}
}

// keptCheck replays the check called name on its recording in dir, of Claude
// Code keeping its promise, which it passes. It returns the check's case.
func keptCheck(t *testing.T, name, dir string) checkCase {
	t.Helper()
	checks := claude.Checks()
	i := slices.IndexFunc(checks, func(c claude.Check) bool { return c.Name == name })
	if i < 0 {
		t.Fatalf("there's no check called %q", name)
	}
	cc := checkCase{dir: "testdata/check-" + dir, check: checks[i], limit: checkReplayLimit}
	if err := cc.keeps(t, *recordings.Record); err != nil {
		t.Error(err)
	}
	return cc
}

// withoutFlag is args without flag and the value after it.
func withoutFlag(args []string, flag string) []string {
	i := slices.Index(args, flag)
	if i < 0 {
		return args
	}
	return slices.Delete(slices.Clone(args), i, i+2)
}

// withSetting is args with key set to value in the settings JSON after
// --settings.
func withSetting(t *testing.T, args []string, key string, value any) []string {
	t.Helper()
	i := slices.Index(args, "--settings") + 1
	if i == 0 || i == len(args) {
		t.Fatalf("no settings in %q", args)
	}
	settings := map[string]any{}
	if err := json.Unmarshal([]byte(args[i]), &settings); err != nil {
		t.Fatal(err)
	}
	settings[key] = value
	b, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	args = slices.Clone(args)
	args[i] = string(b)
	return args
}
