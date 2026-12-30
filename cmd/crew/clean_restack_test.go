package main

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The parent of handedOverOnAParent's task, and its branch.
const (
	parentTask   = "000-parent"
	parentBranch = "agent/parent"
)

// handedOverOnAParent is a task handed over while stacked on parentTask: its
// branch holds the parent's two commits and two of its own, all pushed, with
// evidence recorded on its own work, and its open PR targets the parent's
// branch with the body the hand-over wrote. It gives back that body.
//
// Making it takes about a hundred git processes, so the first test that needs
// it makes it, and each test gets a copy. The copy is always put where the first
// was made, since its files name each other by their full paths. A test gets
// only those files and the PR: whatever else making them leaves in the fakes or
// the environment is lost.
func handedOverOnAParent(t *testing.T) (testCrew, Task, string) {
	t.Helper()
	startingStack.once.Do(func() {
		dir, err := os.MkdirTemp("", "crew-starting-stack")
		if err != nil {
			t.Fatal(err)
		}
		startingStack.dir = dir
		made := filepath.Join(dir, "test")
		pr := makeHandedOver(t, made)
		if err := os.Rename(made, filepath.Join(dir, "kept")); err != nil {
			t.Fatal(err)
		}
		startingStack.pr = &pr
	})
	if startingStack.pr == nil {
		t.Fatal("the starting stack wasn't made")
	}
	dir := filepath.Join(startingStack.dir, "test")
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(startingStack.dir, "kept"))); err != nil {
		t.Fatal(err)
	}
	f := testCrewIn(t, dir)
	f.readSettings(t)
	f.fakes.gh.PRs = []fakePR{*startingStack.pr}
	return f, Task{Doc{Path: f.path("projects", "p", "tasks", testTask+".md")}}, startingStack.pr.Body
}

// startingStack is what handedOverOnAParent starts each test with: the files
// under dir/kept, and the PR, which is nil until they're made. TestMain removes
// dir.
var startingStack struct {
	once sync.Once
	dir  string
	pr   *fakePR
}

// makeHandedOver makes handedOverOnAParent's files under dir, and gives back
// its PR.
func makeHandedOver(t *testing.T, dir string) fakePR {
	t.Helper()
	f := newTestCrewIn(t, dir, "git")
	g := gitRepo{t, f.repo}
	g.git("push", "-q", "origin", "main:refs/heads/"+parentBranch)
	f.pushFromElsewhere(t, parentBranch, "parent.go", "package a // the parent's first\n")
	f.pushFromElsewhere(t, parentBranch, "parent2.go", "package a // the parent's second\n")
	g.git("fetch", "-q", "origin")
	parentTip := g.git("rev-parse", "origin/"+parentBranch)
	reportTask(t, f.Crew, "p", parentTask, false, "project: p", "status: pr-open", "base: main", "branch: "+parentBranch)

	task := f.task(t, "risk: medium", "auto_review: no", "pr: "+testPR, "base: "+parentBranch, "base_sha: "+parentTip, "pr_base: "+parentBranch, "pr_state: open")
	body := strings.Replace(contents(t, task.Doc), "## Log\n", "## Acceptance criteria\n- It pages.\n- It sorts.\n- User check: it looks right.\n\n## Log\n", 1)
	if err := os.WriteFile(task.Path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeLedgerFormat(task.projectDir()); err != nil {
		t.Fatal(err)
	}
	runIn(t, f.Home, "git", "add", "-A")
	runIn(t, f.Home, "git", "commit", "-qm", "task")

	wt := gitRepo{t, f.worktree()}
	wt.git("merge", "-q", "--ff-only", parentTip)
	wt.commit("page", "page.go", "package a // pages\n")
	sha := wt.commit("sort", "sort.go", "package a // sorts\n")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	pr := prOpen()
	pr.Base = parentBranch
	f.fakes.gh.PRs = []fakePR{pr}

	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	recordPRBody(t, task, "Stacked on #11.\n\nAdds paging.\n")
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	f.unlock()
	return f.fakes.gh.PRs[0]
}

// parent is handedOverOnAParent's parent task.
func (f testCrew) parent() Task {
	return Task{Doc{Path: f.path("projects", "p", "tasks", parentTask+".md")}}
}

// A parentMove is a way a parent moves that a clean restack follows: move moves
// it, and gives back the commit and the base the task's branch belongs on now.
type parentMove struct {
	name string
	move func(t *testing.T, f testCrew) (onto, base string)
}

var parentMoves = []parentMove{
	{"a parent that got new commits", func(t *testing.T, f testCrew) (string, string) {
		f.pushFromElsewhere(t, parentBranch, "parent3.go", "package a // the parent's third\n")
		return gitRepo{t, f.origin}.git("rev-parse", parentBranch), parentBranch
	}},
	{"a parent squash-merged from several commits", func(t *testing.T, f testCrew) (string, string) {
		f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
		gitRepo{t, f.origin}.git("branch", "-D", parentBranch)
		if err := f.parent().SetStatus(Merged, "crew sync"); err != nil {
			t.Fatal(err)
		}
		return gitRepo{t, f.origin}.git("rev-parse", "main"), "main"
	}},
	{"a parent that was itself rebased", func(t *testing.T, f testCrew) (string, string) {
		f.pushFromElsewhere(t, "main", "main.go", "package a // main moved on\n")
		g := gitRepo{t, filepath.Join(t.TempDir(), "rebaser")}
		runIn(t, f.origin, "git", "clone", "-q", "-b", parentBranch, f.origin, g.repo)
		g.git("rebase", "-q", "origin/main")
		g.git("push", "-q", "--force", "origin", "HEAD:"+parentBranch)
		return g.git("rev-parse", "HEAD"), parentBranch
	}},
}

// squashMergedBranchKept is a merge that leaves the parent's branch on origin,
// where git still finds the task's branch starting on it.
var squashMergedBranchKept = parentMove{"a parent squash-merged whose branch origin keeps", func(t *testing.T, f testCrew) (string, string) {
	f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
	if err := f.parent().SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
	return gitRepo{t, f.origin}.git("rev-parse", "main"), "main"
}}

var allParentMoves = append(slices.Clone(parentMoves), squashMergedBranchKept)

// restack runs the old crew restack on the task, which no command runs any more
// (restackByWorker), and gives back the ledger lock it may have kept.
func (f testCrew) restack() error {
	err := restackByWorker(f.Crew, []string{testTask})
	f.unlock()
	return err
}

// sendARound records a new review round for task and sends it with crew
// followup.
func (f testCrew) sendARound(t *testing.T, task Task) {
	t.Helper()
	if err := task.Set("review_rounds", "1"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.followupInProcess(t, task, followupWith{}); err != nil {
		t.Fatalf("followup: %v", err)
	}
}

// After a clean restack, the worker's next round resumes its own session.
func TestARoundAfterACleanRestackResumesTheWorker(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.resumable(t, task)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	f.sendARound(t, task)
	if got := f.lastLaunch(t); !slices.Equal(got[:3], []string{"--resume", "w1-session", "--bg"}) {
		t.Errorf("claude ran with %q, want a resume of w1-session", got)
	}
}

// conflictingParent gives the parent a commit that changes page.go, which the
// task's own work adds too, so the task's rebase stops on it.
func conflictingParent(t *testing.T, f testCrew) {
	f.pushFromElsewhere(t, parentBranch, "page.go", "package a // the parent pages its own way\n")
}

// crew restack leaves a rebase that needs judgment to a restack session on Sonnet, told
// what stopped crew's own.
func TestCrewRestackTellsItsSessionWhatStoppedIt(t *testing.T) {
	for name, c := range map[string]struct {
		stop func(t *testing.T, f testCrew)
		told string
	}{
		"a conflict": {conflictingParent, "crew tried this restack itself, and it stopped on conflicts in page.go. Your branch is where it was."},
		"uncommitted changes": {func(t *testing.T, f testCrew) {
			gitRepo{t, f.worktree()}.write("page.go", "package a // half done\n")
		}, uncommittedChanges + " Once they're committed, restack as below."},
		"a worktree off its branch": {func(t *testing.T, f testCrew) {
			gitRepo{t, f.worktree()}.git("switch", "-q", "-c", "elsewhere")
		}, "Your worktree doesn't have your branch " + testBranch + " checked out, so crew didn't restack it itself."},
		"git": {func(t *testing.T, f testCrew) { gitHook(t, f.repo, "pre-rebase", "exit 1") },
			"crew tried this restack itself, and git stopped it: error: The pre-rebase hook refused to rebase. Your branch is where it was."},
		"a change made in a merge": {func(t *testing.T, f testCrew) { f.changeInAMerge(t) },
			"crew tried this restack itself, and the rebase changed your branch's work: a change made only in a merge commit, say, which a rebase drops. Your branch is where it was."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			c.stop(t, f)
			parentGetsCommits(t, f)
			before := f.branchState(t)

			if err := f.restack(); err != nil {
				t.Fatalf("restack: %v", err)
			}
			f.wantASessionTold(t, c.told, before)
			if l := f.lastLaunch(t); !strings.Contains(strings.Join(l, " "), "--model sonnet") || task.Status() != Working {
				t.Errorf("the restack session started with %q, and the task is %s; want it on Sonnet, and working", l, task.Status())
			}
		})
	}
}

// A worker that another crew command resumes while a restack waits for the
// lock is busy by the time the restack has it, and the restack waits for it.
func TestRestackWaitsForAWorkerResumedWhileItWaitedForTheLock(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentMoves[0].move(t, f)
	gitRepo{t, f.repo}.git("fetch", "-q", "origin")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	before, state := contents(t, task.Doc), f.branchState(t)
	other, err := flock(f.path(".crew.lock"), 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.onSleep = func(time.Duration) {
		f.fakes.change(func() { f.workers("working", true) })
		other.Close()
	}

	err = f.sendRebase(p, f.branches("p"), task, f.parent(), "", false)
	f.unlock()
	if err == nil || !strings.HasPrefix(err.Error(), "worker w1 is busy (") {
		t.Errorf("restack once the worker was resumed = %v, want it to wait", err)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the restack changed the task file to\n%s\nfrom\n%s", after, before)
	}
	if after := f.branchState(t); after != state {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, state)
	}
}

// While crew restack waits for the ledger lock, the command that holds it can
// change what the restack was planned on. Once it has the lock, the restack
// looks again, and changes nothing when the plan no longer holds: no session,
// no move of the branch here or on origin, no change to the PR, and nothing
// recorded.
func TestRestackRechecksItsPlanUnderTheLock(t *testing.T) {
	for _, c := range []struct {
		name string
		// change is what the command holding the lock does.
		change func(t *testing.T, f testCrew, task Task)
		want   string
	}{
		{"a task that moved on", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(AddressingFeedback, "crew followup"); err != nil {
				t.Fatal(err)
			}
		}, testTask + " is addressing-feedback now; not restacking it"},
		{"a project that paused", func(t *testing.T, f testCrew, task Task) {
			writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused")
		}, "p is paused; 'crew resume --project p' lets its work go on"},
		{"a task moved to another base", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("base", "main"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a task moved to another branch", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("branch", "agent/renamed"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a parent moved to another branch", func(t *testing.T, f testCrew, task Task) {
			repo := gitRepo{t, f.repo}
			repo.git("push", "-q", "origin", "refs/remotes/origin/"+parentBranch+":refs/heads/agent/parent-renamed")
			repo.git("fetch", "-q", "origin")
			if err := f.parent().Set("branch", "agent/parent-renamed"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a parent that merged", func(t *testing.T, f testCrew, task Task) {
			if err := f.parent().SetStatus(Merged, "crew sync"); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s restack onto "},
		{"a restack sent meanwhile", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("restack_sent", gitRepo{t, f.repo}.git("rev-parse", "origin/"+parentBranch)); err != nil {
				t.Fatal(err)
			}
		}, testTask + "'s worker was already asked to restack onto "},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			f.pushFromElsewhere(t, parentBranch, "parent3.go", "package a // the parent's third\n")
			gitRepo{t, f.repo}.git("fetch", "-q", "origin")
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			pr, state := f.fakes.gh.PRs[0], f.branchState(t)
			other, err := flock(f.path(".crew.lock"), 0, time.Sleep)
			if err != nil {
				t.Fatal(err)
			}
			var changed string
			f.fakes.onSleep = func(time.Duration) {
				if changed == "" {
					c.change(t, f, task)
					changed = contents(t, task.Doc)
					other.Close()
				}
			}

			err = f.sendRebase(p, f.branches("p"), task, f.parent(), "", false)
			f.unlock()
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("the restack = %v, want it to start %q", err, c.want)
			}
			if n := len(f.fakes.claude.Launches); n != 0 {
				t.Errorf("the restack started %d session(s), want none", n)
			}
			if after := f.branchState(t); after != state {
				t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, state)
			}
			if after := f.fakes.gh.PRs[0]; after.Base != pr.Base || after.Body != pr.Body {
				t.Errorf("the PR targets %s with the body\n%s\nwant %s and\n%s", after.Base, after.Body, pr.Base, pr.Body)
			}
			if after := contents(t, task.Doc); after != changed {
				t.Errorf("the restack changed the task file to\n%s\nfrom\n%s", after, changed)
			}
		})
	}
}

