package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// A call past its limit is stopped, though ending its group finds nothing to
// stop: here the call has moved into a scope of its own. It writes moved only
// once systemd-run has moved it, and dies on the TERM before it could if it
// were stopped first, so the file shows the move came before the stop.
func TestACallThatLeftItsGroupIsStoppedAtItsLimit(t *testing.T) {
	requireCallGroups(t)
	t.Cleanup(quietStops())
	moved := filepath.Join(t.TempDir(), "moved")
	cmd := exec.Command("sh", "-c", `exec systemd-run --user --scope --collect --quiet -- sh -c 'echo > "$0"; exec sleep 600' "$0"`, moved)
	done := make(chan error, 1)
	go func() { done <- runWithin(cmd, limit(2*time.Second)) }()
	select {
	case err := <-done:
		if !errors.As(err, new(timedOut)) {
			t.Errorf("the call gave %v, want it timed out", err)
		}
	case <-time.After(15 * time.Second):
		cmd.Process.Kill()
		t.Fatal("the call still ran 15s after its limit")
	}
	if _, err := os.Stat(moved); err != nil {
		t.Errorf("the call hadn't left its group by its limit, so this test didn't reach a call the group no longer holds: %v", err)
	}
}
