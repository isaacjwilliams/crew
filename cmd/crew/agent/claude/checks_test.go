package claude_test

import (
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// Claude Code's own checks (claude.Checks), each replayed on two recordings:
// one of Claude Code keeping the check's promise, and one of Claude Code
// without the profile, hook or skill the check puts in its scratch directory.
// The MCP server's check has none: it waits for the pid of a server, and a
// replay starts no server. It's left to a live run by crew doctor.

func TestARoleProfileIsLoaded(t *testing.T) {
	ownCheck(t, "--agent loads the role's profile", "profile", "HERON")
}

func TestAResumedCallKeepsItsRole(t *testing.T) {
	ownCheck(t, "a resumed call keeps its role", "resumed-role", "HERON")
}

func TestAPostToolUseHookFires(t *testing.T) {
	ownCheck(t, "a PostToolUse hook fires", "hook", "MAGPIE")
}

func TestASkillLoadsAndRuns(t *testing.T) {
	ownCheck(t, "a skill loads and runs", "skill", "PLOVER")
}

// ownCheck replays the check called name on its two recordings, which dir
// names. It passes the first, and fails the second because the call didn't
// answer word.
func ownCheck(t *testing.T, name, dir, word string) {
	t.Helper()
	for _, check := range claude.Checks() {
		if check.Name != name {
			continue
		}
		kept := checkCase{dir: "testdata/check-" + dir, check: check, limit: replayLimit}
		if err := kept.keeps(t, *record); err != nil {
			t.Error(err)
		}
		unkept := kept
		unkept.dir += "-unkept"
		unkept.unkept = true
		if err := unkept.keeps(t, *record); err == nil || !strings.Contains(err.Error(), `not the answer "`+word+`"`) {
			t.Errorf("without what it checks, the check gave %v, want an error saying the answer wasn't %q", err, word)
		}
		return
	}
	t.Fatalf("there's no check called %q", name)
}