// An idle worker whose process is still open could take a prompt while crew
// rewrites its worktree: crew closes it first, and restacks with no session.
func TestRestackClosesAnIdleWorkersOpenProcess(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", true)
	parentMoves[0].move(t, f)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if w := f.fakes.claude.job("w1"); w.Open {
		t.Error("the worker's process is still open after the restack")
	}
	if why := f.branches("p").restackReason(task, f.repo); why != "" || len(f.fakes.claude.Launches) != 0 {
		t.Errorf("crew still says %q, and started %d session(s); want it restacked, with none", why, len(f.fakes.claude.Launches))
	}
	if session := task.Get("worker_session"); session != "w1-session" {
		t.Errorf("the worker on record is %q, want w1-session, for the next round to resume", session)
	}
}

// While crew restack waits for an idle worker's process to close, another
// crew command takes the ledger lock at once, and what it writes stays.
func TestNoCrewCommandWaitsOnTheWorkerARestackCloses(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", true)
	parentMoves[0].move(t, f)
	var landed func()
	f.whileRuns([]string{"claude", "stop", "w1"}, func() { landed = f.logMeanwhile(t, task) })

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if landed == nil {
		t.Fatal("restack never closed the worker's process")
	}
	landed()
	if why := f.branches("p").restackReason(task, f.repo); why != "" {
		t.Errorf("crew still says %q after the restack", why)
	}
}

// crew restack checks again once the worker's process has closed: a worker
// resumed meanwhile would work beside the rebase, whether the task records its
// new job or not, and a task set back to its worker is no longer the
// restack's. Either way crew leaves the worker and the branch alone, and sends
// no rebase.
func TestRestackChecksAgainOnceTheWorkersProcessCloses(t *testing.T) {
	for _, c := range []struct {
		name      string
		meanwhile func(t *testing.T, f testCrew, task Task)
		refused   string // <onto> stands for the parent's commit the restack was onto
	}{
		{"its worker resumed", func(t *testing.T, f testCrew, task Task) {
			// As a resume from agent view would: a new job of the same session.
			f.fakes.change(func() {
				f.fakes.claude.Jobs = append(f.fakes.claude.Jobs, fakeJob{ID: "w2", State: "working", Status: "busy", SessionID: "w1-session", Open: true})
			})
			if err := task.Set("worker_job", "w2"); err != nil {
				t.Error(err)
			}
		}, "worker w2 is busy (working). Run 'crew restack 001-task' once it's free"},
		{"its worker resumed outside crew", func(t *testing.T, f testCrew, task Task) {
			// From agent view say: the task still records the closed job.
			f.fakes.change(func() {
				f.fakes.claude.Jobs = append(f.fakes.claude.Jobs, fakeJob{ID: "w2", State: "working", Status: "busy", SessionID: "w1-session", Open: true})
			})
		}, "001-task's restack onto <onto> changed since crew worked it out; not sending it, and 'crew restack 001-task' works it out again"},
		{"set back to its worker", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
				t.Error(err)
			}
		}, "001-task is addressing-feedback now; not restacking it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", true)
			onto, _ := parentMoves[0].move(t, f)
			f.whileRuns([]string{"claude", "stop", "w1"}, func() {
				other := f.another()
				defer other.unlock()
				if err := other.lock(); err != nil {
					t.Error(err)
					return
				}
				c.meanwhile(t, f, task)
			})
			before := f.branchState(t)

			err := f.restack()
			if want := strings.ReplaceAll(c.refused, "<onto>", onto[:12]); err == nil || err.Error() != want {
				t.Errorf("restack = %v, want %q", err, want)
			}
			if after := f.branchState(t); after != before {
				t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
			}
			if slices.Contains(f.fakes.ran, "claude stop w2") || len(f.fakes.claude.Launches) != 0 {
				t.Errorf("the restack ran %q; want it to leave the resumed worker alone and start no session", f.fakes.ran)
			}
		})
	}
}

// changeInAMerge gives the task's branch, and origin's, a merge commit with a
// change of its own, which a rebase drops.
func (f testCrew) changeInAMerge(t *testing.T) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", "-c", "side")
	wt.commit("side", "side.go", "package a // on the side\n")
	wt.git("switch", "-q", testBranch)
	wt.git("merge", "-q", "--no-ff", "--no-commit", "side")
	wt.write("merged.go", "package a // made in the merge\n")
	wt.git("add", "merged.go")
	wt.git("commit", "-qm", "merge side")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
}

// rebaseDue is the rebase the task's branch needs now that its parent has moved, the
// worktree to make it in and the commit the branch is at.
func (f testCrew) rebaseDue(t *testing.T, task Task) (r rebase, wt gitRepo, tip string) {
	t.Helper()
	wt = gitRepo{t, f.worktree()}
	wt.git("fetch", "-q", "origin")
	r, err := f.branches("p").rebaseFor(task, f.parent(), f.repo)
	if err != nil {
		t.Fatal(err)
	}
	return r, wt, wt.git("rev-parse", "HEAD")
}

// A rebase that git can't make on its own, or that would change the branch's work, says
// what stopped it before onRebased is called. The branch is where it was, and checked out
// again, or the error is a leftOffBranch.
func TestWhatStopsARebase(t *testing.T) {
	const (
		onNoBranch  = "git symbolic-ref HEAD refs/heads/none"          // HEAD has no commit for crew to read
		onItsBranch = "git symbolic-ref HEAD refs/heads/" + testBranch // git switch --detach fails, HEAD being on a branch after it
	)
	mergesChange := func(t *testing.T, f testCrew) { f.changeInAMerge(t) }
	for _, c := range []struct {
		name          string
		setUp         func(t *testing.T, f testCrew)
		hook, script  string
		stop          rebaseStop
		err           string // <worktree>, <tip> and <onto> are the rebase's own
		leftOffBranch bool
	}{
		{name: "a conflict", setUp: conflictingParent, stop: rebaseStop{inConflict, "page.go"}},
		{name: "a conflict in two files", setUp: func(t *testing.T, f testCrew) {
			wt := gitRepo{t, f.worktree()}
			wt.write("also.go", "package a // the task's\n")
			wt.git("add", "also.go")
			wt.git("commit", "-q", "--amend", "--no-edit")
			f.pushFromElsewhere(t, parentBranch, "also.go", "package a // the parent's\n")
			f.pushFromElsewhere(t, parentBranch, "sort.go", "package a // the parent's\n")
		}, stop: rebaseStop{inConflict, "also.go, sort.go"}},
		{name: "git won't rebase", hook: "pre-rebase", script: "echo 'not on a Friday' >&2; exit 1",
			stop: rebaseStop{stoppedByGit, "error: The pre-rebase hook refused to rebase"}},
		{name: "git won't rebase, or check the branch out again", hook: "pre-rebase", script: lockIndexHook + "; exit 1",
			err: "crew's rebase of " + testBranch + " stopped, and crew couldn't check the branch out again: read git status in <worktree>", leftOffBranch: true},
		{name: "git won't leave the branch", hook: "post-checkout", script: "git symbolic-ref -q HEAD || " + onItsBranch,
			err: "can't restack " + testTask + ": git switch --detach failed in <worktree>"},
		{name: "git leaves the branch for another", hook: "post-checkout", script: onNoBranch,
			err: "can't restack " + testTask + ": git switch --detach failed in <worktree>, and crew couldn't check the branch out again: read git status there", leftOffBranch: true},
		{name: "the rebase can't be read", hook: "post-rewrite", script: onNoBranch,
			err: "can't restack " + testTask + ": git rev-parse HEAD failed in <worktree> after the rebase"},
		{name: "the rebase can't be read, or the branch checked out again", hook: "post-rewrite", script: onNoBranch + "; " + lockIndexHook,
			err: "can't restack " + testTask + ": git rev-parse HEAD failed in <worktree> after the rebase, and crew couldn't check the branch out again: read git status there", leftOffBranch: true},
		{name: "a merge's change dropped", setUp: mergesChange, stop: rebaseStop{why: workChanged}},
		{name: "a merge's change dropped, and the branch can't be checked out again", setUp: mergesChange, hook: "post-rewrite", script: lockIndexHook,
			err: "crew's rebase of " + testBranch + " changed its work, and crew couldn't check the branch out again: read git status in <worktree>", leftOffBranch: true},
		{name: "its work can't be compared", hook: "post-rewrite", script: "git config merge.renameLimit none", // git merge-tree won't take it
			err: "can't restack " + testTask + ": git merge-tree couldn't replay <tip> onto <onto> in <worktree> (crew needs git 2.40 or later)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			if c.setUp != nil {
				c.setUp(t, f)
			}
			parentGetsCommits(t, f)
			r, wt, tip := f.rebaseDue(t, task)
			its := strings.NewReplacer("<worktree>", wt.repo, "<tip>", tip, "<onto>", r.onto)
			if c.hook != "" {
				gitHook(t, f.repo, c.hook, c.script)
			}

			_, stop, err := r.run(task, wt.repo, tip, func(string) error {
				t.Error("run called onRebased")
				return nil
			})
			if stop != c.stop {
				t.Errorf("run stopped for %+v, want %+v", stop, c.stop)
			}
			if want := cmp.Or(its.Replace(c.err), "<nil>"); fmt.Sprint(err) != want {
				t.Errorf("run = %v, want %s", err, want)
			}
			if _, left := errors.AsType[leftOffBranch](err); left != c.leftOffBranch {
				t.Errorf("run's error is a leftOffBranch: %v, want %v", left, c.leftOffBranch)
			}
			if at := wt.git("rev-parse", testBranch); at != tip {
				t.Errorf("the branch is at %s, want it left at %s", at, tip)
			}
			if on := onBranch(wt.repo, testBranch) == nil; on == c.leftOffBranch {
				t.Errorf("the worktree is on its branch: %v, want %v", on, !c.leftOffBranch)
			}
		})
	}
}

