package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A Claude Code session's Bash has no terminal, so crew says where to run it instead.
func TestAttachNeedsATerminal(t *testing.T) {
	f := newTestCrew(t, "git")
	refuses(t, f, f.taskAt(t, worker.Implementing{}),
		"crew attach needs your own terminal, not a Claude Code session or a pipe; run 'crew attach 001-task' in one", "attach", testTask)
}
