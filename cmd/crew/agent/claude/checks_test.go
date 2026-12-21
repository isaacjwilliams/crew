package claude_test

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// Claude Code's own checks (claude.Checks), each replayed on two recordings of
// real Claude Code: one keeping the check's promise, and one that can't. The
// second is recorded with what the check gives Claude Code still in its
// scratch directory, but with a command line that keeps Claude Code from
// loading or firing it. The MCP server's check has no recordings: it waits for
// the pid of a server, and a replay starts no server.

func TestARoleProfileIsLoaded(t *testing.T) {
	ownCheck(t, "--agent loads the role's profile", "profile", "HERON", func(_ int, args []string) []string {
		return withoutFlag(args, "--agent")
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
	ownCheck(t, "a PostToolUse hook fires", "hook", "MAGPIE", func(_ int, args []string) []string {
		return withSetting(t, args, "disableAllHooks", true)
	})
}

func TestASkillLoadsAndRuns(t *testing.T) {
	ownCheck(t, "a skill loads and runs", "skill", "PLOVER", func(_ int, args []string) []string {
		return append(args, "--disable-slash-commands")
	})
}

// ownCheck replays the check called name on its two recordings, which dir
// names. It passes the first, and fails the second, which unkept records,
// because the call didn't answer word.
func ownCheck(t *testing.T, name, dir, word string, unkept func(n int, args []string) []string) {
	t.Helper()
	kept := keptCheck(t, name, dir)
	kept.dir += "-unkept"
	kept.unkept = unkept
	if err := kept.keeps(t, *record); err == nil || !strings.Contains(err.Error(), `not the answer "`+word+`"`) {
		t.Errorf("on Claude Code that can't keep its promise, the check gave %v, want an error saying the answer wasn't %q", err, word)
	}
}

// keptCheck replays the check called name on its recording in dir, of Claude
// Code keeping its promise, which it passes. It returns the check's case.
func keptCheck(t *testing.T, name, dir string) checkCase {
	t.Helper()
	i := slices.IndexFunc(claude.Checks(), func(c claude.Check) bool { return c.Name == name })
	if i < 0 {
		t.Fatalf("there's no check called %q", name)
	}
	cc := checkCase{dir: "testdata/check-" + dir, check: claude.Checks()[i], limit: checkReplayLimit}
	if err := cc.keeps(t, *record); err != nil {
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