// A rebase never moves the branch, whatever onRebased says. Once that goes through,
// HEAD stays on the rebase for the caller. When it fails, the worktree is on its branch
// again, or the error says crew couldn't check it out.
func TestWhereARebaseLeavesTheWorktree(t *testing.T) {
	for _, c := range []struct {
		name          string
		fails         error
		lockIndex     bool // git's lock on the index stops the switch back
		onItsBranch   bool
		leftOffBranch bool
	}{
		{name: "onRebased goes through"},
		{name: "onRebased fails", fails: errors.New("can't record it"), onItsBranch: true},
		{name: "onRebased fails, and the branch can't be checked out", fails: errors.New("can't record it"), lockIndex: true, leftOffBranch: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			onto, _ := parentMoves[0].move(t, f)
			r, wt, tip := f.rebaseDue(t, task)

			var made string
			_, stop, err := r.run(task, wt.repo, tip, func(rebased string) error {
				made = rebased
				if c.lockIndex {
					lockIndex(t, wt)
				}
				return c.fails
			})
			if stop != (rebaseStop{}) || fmt.Sprint(err) != fmt.Sprint(c.fails) {
				t.Fatalf("run = %v, %v; want onRebased's own error, %v", stop, err, c.fails)
			}
			if _, left := errors.AsType[leftOffBranch](err); left != c.leftOffBranch {
				t.Errorf("run's error is a leftOffBranch: %v, want %v", left, c.leftOffBranch)
			}
			if !gitOK(wt.repo, "merge-base", "--is-ancestor", onto, made) {
				t.Errorf("run made %q, which isn't on the parent's new tip, %s", made, onto)
			}
			if at := wt.git("rev-parse", testBranch); at != tip {
				t.Errorf("the branch is at %s, want it left at %s", at, tip)
			}
			wantHead := made
			if c.onItsBranch {
				wantHead = tip
			}
			on, head := onBranch(wt.repo, testBranch) == nil, wt.git("rev-parse", "HEAD")
			if on != c.onItsBranch || head != wantHead {
				t.Errorf("the worktree is on its branch: %v, at %s; want %v, at %s", on, head, c.onItsBranch, wantHead)
			}
		})
	}
}

// A crew restack whose push git refuses, and that can't check the branch out again,
// says so and leaves the restack open, for the next to finish
// (TestCrewRestackFinishesARestackItWasStoppedIn).
func TestACrewRestackThatCantCheckItsBranchOutAfterItsPushLeavesItOpen(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentGetsCommits(t, f)
	gitHook(t, f.repo, "pre-push", lockIndexHook+"; exit 1")

	err := f.restack()
	want := "couldn't push " + testTask + "'s restack (git push refused to move origin's " + testBranch + "; see above for why), nor check " + testBranch + " out again: run git switch " + testBranch + " in " + f.worktree()
	if err == nil || err.Error() != want {
		t.Fatalf("restack = %v, want %q", err, want)
	}
	if !task.restacking() {
		t.Error("the restack isn't open, so no crew restack would put the worktree back")
	}
}

// A rebase moves no branch, whatever the user's git config says: rebase.updateRefs
// would move another that points into the task's commits.
func TestARebaseMovesNoOtherBranch(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentGetsCommits(t, f)
	r, wt, tip := f.rebaseDue(t, task)
	wt.git("config", "rebase.updateRefs", "true")
	wt.git("branch", "experiment", testBranch)
	if _, stop, err := r.run(task, wt.repo, tip, func(string) error { return nil }); stop != (rebaseStop{}) || err != nil {
		t.Fatalf("run = %v, %v; want the rebase made", stop, err)
	}
	if now := wt.git("rev-parse", "experiment"); now != tip {
		t.Errorf("the rebase moved the branch experiment to %s from %s", now, tip)
	}
}

// A rebase starts only from the task's branch, checked out in a worktree git can read
// with nothing uncommitted there.
func TestWhatIsInTheWayOfARebase(t *testing.T) {
	for name, c := range map[string]struct {
		ready func(t *testing.T, wt gitRepo)
		why   stopReason
		err   string // <worktree> is the task's
	}{
		"nothing":         {ready: func(*testing.T, gitRepo) {}},
		"a detached HEAD": {ready: func(_ *testing.T, wt gitRepo) { wt.git("switch", "-q", "--detach") }, why: offItsBranch},
		"a new file":      {ready: func(_ *testing.T, wt gitRepo) { wt.write("half.go", "package a // half done\n") }, why: uncommittedWork},
		"an index git can't read": {ready: func(t *testing.T, wt gitRepo) {
			index := wt.git("rev-parse", "--path-format=absolute", "--git-path", "index")
			if err := os.WriteFile(index, []byte("not an index"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, err: "can't restack " + testTask + ": git status failed in <worktree>"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			parentGetsCommits(t, f)
			r, wt, _ := f.rebaseDue(t, task)
			c.ready(t, wt)
			stop, err := r.inTheWay(task, wt.repo)
			want := cmp.Or(strings.ReplaceAll(c.err, "<worktree>", wt.repo), "<nil>")
			if stop != (rebaseStop{why: c.why}) || fmt.Sprint(err) != want {
				t.Errorf("inTheWay = %+v, %v; want %q, %s", stop, err, c.why, want)
			}
		})
	}
}

// A branch that holds a commit origin's doesn't, or the other way round, is a
// session's to settle: crew publishes nothing, loses no commit, and tells the
// session the two disagree, and whether origin's holds changes the branch here
// doesn't.
func TestRestackOfABranchThatDisagreesWithOriginsStartsASession(t *testing.T) {
	f, task, body := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	f.pushFromElsewhere(t, testBranch, "suggested.go", "package a // a suggestion applied on GitHub\n")
	before := f.branchState(t)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	want := disagreement(task, f.repo)
	if want == "" {
		t.Fatal("the branch here and origin's don't disagree")
	}
	f.wantASessionTold(t, want, before)
	if pr := f.fakes.gh.PRs[0]; pr.Base != parentBranch || pr.Body != body {
		t.Errorf("the PR targets %s with the body\n%s\nwant %s and the body the hand-over wrote", pr.Base, pr.Body, parentBranch)
	}
}

// switchTo says whether HEAD ended where it was asked to be, whatever git's
// exit status: a post-checkout hook that fails makes git fail once the switch
// is made.
func TestSwitchTo(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	start := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "-b", "agent/t")
	tip := g.commit("own work", "own", "own\n")
	g.git("checkout", "-q", "main")
	for _, c := range []struct {
		name, head, commit string
		args               []string
		want               bool
	}{
		{"onto a branch at its commit", "refs/heads/agent/t", tip, []string{"agent/t"}, true},
		{"onto a detached HEAD", "", tip, []string{"--detach", "agent/t"}, true},
		{"onto a branch that isn't there", "refs/heads/agent/gone", start, []string{"agent/gone"}, false},
		{"onto a branch at another commit than asked", "refs/heads/agent/t", start, []string{"agent/t"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			for _, hook := range []string{"", "exit 1"} {
				g.git("checkout", "-q", "main")
				gitHook(t, g.repo, "post-checkout", hook)
				if got := switchTo(g.repo, c.head, c.commit, c.args...); got != c.want {
					t.Errorf("with the post-checkout hook %q, switchTo = %v, want %v", hook, got, c.want)
				}
			}
		})
	}
}

// gitHook gives repo the hook name (pre-push, say) running script, as a
// project's own hook would.
func gitHook(t *testing.T, repo, name, script string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "2") // drops TestMain's core.hooksPath, so hooks run
	writeScript(t, filepath.Join(repo, ".git", "hooks", name), script)
}

// wantASessionTold checks that the restack session's prompt says want, and
// that the restack left the branch and the worktree as they were before.
func (f testCrew) wantASessionTold(t *testing.T, want, before string) {
	t.Helper()
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
		t.Errorf("the restack session's prompt is\n%s\nwant it to say\n%s", prompt, want)
	}
	if after := f.branchState(t); after != before {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
	}
}

// originMovesOnPush has someone else move origin's branch to a commit of
// theirs while crew pushes, after crew read where origin had it, once. It
// gives back that commit.
func originMovesOnPush(t *testing.T, f testCrew) string {
	t.Helper()
	gitRepo{t, f.origin}.git("branch", "theirs", testBranch)
	f.pushFromElsewhere(t, "theirs", "theirs.go", "package a // someone else's\n")
	theirs := gitRepo{t, f.origin}.git("rev-parse", "theirs")
	gitHook(t, f.repo, "pre-push", `rm -- "$0"; exec git --git-dir="`+f.origin+`" update-ref refs/heads/`+testBranch+" "+theirs)
	return theirs
}

// A push refused because origin moved since crew read it leaves origin's
// branch as the other side moved it, and the branch here where it was. The
// restack is still due, and the next try starts a session to settle the two.
func TestRestackWhenOriginMovesWhileCrewPushes(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	theirs := originMovesOnPush(t, f)
	ours := gitRepo{t, f.repo}.git("rev-parse", testBranch)
	before := contents(t, task.Doc)

	if err := f.restack(); err == nil {
		t.Fatal("restack pushed over a branch origin moved")
	}
	if there := (gitRepo{t, f.origin}).git("rev-parse", testBranch); there != theirs {
		t.Errorf("origin has the branch at %s, want their commit %s", there, theirs)
	}
	if here := (gitRepo{t, f.repo}).git("rev-parse", testBranch); here != ours {
		t.Errorf("the branch here is at %s, want it where it was, %s", here, ours)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the cut-short restack changed the task file to\n%s\nfrom\n%s", after, before)
	}
	if why := f.branches("p").restackReason(task, f.repo); why != parentTask+" moved" {
		t.Errorf("after the cut-short restack crew says %q, want the restack still due", why)
	}

	if err := f.restack(); err != nil {
		t.Fatalf("the next restack: %v", err)
	}
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, "Your branch "+testBranch+" and origin's disagree") {
		t.Errorf("the next restack's session prompt is\n%s\nwant it to say the branches disagree", prompt)
	}
}

// A push that fails for any reason (here a pre-push hook) records nothing and
// leaves the branch where it was, so the restack is still due, and the next
// try makes it.
func TestARestackWhosePushFailsIsStillDue(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	gitHook(t, f.repo, "pre-push", "echo 'pre-push: the build is broken' >&2; exit 1")
	before, state := contents(t, task.Doc), f.branchState(t)

	err := f.restack()
	want := "couldn't push 001-task's restack: git push refused to move origin's " + testBranch + "; see above for why. The branch is where it was, so the restack is still due"
	if err == nil || err.Error() != want {
		t.Errorf("restack whose push fails = %v, want %q", err, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the cut-short restack changed the task file to\n%s\nfrom\n%s", after, before)
	}
	if after := f.branchState(t); after != state {
		t.Errorf("the cut-short restack changed the branch or worktree to\n%s\nfrom\n%s", after, state)
	}
	if why := f.branches("p").restackReason(task, f.repo); why != parentTask+" moved" {
		t.Errorf("after the cut-short restack crew says %q, want the restack still due", why)
	}

	gitHook(t, f.repo, "pre-push", "exit 0")
	if err := f.restack(); err != nil {
		t.Fatalf("the next restack: %v", err)
	}
	if why := f.branches("p").restackReason(task, f.repo); why != "" || len(f.fakes.claude.Launches) != 0 {
		t.Errorf("after the next restack crew says %q, and started %d session(s); want it restacked, with none", why, len(f.fakes.claude.Launches))
	}
}

// A restack whose push fails follows the parent when it moves again before a
// push goes through: once git takes the push, crew makes the restack onto where
// the parent is then, with only the task's own commits on it, and no session.
func TestARestackWhosePushFailsFollowsAParentThatMovesAgain(t *testing.T) {
	for _, m := range []int{0, 2} { // new commits, a rebase
		t.Run(parentMoves[m].name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[0].move(t, f)
			gitHook(t, f.repo, "pre-push", "exit 1")
			f.tickAndRestack(t)
			onto, _ := parentMoves[m].move(t, f)
			f.tickAndRestack(t)
			gitHook(t, f.repo, "pre-push", "exit 0")
			f.tickAndRestack(t)
			if why := f.branches("p").restackReason(task, f.repo); why != "" || task.Get("base_sha") != onto {
				t.Errorf("after the tick crew says %q, with base_sha %s; want it restacked onto %s", why, task.Get("base_sha"), onto)
			}
			if own := (gitRepo{t, f.origin}).git("log", "--format=%s", onto+".."+testBranch); own != "sort\npage" {
				t.Errorf("origin's branch has\n%s\nover %s; want the task's own commits, sort and page", own, onto)
			}
			if n := len(f.fakes.claude.Launches); n != 0 {
				t.Errorf("crew started %d session(s), want none", n)
			}
		})
	}
}

