package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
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

// What git leaves when it's killed while it makes or removes a worktree goes, and
// crew can make a worktree there again.
func TestRemovePartialClearsWhatGitLeft(t *testing.T) {
	for name, left := range map[string]func(t *testing.T, repo gitRepo, wt string){
		"a locked folder without its link to git": func(t *testing.T, repo gitRepo, wt string) {
			repo.git("worktree", "lock", wt)
			removeAll(t, filepath.Join(wt, ".git"))
		},
		"a lock on a folder that's gone": func(t *testing.T, repo gitRepo, wt string) {
			repo.git("worktree", "lock", wt)
			removeAll(t, wt)
		},
		"an empty folder git doesn't list": func(t *testing.T, repo gitRepo, wt string) {
			repo.git("worktree", "remove", wt)
			if err := os.Mkdir(wt, 0o755); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.task(t)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			repo, wt := gitRepo{t, f.repo}, f.worktree()
			left(t, repo, wt)
			if err := p.removePartial(wt); err != nil {
				t.Fatal(err)
			}
			if exists(wt) {
				t.Error("the folder is still there")
			}
			if err := p.worktreeCreate(wt, testBranch, "", filepath.Join(t.TempDir(), "wt.log"), nil); err != nil {
				t.Error(err)
			}
		})
	}
}

// Anything git didn't leave may be someone's, and stays.
func TestRemovePartialKeepsWhatMayBeSomeones(t *testing.T) {
	aFile := func(t *testing.T, wt string) (kept string) {
		if err := os.WriteFile(wt, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return wt
	}
	for name, c := range map[string]struct {
		listed bool // git still lists a worktree there
		put    func(t *testing.T, wt string) (kept string)
	}{
		"a folder with a file in it": {false, func(t *testing.T, wt string) string {
			if err := os.Mkdir(wt, 0o755); err != nil {
				t.Fatal(err)
			}
			return aFile(t, filepath.Join(wt, "theirs.txt"))
		}},
		"a file":                            {false, aFile},
		"a file where git lists a worktree": {true, aFile},
		"a link to a folder": {false, func(t *testing.T, wt string) string {
			if err := os.Symlink(t.TempDir(), wt); err != nil {
				t.Fatal(err)
			}
			return wt
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.task(t)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			wt := f.worktree()
			removeAll(t, wt)
			if !c.listed {
				gitRepo{t, f.repo}.git("worktree", "prune")
			}
			kept := c.put(t, wt)
			if err := p.removePartial(wt); err != nil {
				t.Fatal(err)
			}
			if !exists(kept) {
				t.Error("crew removed it")
			}
		})
	}
}

// removeAll removes path and all it holds.
func removeAll(t *testing.T, path string) {
	t.Helper()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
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
