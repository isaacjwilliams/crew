package main

import (
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// With Worktrunk, crew removes a task's worktree through wt, and reports
// whether wt did. When wt fails, it leaves the worktree where it is and says why.
func TestWorktreeRemoveThroughWorktrunk(t *testing.T) {
	f := newTestCrew(t, "worktrunk")
	f.task(t)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	logf := filepath.Join(t.TempDir(), "wt.log")

	var said strings.Builder
	f.fakes.wt.RemoveFails = true
	if removed, err := p.worktreeRemove(f.worktree(), false, logf, &said); err != nil || removed {
		t.Errorf("worktreeRemove with wt failing = %v, %v; want false, nil", removed, err)
	}
	if !isDir(f.worktree()) {
		t.Error("the worktree is gone though wt failed")
	}
	if !strings.HasSuffix(said.String(), "✗ Cannot remove: worktree has changes\ncrew: full output in "+logf+"\n") {
		t.Errorf("worktreeRemove says\n%s\nwant how wt failed, and where its output is", said.String())
	}

	f.fakes.wt.RemoveFails = false
	if removed, err := p.worktreeRemove(f.worktree(), false, logf, io.Discard); err != nil || !removed {
		t.Errorf("worktreeRemove = %v, %v; want true, nil", removed, err)
	}
	if isDir(f.worktree()) {
		t.Error("the worktree is still there after wt removed it")
	}
}

// A git worktree add whose hook runs past git's limit fails saying it timed
// out: what the hook said before it was stopped is no reason.
func TestWorktreeCreateSaysAHookTimedOut(t *testing.T) {
	f := newTestCrew(t, "git")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	hooks := t.TempDir()
	writeScript(t, filepath.Join(hooks, "post-checkout"), "echo setting up; /bin/sleep 600")
	// Over TestMain's setting, which turns hooks off.
	t.Setenv("GIT_CONFIG_KEY_3", "core.hooksPath")
	t.Setenv("GIT_CONFIG_VALUE_3", hooks)
	t.Setenv("GIT_CONFIG_COUNT", "4")
	shorten(t, &gitHookLimit, 300*time.Millisecond)
	t.Cleanup(quietStops())
	wt := filepath.Join(t.TempDir(), "wt")
	err = p.worktreeCreate(wt, "agent/new", "main", filepath.Join(t.TempDir(), "wt.log"), nil)
	if want := "git couldn't create the worktree: timed out after 300ms"; err == nil || err.Error() != want {
		t.Errorf("worktreeCreate = %v, want %q", err, want)
	}
}