// A clean restack that pushed, and moved the branch here, but can't write the
// task file says so, and leaves the restack open for crew tick to finish
// (TestCrewRestackFinishesARestackItWasStoppedIn).
func TestACrewRestackThatCantRecordItsBaseLeavesItOpen(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads and writes wherever it likes")
	}
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	oldBaseSHA := task.Get("base_sha")
	onto, _ := parentMoves[1].move(t, f) // squash-merged into main
	tasks := filepath.Dir(task.Path)
	t.Cleanup(func() { os.Chmod(tasks, 0o755) })
	gitHook(t, f.repo, "pre-push", "/bin/chmod a-w "+tasks)

	err := f.restack()
	want := "pushed " + testTask + "'s restack onto " + cut(onto, 12) + ", but couldn't record its base ("
	later := "). Once the task file can be written, 'crew restack 001-task --finish' records it"
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), later) {
		t.Fatalf("restack that can't write the task file = %v, want it to say %q and end %q", err, want, later)
	}
	pushed := (gitRepo{t, f.origin}).git("rev-parse", testBranch)
	if here := (gitRepo{t, f.repo}).git("rev-parse", testBranch); here != pushed || !gitOK(f.origin, "merge-base", "--is-ancestor", onto, pushed) {
		t.Errorf("the branch is at %s here and %s on origin, want both at the rebase onto %s", here, pushed, cut(onto, 12))
	}

	os.Chmod(tasks, 0o755)
	if b, sha := task.Base(), task.Get("base_sha"); b != parentBranch || sha != oldBaseSHA {
		t.Errorf("the task's base is %s at %s, want both as they were", b, sha)
	}
	if !task.restacking() {
		t.Error("the restack isn't open, so no tick would finish it")
	}
}

// The branch here moves only once origin has the rebase: a restack stopped
// while it pushes (crew killed, say) leaves the branch where it was, so the
// restack is still due. The pre-push hook sees where the branch is mid-push.
func TestACleanRestackMovesTheBranchOnlyOnceOriginHasIt(t *testing.T) {
	f, _, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	old := gitRepo{t, f.repo}.git("rev-parse", testBranch)
	seen := filepath.Join(t.TempDir(), "seen")
	gitHook(t, f.repo, "pre-push", "git rev-parse refs/heads/"+testBranch+" >"+seen)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	during, _ := os.ReadFile(seen)
	if during := strings.TrimSpace(string(during)); during != old {
		t.Errorf("while crew pushed, the branch here was at %s, want it still at %s", during, old)
	}
	if here, there := (gitRepo{t, f.repo}).git("rev-parse", testBranch), (gitRepo{t, f.origin}).git("rev-parse", testBranch); here != there || here == old {
		t.Errorf("after the restack the branch is at %s here and %s on origin, want both at the rebase", here, there)
	}
	if head := (gitRepo{t, f.worktree()}).git("symbolic-ref", "--short", "HEAD"); head != testBranch {
		t.Errorf("after the restack the worktree is on %s, want %s", head, testBranch)
	}
}

// A crew restack whose retarget GitHub refuses still ends restacked, and the next makes
// the retarget with no session.
func TestACrewRestackMakesARetargetGitHubRefusedOnItsNextRun(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentSquashMerged(t, f)
	f.fakes.gh.NoEdits = true
	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if why := f.branches("p").retargetReason(task, f.repo); task.Base() != "main" || why != "PR targets "+parentBranch+", not main" {
		t.Errorf("the task's base is %s, and crew says %q; want main, with the retarget due", task.Base(), why)
	}

	f.fakes.gh.NoEdits = false
	if err := f.restack(); err != nil {
		t.Fatalf("restack once GitHub takes it: %v", err)
	}
	if pr, n := f.fakes.gh.PRs[0], len(f.fakes.claude.Launches); pr.Base != "main" || n != 0 {
		t.Errorf("the PR targets %s, and %d session(s) started; want main, and none", pr.Base, n)
	}
}

// The base a restack records comes with a clean slate for its retarget: a retarget_sent
// that names it was an earlier session's, which never made it. Any other stays.
func TestARestacksBaseClearsARetargetSentButNeverMade(t *testing.T) {
	for name, c := range map[string]struct{ retarget, sent, want string }{
		"the retarget it makes is cleared": {"main", "main", ""},
		"another retarget stays":           {"main", "agent/old", "agent/old"},
		"any stays when it makes none":     {"", "main", "main"},
	} {
		t.Run(name, func(t *testing.T) {
			task := stackTask(t, t.TempDir(), testTask, "base: "+parentBranch, "base_sha: aaa", "retarget_sent: "+c.sent)
			ls, err := task.read()
			if err != nil {
				t.Fatal(err)
			}
			rs := &Restack{NewBase: "main", Onto: "bbb", Retarget: c.retarget}
			if err := rs.recordBase(task, ls, "restacked"); err != nil {
				t.Fatal(err)
			}
			if sent := task.Get("retarget_sent"); sent != c.want {
				t.Errorf("retarget_sent is %q, want %q", sent, c.want)
			}
		})
	}
}

// A base the task was given since crew was stopped stays, and so does a retarget_sent the
// restack would have cleared for its own base: only base_sha moves, to where the
// task's commits start now.
func TestAStoppedRestackKeepsABaseSetSince(t *testing.T) {
	task := stackTask(t, t.TempDir(), testTask, "branch: "+testBranch, "base: release", "base_sha: aaa", "retarget_sent: main")
	rs := &Restack{Reason: "it merged", Branch: testBranch, Base: parentBranch, Onto: "bbb", NewBase: "main", Retarget: "main"}
	if err := rs.recordSettled(task); err != nil {
		t.Fatal(err)
	}
	if base, sha, sent := task.Base(), task.Get("base_sha"), task.Get("retarget_sent"); base != "release" || sha != "bbb" || sent != "main" {
		t.Errorf("base %s, base_sha %s, retarget_sent %q; want release, bbb and main", base, sha, sent)
	}
	if says := "restack (it merged): crew was stopped once it had rebased the branch onto main at bbb"; !strings.Contains(contents(t, task.Doc), says) {
		t.Errorf("the Log doesn't say %q", says)
	}
}

// A round that reaches the worker while a restack is cut short tells the
// worker how its branch and origin's stand: that they disagree when origin's
// moved, and nothing of them when the push was refused with both as they were.
func TestARoundWhileARestackIsCutShortDescribesTheBranches(t *testing.T) {
	for _, c := range []struct {
		name string
		// cutShort makes crew's push fail, and gives back the commit origin
		// has the branch at then, or "" when origin keeps it where it was.
		cutShort func(t *testing.T, f testCrew) string
	}{
		{"origin moved while crew pushed", originMovesOnPush},
		{"a pre-push hook refused the push", func(t *testing.T, f testCrew) string {
			gitHook(t, f.repo, "pre-push", "exit 1")
			return ""
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[0].move(t, f)
			ours := gitRepo{t, f.repo}.git("rev-parse", testBranch)
			theirs := c.cutShort(t, f)
			if err := f.restack(); err == nil {
				t.Fatal("the restack's push went through")
			}

			f.sendARound(t, task)
			prompt := f.lastPrompt(t)
			if theirs == "" {
				if strings.Contains(prompt, "disagree") {
					t.Errorf("the round's prompt is\n%s\nwant nothing of the branches disagreeing", prompt)
				}
				theirs = ours
			} else if want := "Your branch " + testBranch + " and origin's disagree: it's at " + cut(ours, 12) + " here and at " + cut(theirs, 12) + " on origin"; !strings.Contains(prompt, want) {
				t.Errorf("the round's prompt is\n%s\nwant it to say\n%s", prompt, want)
			}
			if here, there := (gitRepo{t, f.repo}).git("rev-parse", testBranch), (gitRepo{t, f.origin}).git("rev-parse", testBranch); here != ours || there != theirs {
				t.Errorf("the branch is at %s here and %s on origin, want %s and %s", here, there, ours, theirs)
			}
		})
	}
}

// holdPush holds crew's pushes, in a pre-push hook, until the test lets them
// go, as a slow network or a slow hook would. It gives back a func that
// waits until a push has started, and one that lets it go.
func holdPush(t *testing.T, f testCrew) (started, release func()) {
	t.Helper()
	hold, started, release := shellHold(t, "crew never pushed")
	gitHook(t, f.repo, "pre-push", hold)
	return started, release
}

// holdFetch holds crew's fetches from origin, in f's repo, until the test
// lets them go, as a slow network would. It gives back a func that waits
// until a fetch has started, and one that lets it go.
func holdFetch(t *testing.T, f testCrew) (started, release func()) {
	t.Helper()
	hold, started, release := shellHold(t, "crew never fetched")
	// git runs the upload-pack it's given on origin's side of a fetch.
	uploadPack := filepath.Join(t.TempDir(), "upload-pack")
	if err := os.WriteFile(uploadPack, []byte("#!/bin/sh\n"+hold+"\nexec git upload-pack \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	gitRepo{t, f.repo}.git("config", "remote.origin.uploadpack", uploadPack)
	return started, release
}

// shellHold is a line of shell that waits until the test lets it go, and the
// funcs that wait until it has started, failing with never if it doesn't
// start, and let it go.
func shellHold(t *testing.T, never string) (hold string, started, release func()) {
	t.Helper()
	dir := t.TempDir()
	hold = `: >"` + dir + `/started"; while [ ! -e "` + dir + `/release" ]; do /bin/sleep 0.02; done`
	release = func() { os.WriteFile(filepath.Join(dir, "release"), nil, 0o644) }
	t.Cleanup(release)
	return hold, func() {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !isFile(filepath.Join(dir, "started")); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal(never)
			}
		}
	}, release
}

// holdRetarget holds crew's gh pr edit until the test lets it go, as a slow
// GitHub would. It gives back a func that waits until the call has started,
// and one that lets it go.
func holdRetarget(t *testing.T, f testCrew) (started, release func()) {
	return holdRun(t, f, "crew never retargeted the PR", "gh", "pr", "edit")
}

