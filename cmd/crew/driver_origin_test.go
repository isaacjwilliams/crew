package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// originsBranch is the commit origin's copy of the task's branch is at, or ""
// when origin has no such branch.
func (f testCrew) originsBranch(t *testing.T) string {
	t.Helper()
	at, _ := git(f.origin, "rev-parse", "--verify", "--quiet", "refs/heads/"+testBranch)
	return at
}

// driveLog is what the driver has written in the task's drive.log.
func (f testCrew) driveLog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.path("runs", "p", testTask, "drive.log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// reconnect points the worktree's origin back at the test's origin, after cutOff.
func (f testCrew) reconnect(wt gitRepo) { wt.git("remote", "set-url", "origin", f.origin) }

// Whichever way the driver exits, origin's branch is the branch here after it:
// crew pushed the commits origin lacked. Each case readies the worktree and
// says what the agent does; the driver then runs the task to its exit.
func TestDriverPushesTheBranchOnEveryWayOut(t *testing.T) {
	for name, c := range map[string]struct {
		step  worker.Step
		ready func(f testCrew, wt gitRepo) *watchedAgent
	}{
		"a commit origin lacks, at a step with nothing to run": {worker.WithUser{}, func(f testCrew, wt gitRepo) *watchedAgent {
			wt.commit("unpushed", "a.txt", "a")
			return watched(t)
		}},
		"a branch origin never had": {worker.WithUser{}, func(f testCrew, wt gitRepo) *watchedAgent {
			runIn(t, f.origin, "git", "branch", "-D", testBranch)
			wt.commit("unpushed", "a.txt", "a")
			return watched(t)
		}},
		"a rebase of commits origin has": {worker.WithUser{}, func(f testCrew, wt gitRepo) *watchedAgent {
			wt.commit("pushed", "a.txt", "a")
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
			wt.amend("a.txt", "rebased")
			return watched(t)
		}},
		"a call that moved": {worker.ProposingSplit{}, func(f testCrew, wt gitRepo) *watchedAgent {
			made := wt.commit("the call's", "a.txt", "a")
			return watched(t, agenttest.Returns(splitNaming(made)))
		}},
		"a call refused, having committed work": {worker.ProposingSplit{}, func(f testCrew, wt gitRepo) *watchedAgent {
			a := watched(t, agenttest.Returns(`{"result":{}}`))
			a.during = func() { wt.commit("the call's", "a.txt", "a") }
			return a
		}},
		"a call failed, having committed work": {worker.ProposingSplit{}, func(f testCrew, wt gitRepo) *watchedAgent {
			a := watched(t, agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}))
			a.during = func() { wt.commit("the call's", "a.txt", "a") }
			return a
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step)
			wt := gitRepo{t, task.Worktree()}
			f.driveWith(task, c.ready(f, wt)) // some cases fail, which isn't what's tested
			if here := wt.git("rev-parse", "HEAD"); f.originsBranch(t) != here {
				t.Errorf("origin's branch is at %q after the driver exits, want the branch here, %s\ndrive.log:\n%s", f.originsBranch(t), here, f.driveLog(t))
			}
		})
	}
}

// A branch origin already has whole is pushed no more.
func TestDriverPushesNothingOriginHas(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{})
	calls := logCalls(t, f.fakes)
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls.next(t) {
		if strings.Contains(call, " push ") {
			t.Errorf("the driver ran %q, with nothing to push", call)
		}
	}
}

// A spike's work stays off origin, whatever it commits.
func TestDriverNeverPushesASpike(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{}, "kind: spike")
	before := f.originsBranch(t)
	gitRepo{t, task.Worktree()}.commit("the spike's", "a.txt", "a")
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	if f.originsBranch(t) != before {
		t.Errorf("origin's branch moved to %s, though the task is a spike", f.originsBranch(t))
	}
}

// A push origin refuses holds up no move, and goes in drive.log; the next
// driver pushes once origin takes pushes.
func TestDriverPushesOnceOriginTakesPushes(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.ProposingSplit{})
	wt := gitRepo{t, task.Worktree()}
	before := f.originsBranch(t)
	made := wt.commit("unpushed", "a.txt", "a")
	cutOff(wt)
	if err := f.driveWith(task, watched(t, agenttest.Returns(splitNaming(made)))); err != nil {
		t.Fatal(err)
	}
	if moved := lastStep(t, task); moved != "size-question" {
		t.Errorf("the task is at %s with origin out of reach, want the call's move to size-question made", moved)
	}
	if f.originsBranch(t) != before {
		t.Fatalf("origin's branch moved, though it was out of reach")
	}
	if log := f.driveLog(t); !strings.Contains(log, "the branch isn't on origin: ") || !strings.Contains(log, "gone") {
		t.Errorf("drive.log holds\n%s\nwant why the branch isn't on origin, in git's words", log)
	}

	f.reconnect(wt)
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	if f.originsBranch(t) != made {
		t.Errorf("origin's branch is at %s, want the commit it lacked, %s", f.originsBranch(t), made)
	}
}

