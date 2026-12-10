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
// once systemd-run has moved it. The move must come before the limit, when the
// group is listed: a call the listing still found would be stopped through the
// group, and the test would pass without the fallback. The limit starts after
// started, so a move before started plus the limit came before it.
func TestACallThatLeftItsGroupIsStoppedAtItsLimit(t *testing.T) {
	requireCallGroups(t)
	t.Cleanup(quietStops())
	moved := filepath.Join(t.TempDir(), "moved")
	cmd := exec.Command("sh", "-c", `exec systemd-run --user --scope --collect --quiet -- sh -c 'echo > "$0"; exec sleep 600' "$0"`, moved)
	started := time.Now()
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
	// A file's time comes from a clock that can run a few milliseconds behind.
	if info, err := os.Stat(moved); err != nil {
		t.Skip("the call was stopped before it left its group, so this run can't show the fallback")
	} else if after := info.ModTime().Sub(started); after > 2*time.Second-50*time.Millisecond {
		t.Skipf("the call left its group %v after it started, too near its 2s limit to show the fallback", after)
	}
}