// holdRun holds the first command crew runs that begins with args until the
// test lets it go. It gives back a func that waits until the command has
// started, failing with never if it doesn't, and one that lets it go.
func holdRun(t *testing.T, f testCrew, never string, args ...string) (started, release func()) {
	t.Helper()
	called, let := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release = func() { once.Do(func() { close(let) }) }
	t.Cleanup(release)
	f.whileRuns(args, func() {
		close(called)
		<-let
	})
	return func() {
		t.Helper()
		select {
		case <-called:
		case <-time.After(10 * time.Second):
			t.Fatal(never)
		}
	}, release
}

// The network calls a clean restack makes without the ledger lock: its push,
// and its PR's retarget once the parent merged. hold holds the call until
// the test lets it go.
var heldCalls = []struct {
	name string
	move int // which of parentMoves makes the restack that calls it
	hold func(t *testing.T, f testCrew) (started, release func())
}{
	{"while crew pushes", 0, holdPush},
	{"while GitHub retargets the PR", 1, holdRetarget},
}

// another is a second crew command's Crew, on the same home and fakes.
func (f testCrew) another() *Crew {
	return &Crew{Home: f.Home, Settings: f.Settings, Host: f.Host, tools: f.tools}
}

// restackInBackground starts crew restack on the task, and gives back a func
// that waits for it to end, with what it returned.
func (f testCrew) restackInBackground() func() error {
	done := make(chan error, 1)
	go func() { done <- f.restack() }()
	return func() error { return <-done }
}

// While a clean restack waits on the network, no crew command waits on it:
// another takes the ledger lock at once. But no session starts in the
// worktree, which the restack is still using. Once the call ends, the restack
// finishes as it would have.
func TestNoCrewCommandWaitsOnACleanRestacksNetworkCalls(t *testing.T) {
	for _, h := range heldCalls {
		t.Run(h.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			if err := task.Set("review_rounds", "1"); err != nil {
				t.Fatal(err)
			}
			_, base := parentMoves[h.move].move(t, f)
			started, release := h.hold(t, f)
			restacked := f.restackInBackground()
			started()

			lock, err := flock(f.path(".crew.lock"), 0, time.Sleep)
			if err != nil {
				t.Fatalf("another crew command couldn't take the ledger lock at once: %v", err)
			}
			lock.Close()
			other := f.another()
			_, err = other.followup(task, "crew followup", followupWith{})
			other.unlock()
			want := "another crew command is working in " + testTask + "'s worktree; this one can run once it's done"
			if err == nil || err.Error() != want {
				t.Errorf("a round sent while crew restacks = %v, want it to say %q", err, want)
			}

			release()
			if err := restacked(); err != nil {
				t.Fatalf("restack: %v", err)
			}
			idx := f.branches("p")
			if why := idx.restackReason(task, f.repo) + idx.retargetReason(task, f.repo); why != "" || task.Base() != base {
				t.Errorf("after the restack crew says %q, with base %s; want it restacked onto %s", why, task.Base(), base)
			}
			if n := len(f.fakes.claude.Launches); n != 0 {
				t.Errorf("%d session(s) started, want none", n)
			}
		})
	}
}

// A task abandoned or set back while a clean restack pushes gets no new base
// recorded from what crew read of it before.
func TestACleanRestackRecordsNothingForATaskThatChangedMeanwhile(t *testing.T) {
	for _, st := range []Status{Abandoned, AddressingFeedback} {
		t.Run(string(st), func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[0].move(t, f)
			var before string
			done := f.changeWhile(t, holdPush, func() {
				if err := task.SetStatus(st, "test"); err != nil {
					t.Fatal(err)
				}
				before = task.Get("base_sha")
			})
			if err := f.restack(); err != nil {
				t.Fatalf("restack: %v", err)
			}
			done()
			if got := task.Status(); got != st {
				t.Errorf("the task is %s, want %s as the change left it", got, st)
			}
			if got := task.Get("base_sha"); got != before {
				t.Errorf("base_sha is %s, want it left at %s", got, before)
			}
		})
	}
}

// A task given another branch by the time origin has a clean restack's push has
// its worktree put on that one, and keeps its base.
func TestACleanRestackPutsATaskOnItsNewBranch(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	old := task.Get("base_sha")
	parentMoves[0].move(t, f)
	done := f.changeWhile(t, holdPush, func() {
		gitRepo{t, f.repo}.git("branch", "renamed", testBranch)
		f.set(t, task, "branch", "renamed")
	})
	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	done()
	if on := (gitRepo{t, f.worktree()}).git("symbolic-ref", "--short", "HEAD"); on != "renamed" {
		t.Errorf("the worktree is on %s, want renamed", on)
	}
	if at := task.Get("base_sha"); at != old {
		t.Errorf("base_sha is %s, want it left at %s", at, old)
	}
}

