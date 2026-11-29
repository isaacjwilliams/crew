package main

import (
	"path/filepath"
	"testing"
)

// With Worktrunk, crew removes a task's worktree through wt, and reports
// whether wt did. It leaves the worktree where it is when wt fails.
func TestWorktreeRemoveThroughWorktrunk(t *testing.T) {
	f := newTestCrew(t, "worktrunk")
	f.task(t)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	logf := filepath.Join(t.TempDir(), "wt.log")

	f.fakes.wt.RemoveFails = true
	if removed, err := p.worktreeRemove(f.worktree(), false, logf); err != nil || removed {
		t.Errorf("worktreeRemove with wt failing = %v, %v; want false, nil", removed, err)
	}
	if !isDir(f.worktree()) {
		t.Error("the worktree is gone though wt failed")
	}

	f.fakes.wt.RemoveFails = false
	if removed, err := p.worktreeRemove(f.worktree(), false, logf); err != nil || !removed {
		t.Errorf("worktreeRemove = %v, %v; want true, nil", removed, err)
	}
	if isDir(f.worktree()) {
		t.Error("the worktree is still there after wt removed it")
	}
}