// lastStep is the step the task's newest stepped record puts it in.
func lastStep(t *testing.T, task Task) string {
	t.Helper()
	at, ok := newest(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
	if !ok {
		t.Fatal("the task is in no step")
	}
	return at.Stepped().Step
}

// Commits pushed to origin's branch from elsewhere, on top of the branch here,
// come here, and the worktree with them, whether or not a fetch here has seen
// them already.
func TestDriverTakesCommitsPushedOnTopOfItsBranch(t *testing.T) {
	for name, fetched := range map[string]bool{"not yet fetched here": false, "fetched here": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.WithUser{})
			wt := gitRepo{t, task.Worktree()}
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			if fetched {
				wt.git("fetch", "-q", "origin")
			}
			if err := f.driveWith(task, watched(t)); err != nil {
				t.Fatal(err)
			}
			if here := wt.git("rev-parse", "HEAD"); here != f.originsBranch(t) {
				t.Errorf("the branch here is at %s, want origin's, %s", here, f.originsBranch(t))
			}
			if b, err := os.ReadFile(filepath.Join(wt.repo, "theirs.txt")); err != nil || string(b) != "theirs" {
				t.Errorf("the worktree's theirs.txt holds %q, %v; want the commit from elsewhere's", b, err)
			}
		})
	}
}

// When origin's branch is at a commit the branch here never held, someone else
// pushed it: crew pushes nothing over it, and says why in drive.log, and the
// steps that don't need origin go on. Each case readies the branch here, after
// it pushed a commit and another clone pushed one on top.
func TestDriverNeverPushesPastSomeoneElsesCommits(t *testing.T) {
	for name, ready := range map[string]func(wt gitRepo){
		"not yet fetched here": func(wt gitRepo) {
			wt.commit("ours", "ours.txt", "ours")
		},
		"fetched here": func(wt gitRepo) {
			wt.commit("ours", "ours.txt", "ours")
			wt.git("fetch", "-q", "origin")
		},
		"after a rebase here": func(wt gitRepo) {
			wt.amend("ours.txt", "rebased")
			wt.git("fetch", "-q", "origin")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.ProposingSplit{})
			wt := gitRepo{t, task.Worktree()}
			wt.commit("ours, pushed", "ours.txt", "ours")
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			theirs := f.originsBranch(t)
			ready(wt)
			if err := f.driveWith(task, watched(t, agenttest.Returns(splitNaming(wt.git("rev-parse", "HEAD"))))); err != nil {
				t.Fatal(err)
			}
			if f.originsBranch(t) != theirs {
				t.Errorf("origin's branch moved from the commit pushed from elsewhere, %s, to %s", theirs, f.originsBranch(t))
			}
			if moved := lastStep(t, task); moved != "size-question" {
				t.Errorf("the task is at %s, want the call's move to size-question made", moved)
			}
			if want := "a commit the branch here never held: someone else pushed it"; !strings.Contains(f.driveLog(t), want) {
				t.Errorf("drive.log holds\n%s\nwant %q in it", f.driveLog(t), want)
			}
		})
	}
}

// evidenceRepo makes the project's evidence repo, with a first commit, and
// crew's clone of it. It returns the repo and the clone.
func (f testCrew) evidenceRepo(t *testing.T) (string, gitRepo) {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "evidence.git")
	runIn(t, filepath.Dir(remote), "git", "init", "-q", "--bare", "-b", "main", remote)
	p, err := f.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	clone := gitRepo{t, evidenceClone(p)}
	runIn(t, f.work, "git", "clone", "-q", remote, clone.repo)
	clone.commit("first")
	clone.git("push", "-q", "origin", "HEAD:main")
	return remote, clone
}

// crew's clone of the evidence repo reaches origin as the branch does: pushed
// when it holds commits origin lacks, and once origin takes pushes, when it
// doesn't at first. Its push holds up no move.
func TestDriverPushesTheEvidenceClone(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.ProposingSplit{})
	remote, clone := f.evidenceRepo(t)
	published := clone.commit(testTask+": shot.png", "shot.png", "PNG")
	cutOff(clone)
	made := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
	if err := f.driveWith(task, watched(t, agenttest.Returns(splitNaming(made)))); err != nil {
		t.Fatal(err)
	}
	if moved := lastStep(t, task); moved != "size-question" {
		t.Errorf("the task is at %s with the evidence repo out of reach, want the call's move to size-question made", moved)
	}
	if at := gitOut(t, remote, "rev-parse", "main"); at == published {
		t.Fatal("the evidence reached a repo that was out of reach")
	}
	if !strings.Contains(f.driveLog(t), "the evidence clone isn't on origin: ") {
		t.Errorf("drive.log holds\n%s\nwant why the evidence clone isn't on origin", f.driveLog(t))
	}

	clone.git("remote", "set-url", "origin", remote)
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	if at := gitOut(t, remote, "rev-parse", "main"); at != published {
		t.Errorf("the evidence repo's main is at %s, want the clone's commit %s", at, published)
	}
}