// A clean restack moves the branch in the worktree it rebased in, even when
// the task file names another by the time origin has the push.
func TestACleanRestackMovesTheBranchInTheWorktreeItRebasedIn(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	gitRepo{t, f.repo}.git("worktree", "add", "-q", "-b", "elsewhere", elsewhere)
	started, release := holdPush(t, f)
	restacked := f.restackInBackground()
	started()
	other := f.another()
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	if err := task.Set("worktree", elsewhere); err != nil {
		t.Fatal(err)
	}
	other.unlock()

	release()
	if err := restacked(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	pushed := (gitRepo{t, f.origin}).git("rev-parse", testBranch)
	if head, _ := git(f.worktree(), "symbolic-ref", "--quiet", "--short", "HEAD"); head != testBranch || (gitRepo{t, f.worktree()}).git("rev-parse", "HEAD") != pushed {
		t.Errorf("the task's worktree is on %q, want %s at the commit crew pushed", head, testBranch)
	}
	if head := (gitRepo{t, elsewhere}).git("symbolic-ref", "--short", "HEAD"); head != "elsewhere" {
		t.Errorf("the other worktree is on %s, want elsewhere", head)
	}
}

// A clean restack that can't take the ledger lock back after its push stops
// there, leaving the worktree detached on the commit it pushed and the
// restack open, for the next to finish (TestCrewRestackFinishesARestackItWasStoppedIn).
func TestACleanRestackThatCantTakeTheLockBackLeavesItOpen(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	started, release := holdPush(t, f)
	restacked := f.restackInBackground()
	started()
	lock, err := flock(f.path(".crew.lock"), 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	release()
	err = restacked()
	lock.Close()
	want := "pushed " + testTask + "'s restack, but couldn't record it: ledger is locked by another crew command. 'crew restack 001-task --finish' records it"
	if err == nil || err.Error() != want {
		t.Fatalf("restack that can't take the lock back = %v, want %q", err, want)
	}
	pushed := gitRepo{t, f.origin}.git("rev-parse", testBranch)
	wt := gitRepo{t, f.worktree()}
	if head, err := git(f.worktree(), "symbolic-ref", "--quiet", "HEAD"); err == nil || wt.git("rev-parse", "HEAD") != pushed {
		t.Fatalf("crew stopped with the worktree on %q at %s; want it detached at the commit it pushed, %s", head, wt.git("rev-parse", "HEAD"), pushed)
	}
	if !task.restacking() {
		t.Error("the restack isn't open, so no tick would finish it")
	}
}

// A crew restack that can't take the ledger lock back once GitHub has
// retargeted the PR says what it did and couldn't record.
func TestCrewRestackSaysWhatItDidWhenItCantTakeTheLockBackToRecordItsRetarget(t *testing.T) {
	const locked = "ledger is locked by another crew command"
	for _, c := range []struct {
		name  string
		setUp func(t *testing.T) testCrew
		want  string
	}{
		{"with nothing to rebase", func(t *testing.T) testCrew {
			f, _, _ := handedOverForRetarget(t, parentBranch)
			return f
		}, "retargeted " + testTask + "'s PR to main, but couldn't record it: " + locked},
		{"after a clean restack", func(t *testing.T) testCrew {
			f, _, _ := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[1].move(t, f) // squash-merged into main
			return f
		}, "restacked " + testTask + ", but couldn't record its PR's retarget: " + locked + ". 'crew restack 001-task' makes it again"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := c.setUp(t)
			started, release := holdRetarget(t, f)
			restacked := f.restackInBackground()
			started()
			lock, err := flock(f.path(".crew.lock"), 0, time.Sleep)
			if err != nil {
				t.Fatal(err)
			}
			release()
			err = restacked()
			lock.Close()
			if err == nil || err.Error() != c.want {
				t.Errorf("restack that can't take the lock back = %v, want %q", err, c.want)
			}
		})
	}
}

// tick runs crew tick as it runs, but with each step's command run in this
// process (runStep), on a Crew of its own, so a step takes the ledger lock as
// a crew process would. It gives back what the steps said when they failed.
func (f testCrew) tick(t *testing.T) string {
	t.Helper()
	failed, err := f.tickEnded(t)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	return failed
}

// tickAndRestack runs crew tick, whose sync reads origin and GitHub, and then crew
// restack for the test's task, whose worker is a background session: with --tick, which
// finishes a restack crew was stopped in, and then the restack itself, if it's due. The
// tick itself restacks only a driven task, through its driver.
func (f testCrew) tickAndRestack(t *testing.T) {
	t.Helper()
	if failed := f.tick(t); failed != "" {
		t.Logf("the tick's steps said:\n%s", failed)
	}
	for _, err := range []error{f.restackTick(), f.restack()} {
		if err != nil {
			t.Logf("crew restack: %v", err)
		}
	}
}

// tickEnded is tick for a tick that may fail: it gives back what the steps
// said when they failed, and the tick's own error. A step's error reaches the
// tick as the last line of its stderr, as a crew process prints it.
func (f testCrew) tickEnded(t *testing.T) (string, error) {
	t.Helper()
	f.fakes.gh.Login = "me"
	var failed strings.Builder
	was := runStep
	t.Cleanup(func() { runStep = was })
	runStep = func(errs io.Writer, args ...string) int {
		f.fakes.steps = append(f.fakes.steps, strings.Join(args, " "))
		step := f.another()
		err := commands[args[0]](step, args[1:])
		step.unlock()
		if err != nil && err.Error() != "" {
			fmt.Fprintf(&failed, "crew %s: %v\n", strings.Join(args, " "), err)
			if errs != nil {
				fmt.Fprintf(errs, "crew: %v\n", err)
			}
		}
		return exitCode(err)
	}
	err := cmdTick(f.Crew, []string{"--project", "p"})
	f.unlock()
	return failed.String(), err
}

// The points a restack can be stopped at, made by hand, for tests that
// start from a stopped restack and don't check how crew gets there: tests of the
// stops themselves use crewRestackStops and baseCheckStops, which stop crew's
// own. Each leaves the worktree as crew would have left it, with the restack
// recorded and not ended, and gives back the commit its rebase made, or "" when
// git was still making it.
//
// The old crew restack pushes before the branch here moves, so it can stop at each. A
// driver moves the branch first. So origin alone has its rebase only once someone has
// moved the branch here back, or on another machine that took the crew over.
var restackStops = []struct {
	name string
	stop func(t *testing.T, wt gitRepo, onto, cut string) (rebased string)
}{
	{"during the rebase", func(t *testing.T, wt gitRepo, onto, cut string) string {
		wt.git("switch", "-q", "--detach")
		if gitOK(wt.repo, "rebase", "-q", "--onto", onto, cut, "--exec", "false") {
			t.Fatal("the rebase didn't stop")
		}
		return ""
	}},
	{"during the push, before origin had it", func(t *testing.T, wt gitRepo, onto, cut string) string {
		wt.git("switch", "-q", "--detach")
		wt.git("rebase", "-q", "--onto", onto, cut)
		return wt.git("rev-parse", "HEAD")
	}},
	{"once origin had it, with the worktree detached", func(t *testing.T, wt gitRepo, onto, cut string) string {
		wt.git("switch", "-q", "--detach")
		wt.git("rebase", "-q", "--onto", onto, cut)
		wt.git("push", "-q", "--force", "origin", "HEAD:"+testBranch)
		return wt.git("rev-parse", "HEAD")
	}},
	{"once the branch moved, before its base was recorded", func(t *testing.T, wt gitRepo, onto, cut string) string {
		wt.git("switch", "-q", "--detach")
		wt.git("rebase", "-q", "--onto", onto, cut)
		wt.git("push", "-q", "--force", "origin", "HEAD:"+testBranch)
		wt.git("switch", "-q", "-C", testBranch)
		return wt.git("rev-parse", "HEAD")
	}},
}

// lockIndex leaves git's own lock on the worktree's index, which keeps git from
// checking anything out there.
func lockIndex(t *testing.T, wt gitRepo) {
	t.Helper()
	if err := os.WriteFile(indexLock(wt), nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// lockIndexHook does as lockIndex does, from a git hook.
const lockIndexHook = `: >"$(git rev-parse --git-dir)/index.lock"`

// indexLock is where git's own lock on the worktree's index goes.
func indexLock(wt gitRepo) string {
	return filepath.Join(wt.git("rev-parse", "--absolute-git-dir"), "index.lock")
}

// stoppedRestack records a driver's restack of task onto onto, for base, as it
// does before the rebase starts, stops it with stop, and records the commit the
// rebase made by then, if any. It gives back the reason for the restack.
func (f testCrew) stoppedRestack(t *testing.T, task Task, onto, base string, stop func(t *testing.T, wt gitRepo, onto, cut string) (rebased string)) (reason string) {
	t.Helper()
	return f.stoppedRestackBy(t, task, byCrewDrive, onto, base, stop)
}

// stoppedRestackBy is stoppedRestack for a restack that the crew command by made:
// "crew restack" is the old one, which only origin can say pushed its rebase or not.
func (f testCrew) stoppedRestackBy(t *testing.T, task Task, by, onto, base string, stop func(t *testing.T, wt gitRepo, onto, cut string) (rebased string)) (reason string) {
	t.Helper()
	gitRepo{t, f.repo}.git("fetch", "-q", "origin")
	reason = f.branches("p").restackReason(task, f.repo)
	retarget := ""
	if base != task.Get("pr_base") {
		retarget = base
	}
	wt := gitRepo{t, f.worktree()}
	cut := task.Get("base_sha")
	r := newRecord(by, recordsAfter(t, task, 0))
	r.Payload = &Restack{Reason: reason, Branch: testBranch, From: wt.git("rev-parse", "HEAD"), Base: task.Base(), Cut: cut, Onto: onto, NewBase: base, Retarget: retarget}
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
	if rebased := stop(t, wt, onto, cut); rebased != "" {
		made := newRecord(by, recordsAfter(t, task, 0))
		made.Payload = &Rebased{r.ID, rebased}
		if err := task.AddRecords(made); err != nil {
			t.Fatal(err)
		}
	}
	return reason
}

// countPushes counts the pushes from f's repo from here on, in a pre-push
// hook. It gives back a func that says how many there have been.
func countPushes(t *testing.T, f testCrew) func() int {
	pushes := filepath.Join(t.TempDir(), "pushes")
	gitHook(t, f.repo, "pre-push", "echo >>"+pushes)
	return func() int {
		b, _ := os.ReadFile(pushes)
		return len(b)
	}
}

// A restack crew was stopped in, at any point once it had begun, crew
// restack makes exactly once, with no session: the branch, the task's base and
// its PR's end up where they belong, and a session can start in the worktree
// afterwards. Ticks run sync meanwhile, which must not record a base_sha of its
// own: a parent squash-merged while origin keeps its branch is the
// case where it would, so every stop has that one.
func TestCrewRestackFinishesARestackItWasStoppedIn(t *testing.T) {
	for _, s := range crewRestackStops {
		moves := []parentMove{squashMergedBranchKept}
		if s.others != noOtherMoves {
			moves = allParentMoves
		}
		for _, m := range moves {
			t.Run(s.name+", "+m.name, func(t *testing.T) {
				f, task, _ := handedOverOnAParent(t)
				f.workers("done", false)
				oldBaseSHA := task.Get("base_sha")
				onto, base := m.move(t, f)
				wt := gitRepo{t, f.worktree()}
				wt.git("fetch", "-q", "origin")
				reason := f.branches("p").restackReason(task, f.repo)
				s.stop(t, f, onto)
				pushes := countPushes(t, f)

				for range 2 {
					f.tickAndRestack(t)
				}

				if n := pushes(); n != s.pushes {
					t.Errorf("crew pushed %d time(s), want %d", n, s.pushes)
				}
				if n := len(f.fakes.claude.Launches); n != 0 {
					t.Errorf("the ticks started %d session(s), want none", n)
				}
				here, there := gitRepo{t, f.repo}.git("rev-parse", "refs/heads/"+testBranch), gitRepo{t, f.origin}.git("rev-parse", testBranch)
				if head := wt.git("symbolic-ref", "--short", "HEAD"); head != testBranch || here != there || !gitOK(f.origin, "merge-base", "--is-ancestor", onto, there) {
					t.Errorf("the worktree is on %s, and the branch at %s here and %s on origin; want %s, the same, on %s", head, here, there, testBranch, cut(onto, 12))
				}
				if b, sha, earlier := task.Base(), task.Get("base_sha"), task.Get("earlier_base_shas"); b != base || sha != onto || earlier != oldBaseSHA {
					t.Errorf("the task's base is %s at %s, earlier_base_shas %q; want %s at %s, %q", b, sha, earlier, base, cut(onto, 12), oldBaseSHA)
				}
				if pr := f.fakes.gh.PRs[0].Base; pr != base {
					t.Errorf("the PR targets %s, want %s", pr, base)
				}
				gaveUp := "restack (" + reason + "): crew was stopped partway, and gave it up: it found no rebase of its own on origin's branch"
				if log, want := contents(t, task.Doc), s.pushes == 1; strings.Contains(log, gaveUp) != want {
					t.Errorf("the Log saying crew gave the restack up: %v, want %v:\n%s", !want, want, log)
				}
				if records, _ := task.Records(); len(items(records, kindRestack)) == 0 {
					t.Error("no restack is recorded")
				} else if _, open := openRestack(records); open {
					t.Error("a restack is still open")
				}
				f.sendARound(t, task)
				if n := len(f.fakes.claude.Launches); n != 1 {
					t.Errorf("a round afterwards started %d session(s), want 1", n)
				}
			})
		}
	}
}

// A base someone gave the task is followed once crew restack has put the branch there,
// or crew restack --finish has finished a driver's that was stopped. The driver has no
// move to it left to make.
func TestARestackOntoAGivenBaseFollowsIt(t *testing.T) {
	for name, restack := range map[string]func(t *testing.T, f testCrew, task Task) error{
		"crew restack's": func(t *testing.T, f testCrew, _ Task) error {
			f.workers("done", false)
			return f.restack()
		},
		"crew restack's, stopped": func(t *testing.T, f testCrew, task Task) error {
			f.workers("done", false)
			f.stoppedRestackBy(t, task, "crew restack", f.tipOf(t, otherBranch), otherBranch, restackStops[2].stop)
			return f.restackTick()
		},
		"a driver's, stopped": func(t *testing.T, f testCrew, task Task) error {
			f.stoppedRestack(t, task, f.tipOf(t, otherBranch), otherBranch, restackStops[3].stop)
			return f.restackFinish()
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			parentSquashMerged(t, f)
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
			if err := restack(t, f, task); err != nil {
				t.Fatalf("crew restack: %v", err)
			}
			if given := items(recordsAfter(t, task, 0), kindBaseGiven); len(given) != 1 || given[0].Open() {
				t.Errorf("the bases given are %+v, want one, followed", given)
			}
		})
	}
}

// A restack's end and the given base it settles go on record together, or not at all.
func TestARestackEndsInOneWrite(t *testing.T) {
	task := learnTask(t, "---\nbranch: agent/task\n---\n")
	given := Record{ID: "aaaaaaaa", By: "crew set", At: localTime(t, "2026-12-24 10:00"), Payload: &BaseGiven{From: "agent/a", To: "agent/b", Start: "s"}}
	restack := Record{ID: "bbbbbbbb", By: byCrewDrive, At: localTime(t, "2026-12-24 10:01"), Payload: &Restack{Reason: "r", Branch: "agent/task", From: "f", Base: "agent/a", Cut: "s", Onto: "o", NewBase: "agent/b"}}
	if err := task.AddRecords(given, restack); err != nil {
		t.Fatal(err)
	}
	failWrites(t, "restack_ended")
	if err := addRestackEnd(task, restack, RestackEnded{}, true); err == nil {
		t.Fatal("the restack's end was written, want its write to fail")
	}
	if left := recordsAfter(t, task, 2); len(left) != 0 {
		t.Errorf("the write that failed left %+v on record, want nothing", left)
	}
}

// A crew restack's rebase that only the branch here holds, put there by hand
// say, was never pushed. crew restack --tick records no push and no new base, so
// the restack stays due, and goes to a session that pushes it.
func TestACutShortCrewRestackThatOnlyTheBranchHereHoldsWasNotPushed(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	old := task.Get("base_sha")
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestackBy(t, task, "crew restack", onto, base, restackStops[1].stop)
	gitRepo{t, f.worktree()}.git("switch", "-q", "-C", testBranch)

	if err := f.restackTick(); err != nil {
		t.Fatalf("restack --tick: %v", err)
	}
	if task.Base() != parentBranch || task.Get("base_sha") != old || f.fakes.gh.PRs[0].Base != parentBranch {
		t.Errorf("the task's base is %s at %s, and its PR's %s; want them left on %s at %s", task.Base(), task.Get("base_sha"), f.fakes.gh.PRs[0].Base, parentBranch, old)
	}
	ended, _ := newest(recordsAfter(t, task, 0), func(r Record) bool { return r.RestackEnded() != nil })
	if e := ended.RestackEnded(); e == nil || e.Pushed {
		t.Errorf("the restack ended as %+v, want it ended with no push", e)
	}
	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if n := len(f.fakes.claude.Launches); n != 1 {
		t.Errorf("the next crew restack started %d session(s), want 1", n)
	}
}

// wantDue checks that crew says the task's restack is still due, for why, and
// that its base is recorded as it was, on the parent's branch at oldBaseSHA.
func (f testCrew) wantDue(t *testing.T, task Task, why, oldBaseSHA string) {
	t.Helper()
	if got := f.branches("p").restackReason(task, f.repo); got != why {
		t.Errorf("crew says a restack is due for %q, want %q", got, why)
	}
	if task.Base() != parentBranch || task.Get("base_sha") != oldBaseSHA {
		t.Errorf("the task's base is %s at %s, want it left on %s at %s", task.Base(), task.Get("base_sha"), parentBranch, oldBaseSHA)
	}
}

// mergeMainIn merges origin's main into the task's branch, here and on origin.
func (f testCrew) mergeMainIn(t *testing.T) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	wt.git("fetch", "-q", "origin")
	wt.git("merge", "-q", "--no-edit", "origin/main")
	wt.git("push", "-q", "origin", testBranch)
}

// restackTick runs crew restack --tick on the task, and gives back the ledger
// lock it may have kept.
func (f testCrew) restackTick() error {
	err := restackByWorker(f.Crew, []string{testTask, "--tick"})
	f.unlock()
	return err
}

// restackFinish runs crew restack --finish on the task, as a person does today.
func (f testCrew) restackFinish() error {
	return cmdRestack(f.Crew, []string{testTask, "--finish"})
}

// takeRebase keeps the rebase that a stopped restack made, here or on origin,
// and never takes a commit off the branch here. Each case is where the restack
// was stopped, and what happened to the branch here since.
func TestTakeRebase(t *testing.T) {
	const goneOn = "after its push, and " + testBranch + " here may hold changes that origin's doesn't"
	since := func(wt gitRepo, tip string) { // the branch here goes on from tip
		wt.git("switch", "-q", "-C", testBranch, tip)
		wt.commit("since", "since.go", "package a // since\n")
	}
	for name, c := range map[string]struct {
		stop     int                                     // of restackStops
		before   func(wt gitRepo)                        // what's done before the restack
		then     func(wt gitRepo, from, onOrigin string) // from: origin's tip before the restack
		away     bool                                    // origin can't be fetched
		from     string                                  // whose tip the branch is left at: "here" or "origin"
		rebased  bool
		pushed   bool
		refusing string // what takeRebase says when it can't settle it
	}{
		"stopped during the rebase":        {stop: 0, from: "here"},
		"stopped before the push":          {stop: 1, from: "here"},
		"stopped after the push":           {stop: 2, from: "origin", rebased: true, pushed: true},
		"stopped after the branch moved":   {stop: 3, from: "here", rebased: true, pushed: true},
		"origin away":                      {stop: 1, away: true, from: "here"},
		"origin away, with no rebase made": {stop: 0, away: true, from: "here"},
		"moved here by hand, never pushed": {stop: 1, from: "here", rebased: true, then: func(wt gitRepo, _, _ string) {
			wt.git("switch", "-q", "-C", testBranch)
		}},
		"the rebase went on here": {stop: 3, from: "here", rebased: true, pushed: true, then: func(wt gitRepo, _, onOrigin string) {
			since(wt, onOrigin)
		}},
		"the rebase went on, on origin": {stop: 3, from: "origin", rebased: true, pushed: true, then: func(wt gitRepo, _, onOrigin string) {
			since(wt, onOrigin)
			wt.git("push", "-q", "origin", testBranch)
			wt.git("reset", "-q", "--hard", onOrigin)
		}},
		"the old branch went on here": {stop: 2, refusing: goneOn, then: func(wt gitRepo, from, _ string) {
			since(wt, from)
		}},
		"the old branch here was renamed, and went on": {stop: 2, from: "origin", rebased: true, pushed: true, then: func(wt gitRepo, _, _ string) {
			wt.git("switch", "-q", testBranch)
			wt.git("branch", "-m", "renamed")
			wt.commit("since", "since.go", "package a // since\n")
		}},
		"the branch here was started over": {stop: 2, refusing: goneOn, then: func(wt gitRepo, _, _ string) {
			wt.git("switch", "-q", "--orphan", "over")
			wt.commit("over", "over.go", "package a // over\n")
			wt.git("branch", "-M", testBranch)
		}},
		"an older clone": {stop: 2, from: "origin", rebased: true, pushed: true, then: func(wt gitRepo, from, _ string) {
			wt.git("switch", "-q", "-C", testBranch, from+"~1")
			forget(wt, from)
		}},
		"an older clone, on an older copy of its base's work": {stop: 2, from: "origin", rebased: true, pushed: true, then: func(wt gitRepo, from, _ string) {
			wt.git("switch", "-q", "-C", testBranch, from+"~4")
			wt.commit("the first, earlier", "parent.go", "package a // the parent's first\n")
			wt.commit("the second, earlier", "parent2.go", "package a // the parent's second\n")
			wt.git("cherry-pick", from+"~1", from)
		}},
		"an older clone, on other work than its base's": {stop: 2, refusing: goneOn, then: func(wt gitRepo, from, _ string) {
			wt.git("switch", "-q", "-C", testBranch, from+"~4")
			wt.commit("the parent's work", "parent.go", "package a // the parent's draft\n")
			wt.git("cherry-pick", from+"~1", from)
		}},
		"of commits origin lacks": {stop: 2, refusing: goneOn, before: func(wt gitRepo) {
			wt.commit("unpushed", "unpushed.go", "package a // unpushed\n")
		}, then: func(wt gitRepo, from, onOrigin string) {
			wt.git("push", "-q", "--force", "origin", onOrigin+"~1:"+testBranch)
		}},
		"moved here, then origin lost its last commit": {stop: 3, from: "here", rebased: true, then: func(wt gitRepo, _, onOrigin string) {
			wt.git("push", "-q", "--force", "origin", onOrigin+"~1:"+testBranch)
		}},
		"origin lost the rebase's last commit": {stop: 2, refusing: goneOn, then: func(wt gitRepo, _, onOrigin string) {
			wt.git("push", "-q", "--force", "origin", onOrigin+"~1:"+testBranch)
		}},
		"origin lost the rebase's last commit, and here follows it": {stop: 2, from: "here", then: func(wt gitRepo, _, onOrigin string) {
			wt.git("push", "-q", "--force", "origin", onOrigin+"~1:"+testBranch)
			wt.git("switch", "-q", "-C", testBranch, onOrigin+"~1")
		}},
		"an older clone, whose old branch went on": {stop: 2, refusing: goneOn, then: func(wt gitRepo, from, _ string) {
			since(wt, from+"~1")
			forget(wt, from)
		}},
		"an older clone, where the rebase went on, with origin away": {stop: 3, away: true, from: "here", rebased: true, pushed: true, then: func(wt gitRepo, from, onOrigin string) {
			since(wt, onOrigin)
			forget(wt, from)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			from := f.originsBranch(t)
			wt := gitRepo{t, f.worktree()}
			if c.before != nil {
				c.before(wt)
			}
			onto, base := parentMoves[1].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[c.stop].stop)
			if c.then != nil {
				c.then(wt, from, f.originsBranch(t))
			}
			var unfetched error
			if c.away {
				unfetched = errors.New("away")
			}
			tipHere := func() string {
				tip, _ := git(wt.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+testBranch)
				return tip
			}
			want, head := tipHere(), wt.git("rev-parse", "HEAD")

			stopped, _ := openRestack(recordsAfter(t, task, 0))
			rebased, pushed, err := takeRebase(task, wt.repo, stopped, unfetched)
			if c.refusing != "" {
				if err == nil || !strings.Contains(err.Error(), c.refusing) {
					t.Errorf("takeRebase says %v, want %q in it", err, c.refusing)
				}
				if tip, at := tipHere(), wt.git("rev-parse", "HEAD"); tip != want || at != head {
					t.Errorf("takeRebase moved the branch to %s and HEAD to %s, from %s and %s", tip, at, want, head)
				}
				return
			}
			if c.from == "origin" {
				want = f.originsBranch(t)
			}
			wantRebased := ""
			if c.rebased {
				wantRebased = want
			}
			if err != nil || rebased != wantRebased || pushed != c.pushed {
				t.Errorf("takeRebase = %q, pushed %v, %v; want %q, pushed %v", rebased, pushed, err, wantRebased, c.pushed)
			}
			if on, at := wt.git("symbolic-ref", "--short", "HEAD"), wt.git("rev-parse", "HEAD"); on != testBranch || at != want {
				t.Errorf("the worktree is on %s at %s, want %s at %s", on, at, testBranch, want)
			}
		})
	}
}

