package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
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
