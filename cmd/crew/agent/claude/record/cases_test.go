package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// A Haiku case still runs on another model when its role's profile pins one.
func TestCheckRefusesARoleWhoseProfilePinsAnotherModel(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "agents"), 0o755)
	profile := "---\nname: casual-observer\nmodel: sonnet\n---\n"
	if err := os.WriteFile(filepath.Join(root, "agents", "casual-observer.md"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	rc := recordedCase{name: "c", role: agent.Observer, model: "haiku"}
	want := `c's role casual-observer runs on "sonnet", as agents/casual-observer.md pins it: recordings run on Haiku only`
	if err := rc.check(root); err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// A step waits for the line that shows its moment: a command's task_started,
// not the assistant's tool_use before it, and a result that ends a turn, not
// an empty one.
func TestATriggerShowsOnlyTheLineOfItsMoment(t *testing.T) {
	for _, tc := range []struct {
		name  string
		when  trigger
		line  claude.Line
		shows bool
	}{
		{"a command starting", commandRuns, claude.Line{Type: "system", Subtype: "task_started"}, true},
		{"the assistant asking for the command", commandRuns, claude.Line{Type: "assistant"}, false},
		{"a result that ends a turn", turnEnds, claude.Line{Type: "result", TerminalReason: "completed"}, true},
		{"an empty result", turnEnds, claude.Line{Type: "result"}, false},
	} {
		if got := tc.when.shows(tc.line); got != tc.shows {
			t.Errorf("%s: shows %v, want %v", tc.name, got, tc.shows)
		}
	}
}