// forget drops commit from the clone, as in one on a machine that never had it.
func forget(wt gitRepo, commit string) {
	wt.t.Helper()
	wt.git("reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	gitOK(wt.repo, "update-ref", "-d", "ORIG_HEAD")
	wt.git("prune", "--expire=now")
	if gitOK(wt.repo, "cat-file", "-e", commit) {
		wt.t.Fatalf("the clone still has %s", commit)
	}
}

// A branch that merged its new base in holds the commit the rebase moves onto.
// When origin has that merge, and only lacks a commit made here since, neither
// is a rebase: takeRebase makes nothing of them, and the commit stays.
func TestTakeRebaseKeepsACommitOriginLacksOfABranchThatMergedItsNewBase(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[1].move(t, f)
	f.mergeMainIn(t)
	wt := gitRepo{t, f.worktree()}
	tip := wt.commit("since", "since.go", "package a // since\n")
	f.stoppedRestack(t, task, onto, base, restackStops[1].stop)

	stopped, _ := openRestack(recordsAfter(t, task, 0))
	rebased, pushed, err := takeRebase(task, wt.repo, stopped, nil)
	if rebased != "" || pushed || err != nil {
		t.Errorf("takeRebase = %q, pushed %v, %v; want no rebase", rebased, pushed, err)
	}
	if at := wt.git("rev-parse", testBranch); at != tip {
		t.Errorf("the branch is at %s, want it left at %s", at, tip)
	}
}

// Work that was on the branch, taken out and pushed, then made again here since
// the stop has the same patch as a commit origin holds, and origin's tip lacks
// it. takeRebase doesn't move the branch off it.
func TestTakeRebaseKeepsAChangeMadeAgainHere(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	wt := gitRepo{t, f.worktree()}
	made := wt.git("rev-parse", "HEAD")
	wt.git("revert", "--no-edit", made)
	wt.git("push", "-q", "origin", testBranch)
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
	wt.git("switch", "-q", testBranch)
	wt.git("cherry-pick", made)
	again := wt.git("rev-parse", "HEAD")

	stopped, _ := openRestack(recordsAfter(t, task, 0))
	_, _, err := takeRebase(task, wt.repo, stopped, nil)
	if want := testBranch + " here has commits made since: in "; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("takeRebase says %v, want %q in it", err, want)
	}
	if at := wt.git("rev-parse", testBranch); at != again {
		t.Errorf("the branch is at %s, want it left at %s", at, again)
	}
}

// A worktree someone put on another branch since the stop stays there, when the branch
// here has the rebase already.
func TestTakeRebaseLeavesTheWorktreeWhereItWasPut(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[3].stop)
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", "-c", "elsewhere")

	stopped, _ := openRestack(recordsAfter(t, task, 0))
	if rebased, _, err := takeRebase(task, wt.repo, stopped, nil); rebased != wt.git("rev-parse", testBranch) || err != nil {
		t.Errorf("takeRebase = %q, %v; want the rebase %s has", rebased, err, testBranch)
	}
	if on := wt.git("symbolic-ref", "--short", "HEAD"); on != "elsewhere" {
		t.Errorf("the worktree is on %s, want it left on elsewhere", on)
	}
}

