package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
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

	f.fakes.wt.RemoveFails = true
	why, err := p.worktreeRemove(f.worktree(), false, logf)
	if want := "✗ Cannot remove: worktree has changes\n(full output in " + logf + ")"; err != nil || !strings.HasSuffix(why, want) {
		t.Errorf("worktreeRemove with wt failing = %q, %v; want how wt failed, and where its output is", why, err)
	}
	if !isDir(f.worktree()) {
		t.Error("the worktree is gone though wt failed")
	}

	f.fakes.wt.RemoveFails = false
	if why, err := p.worktreeRemove(f.worktree(), false, logf); err != nil || why != "" {
		t.Errorf("worktreeRemove = %q, %v; want no refusal", why, err)
	}
	if isDir(f.worktree()) {
		t.Error("the worktree is still there after wt removed it")
	}
}

// When git won't remove a worktree, crew leaves it where it is and gives back why.
func TestWorktreeRemoveSaysWhyGitRefuses(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	gitRepo{t, f.repo}.git("worktree", "lock", f.worktree())
	why, err := p.worktreeRemove(f.worktree(), true, "")
	if want := "cannot remove a locked working tree"; err != nil || !strings.Contains(why, want) {
		t.Errorf("worktreeRemove of a locked worktree = %q, %v; want git's reason, %q", why, err, want)
	}
	if !isDir(f.worktree()) {
		t.Error("the worktree is gone though git refused to remove it")
	}
}

// A worktree the task doesn't record is left from a dispatch that was stopped or
// failed while it made one, so nothing starts in it.
func TestSetupWorktreeRefusesOneThatADispatchLeft(t *testing.T) {
	for tool, unfinished := range map[string]string{"git": "that didn't finish", "worktrunk": "whose Worktrunk setup failed"} {
		t.Run(tool, func(t *testing.T) {
			f := newTestCrew(t, tool)
			task := f.task(t)
			f.set(t, task, "worktree", "")
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			_, _, err = f.setupWorktree(p, task, f.worktree(), task.Branch(), "main", io.Discard)
			if want := f.worktree() + " is left over from a dispatch " + unfinished + "; run 'crew cleanup 001-task --force' and dispatch again"; err == nil || err.Error() != want {
				t.Errorf("setupWorktree = %v, want %q", err, want)
			}
		})
	}
}

// A worktree that's already here is given the WORKTREE_COPY files it lacks, before
// a session starts in it again.
func TestSetupWorktreeCopiesWhatAWorktreeHereLacks(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.setting(t, "WORKTREE_COPY=.env.local")
	if err := os.WriteFile(filepath.Join(f.repo, ".env.local"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	onlyOnPath(t, "git", "cp") // crew copies WORKTREE_COPY files with cp

	if _, _, err := f.setupWorktree(p, task, f.worktree(), task.Branch(), "main", io.Discard); err != nil {
		t.Fatal(err)
	}
	if !exists(filepath.Join(f.worktree(), ".env.local")) {
		t.Error("the worktree has no .env.local")
	}
}

// A wt that crew stopped at its limit failed because it timed out: what its hooks
// said before that is no reason.
func TestWorktrunkSaysItTimedOut(t *testing.T) {
	f := newTestCrew(t, "worktrunk")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	shorten(t, &wtLimit, 50*time.Millisecond)
	t.Cleanup(quietStops())
	f.fakes.hang("wt")
	wt, logf := filepath.Join(t.TempDir(), "wt"), filepath.Join(t.TempDir(), "wt.log")

	err = p.worktreeCreate(wt, "agent/new", "main", logf, io.Discard)
	if want := "It ended:\ntimed out after 50ms"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("worktreeCreate = %v, want it to end %q", err, want)
	}
	why, err := p.worktreeRemove(wt, false, logf)
	if want := "timed out after 50ms\n(full output in " + logf + ")"; err != nil || why != want {
		t.Errorf("worktreeRemove = %q, %v; want %q", why, err, want)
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

// holdWorktreeHooks holds Worktrunk's wt switch, which runs the repo's hooks,
// until the test lets it go.
func holdWorktreeHooks(t *testing.T, f testCrew) (started, release func()) {
	return holdRun(t, f, "crew never made the worktree", "wt", "-C", f.repo, "switch")
}

// While crew makes a worktree for a task that moved here, another crew command
// takes the ledger lock at once, and what it writes stays.
func TestNoCrewCommandWaitsWhileAWorktreeIsMade(t *testing.T) {
	for _, m := range []struct {
		name string
		make func(f testCrew, p *Project, task Task) error
	}{
		{"the driver", func(f testCrew, _ *Project, task Task) error { return driver{Crew: f.Crew, task: task}.needWorktree() }},
		{"ensureWorktree", func(f testCrew, p *Project, task Task) error { _, err := f.ensureWorktree(p, task); return err }},
	} {
		for _, h := range []struct {
			name, tool string
			hold       func(t *testing.T, f testCrew) (started, release func())
		}{
			{"fetches", "git", holdFetch},
			{"runs the worktree's hooks", "worktrunk", holdWorktreeHooks},
		} {
			t.Run(m.name+" "+h.name, func(t *testing.T) {
				f := newTestCrew(t, h.tool)
				// Any step would do: the task only has to be dispatched, in a
				// committed ledger.
				task := f.taskAt(t, worker.AddressingObserver{})
				f.movesHere(t, task)
				p, err := f.loadProject("p")
				if err != nil {
					t.Fatal(err)
				}
				started, release := h.hold(t, f)
				made := make(chan error, 1)
				go func() { made <- m.make(f, p, task) }()
				started()
				landed := f.logMeanwhile(t, task)
				release()
				if err := <-made; err != nil {
					t.Fatalf("the worktree wasn't made: %v", err)
				}
				landed()
				f.wantWorktree(t, task, f.originsBranch(t))
			})
		}
	}
}