// A task given another branch since the stop keeps its worktree on that one,
// whether the rebase was made or not, and whether the old branch is still here.
func TestTakeRebaseLeavesATaskOnItsNewBranch(t *testing.T) {
	for name, c := range map[string]struct {
		stop   int // of restackStops
		onto   []string
		then   func(wt gitRepo, onOrigin string)
		pushed bool
	}{
		"renamed, with no rebase made":            {1, []string{"branch", "-m", "renamed"}, nil, false},
		"renamed, with the rebase on origin":      {2, []string{"branch", "-m", "renamed"}, nil, true},
		"started from the old, with it on origin": {2, []string{"switch", "-q", "-c", "renamed"}, nil, true},
		"started beside the detached worktree":    {2, []string{"branch", "renamed", testBranch}, nil, true},
		"started from the old, which went on": {2, []string{"switch", "-q", "-c", "renamed"}, func(wt gitRepo, _ string) {
			wt.git("switch", "-q", testBranch)
			wt.commit("since", "since.go", "package a // since\n")
			wt.git("switch", "-q", "renamed")
		}, true},
		"started from the old, whose rebase origin lost a commit of": {2, []string{"switch", "-q", "-c", "renamed"}, func(wt gitRepo, onOrigin string) {
			wt.git("push", "-q", "--force", "origin", onOrigin+"~1:"+testBranch)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			onto, base := parentMoves[1].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[c.stop].stop)
			wt := gitRepo{t, f.worktree()}
			if c.onto[1] != "renamed" {
				wt.git("switch", "-q", testBranch)
			}
			wt.git(c.onto...)
			if c.then != nil {
				c.then(wt, f.originsBranch(t))
			}
			tip := wt.git("rev-parse", "renamed")
			f.set(t, task, "branch", "renamed")

			stopped, _ := openRestack(recordsAfter(t, task, 0))
			if _, pushed, err := takeRebase(task, wt.repo, stopped, nil); pushed != c.pushed || err != nil {
				t.Errorf("takeRebase says pushed %v, %v; want pushed %v", pushed, err, c.pushed)
			}
			if on, at := wt.git("symbolic-ref", "--short", "HEAD"), wt.git("rev-parse", "HEAD"); on != "renamed" || at != tip {
				t.Errorf("the worktree is on %s at %s, want it on renamed at %s", on, at, tip)
			}
		})
	}
}

// A task given another branch once the old one's rebase was pushed keeps its
// worktree on the new one, and its base: crew restack --finish ends the restack,
// and records nothing else.
func TestACutShortRestackLeavesATaskOnItsNewBranch(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	old := task.Get("base_sha")
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", testBranch)
	wt.git("switch", "-q", "-c", "renamed")
	f.set(t, task, "branch", "renamed")

	if err := f.restackFinish(); err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	if on := wt.git("symbolic-ref", "--short", "HEAD"); on != "renamed" {
		t.Errorf("the worktree is on %s, want it left on renamed", on)
	}
	if at := task.Get("base_sha"); at != old || task.Base() != parentBranch {
		t.Errorf("the task's base is %s at %s, want %s at %s", task.Base(), at, parentBranch, old)
	}
	if task.restacking() {
		t.Error("the restack is still open")
	}
}

// crew restack --finish leaves a restack it can't finish open, for the next one.
func TestARestackThatCantBeFinishedStaysOpen(t *testing.T) {
	for name, c := range map[string]struct {
		stop int // of restackStops
		but  func(t *testing.T, wt gitRepo, onto string)
		says string
	}{
		"the branch here went on once the rebase was pushed": {2, func(t *testing.T, wt gitRepo, _ string) {
			wt.git("switch", "-q", testBranch)
			wt.commit("since", "since.go", "package a // since\n")
		}, "here may hold changes that origin's doesn't"},
		"the base can't be recorded": {3, func(t *testing.T, _ gitRepo, onto string) {
			failWrites(t, "base_sha: "+onto)
		}, "no space left on device"},
		"its end can't be recorded": {3, func(t *testing.T, _ gitRepo, _ string) {
			failWrites(t, "restack_ended")
		}, "couldn't record how " + testTask + "'s restack ended (no space left on device)"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			onto, base := parentMoves[1].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[c.stop].stop)
			c.but(t, gitRepo{t, f.worktree()}, onto)

			if err := f.restackFinish(); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("restack --finish = %v, want %q in it", err, c.says)
			}
			if !task.restacking() || strings.Contains(contents(t, task.Doc), "gave it up") {
				t.Error("crew gave the restack up, want it left open")
			}
		})
	}
}

// Whether the push of a restack crew was stopped in went through is origin's
// to say, whatever the worktree holds: a worktree made again starts from the
// branch here, which may be older than origin's, as it may be on a machine
// the crew moved to.
func TestACutShortRestackThatOriginHasIsFinishedFromOrigin(t *testing.T) {
	for _, c := range []struct {
		name   string
		strand func(t *testing.T, f testCrew, wt gitRepo)
	}{
		{"with the worktree made again from the branch here", func(t *testing.T, f testCrew, wt gitRepo) {
			gitRepo{t, f.repo}.git("worktree", "remove", "--force", wt.repo)
		}},
		{"with the worktree on an older commit of the branch", func(t *testing.T, f testCrew, wt gitRepo) {
			wt.git("switch", "-q", "-C", testBranch, "HEAD~1")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			onto, base := parentMoves[0].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
			wt := gitRepo{t, f.worktree()}
			c.strand(t, f, wt)
			pushed := (gitRepo{t, f.origin}).git("rev-parse", testBranch)
			pushes := countPushes(t, f)

			if err := f.restackFinish(); err != nil {
				t.Fatalf("restack --finish: %v", err)
			}
			if got := (gitRepo{t, f.Home}).git("log", "-1", "--format=%s"); got != "restack p/"+testTask {
				t.Errorf("the ledger's last commit is %q, want the restack's", got)
			}
			if n := pushes(); n != 0 {
				t.Errorf("crew pushed %d time(s), want none", n)
			}
			if here, there := wt.git("rev-parse", testBranch), (gitRepo{t, f.origin}).git("rev-parse", testBranch); here != pushed || there != pushed {
				t.Errorf("the branch is at %s here and %s on origin, want both at the commit pushed, %s", here, there, pushed)
			}
			if sha := task.Get("base_sha"); sha != onto {
				t.Errorf("base_sha is %s, want %s", sha, onto)
			}
			if task.restacking() {
				t.Error("the restack is still open")
			}
		})
	}
}

// When only origin can say whether a stopped crew restack was pushed, and crew
// can't fetch, crew restack --tick changes nothing and leaves it to a later tick.
func TestACutShortCrewRestackWaitsForOrigin(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestackBy(t, task, "crew restack", onto, base, restackStops[1].stop)
	f.goAway(t)
	before, file := f.whereItIs(t, task), contents(t, task.Doc)

	err := f.restackTick()
	if want := "crew was stopped in 001-task's restack, and can't see whether origin has its rebase: git fetch failed"; exitCode(err) != exitNotYet || err.Error() != want {
		t.Errorf("restack --tick = %v, want it to exit %d saying %q", err, exitNotYet, want)
	}
	if at := f.whereItIs(t, task); at != before || contents(t, task.Doc) != file || !task.restacking() {
		t.Errorf("crew left the work at %s, with the restack open: %v; want nothing changed, and it open at %s", at, task.restacking(), before)
	}
}

// A driver pushes its rebase only once the branch here has it, and crew restack
// only once it's on record. So a restack stopped before that was never pushed,
// and crew restack --finish gives it up without waiting for origin: the branch
// and the task's base stay where they were.
func TestACutShortRestackThatWasNeverPushedDoesntWaitForOrigin(t *testing.T) {
	for name, c := range map[string]struct {
		by   string
		stop int // of restackStops
	}{
		"a driver's, before the branch moved":            {byCrewDrive, 1},
		"crew restack's, before its rebase was recorded": {"crew restack", 0},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			onto, base := parentMoves[0].move(t, f)
			before := f.whereItIs(t, task)
			reason := f.stoppedRestackBy(t, task, c.by, onto, base, restackStops[c.stop].stop)
			f.goAway(t)

			if err := f.restackFinish(); err != nil {
				t.Errorf("restack --finish = %v, want no error", err)
			}
			if n := restacks(t, task); n != 1 {
				t.Errorf("%d restacks are on record, want one", n)
			}
			if at := f.whereItIs(t, task); at != before {
				t.Errorf("the work is at %s, want it left at %s", at, before)
			}
			if says := "restack (" + reason + "): crew was stopped partway, and gave it up"; !strings.Contains(contents(t, task.Doc), says) {
				t.Errorf("the Log doesn't say %q", says)
			}
		})
	}
}

// Someone else can rebase the branch onto the same commit, and push it, once
// crew was stopped before its own push. Origin's branch then has the shape of
// crew's rebase, and isn't it: crew restack --finish gives the restack up, and
// neither branch moves.
func TestACutShortRestackIsntTakenForSomeoneElsesRebase(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	old := task.Get("base_sha")
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[1].stop)
	wt := gitRepo{t, f.worktree()}
	here := wt.git("rev-parse", testBranch)

	theirs := gitRepo{t, filepath.Join(t.TempDir(), "theirs")}
	wt.git("clone", "-q", "--branch", testBranch, f.origin, theirs.repo)
	theirs.git("rebase", "-q", "--signoff", "--onto", onto, old) // no commit has crew's SHA
	theirs.git("push", "-q", "--force", "origin", testBranch)
	there := f.originsBranch(t)

	if err := f.restackFinish(); err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	if n := restacks(t, task); n != 1 {
		t.Errorf("%d restacks are on record, want one", n)
	}
	if at, on := wt.git("rev-parse", testBranch), f.originsBranch(t); at != here || on != there {
		t.Errorf("the branch is at %s here and %s on origin, want it left at %s and %s", at, on, here, there)
	}
	if at := task.Get("base_sha"); at != old {
		t.Errorf("base_sha is %s, want it left at %s", at, old)
	}
}

// crew restack --finish on a machine that doesn't run the crew leaves the
// worktree alone: a rebase crew was stopped in stays where it stopped.
func TestACutShortRestackWaitsForTheMachineThatRunsTheCrew(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
	writeFile(t, f.Crew, "laptop\n", "host")

	err := f.restackFinish()
	if want := "crew runs on laptop; this machine can only read (crew host up --take moves it here)"; err == nil || err.Error() != want {
		t.Errorf("restack --finish = %v, want %q", err, want)
	}
	wt := gitRepo{t, f.worktree()}
	if !isDir(wt.git("rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")) {
		t.Error("the rebase crew was stopped in is gone")
	}
}

// A restack crew was stopped in is finished in the task's worktree, even when
// the task file names another by the time crew has fetched to see whether
// origin has it.
func TestACutShortRestackStaysInTheTasksWorktree(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	gitRepo{t, f.repo}.git("worktree", "add", "-q", "-b", "elsewhere", elsewhere)
	started, release := holdFetch(t, f)
	finished := make(chan error, 1)
	go func() { finished <- f.restackFinish() }()
	started()
	other := f.another()
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	if err := task.Set("worktree", elsewhere); err != nil {
		t.Fatal(err)
	}
	other.unlock()

	release()
	if err := <-finished; err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	wt := gitRepo{t, f.worktree()}
	if isDir(wt.git("rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")) {
		t.Error("the rebase crew was stopped in is still there")
	}
	if head, _ := git(wt.repo, "symbolic-ref", "--quiet", "--short", "HEAD"); head != testBranch {
		t.Errorf("the task's worktree is on %q, want %s", head, testBranch)
	}
	if head := (gitRepo{t, elsewhere}).git("symbolic-ref", "--short", "HEAD"); head != "elsewhere" {
		t.Errorf("the other worktree is on %s, want elsewhere", head)
	}
}

// While another crew command works in the task's worktree, crew restack
// refuses, to be run again later, and changes nothing.
func TestRestackWaitsWhileAnotherCrewCommandWorksInTheWorktree(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentMoves[0].move(t, f)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.worktreeLock(p, task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	before := contents(t, task.Doc)

	err = cmdRestack(f.Crew, []string{testTask})
	var waits *exitError
	if want := "another crew command is working in 001-task's worktree; this one can run once it's done"; !errors.As(err, &waits) || waits.code != exitNotYet || err.Error() != want {
		t.Errorf("restack = %v, want it to exit %d saying %q", err, exitNotYet, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the restack changed the task file to\n%s\nfrom\n%s", after, before)
	}
}
