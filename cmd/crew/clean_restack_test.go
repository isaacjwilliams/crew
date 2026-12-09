package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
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
func handedOverOnAParent(t *testing.T) (testCrew, Task, string) {
	t.Helper()
	f := newTestCrew(t, "git")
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
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Stacked on #11.\n\nAdds paging.\n")}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	f.unlock()
	return f, task, f.fakes.gh.PRs[0].Body
}

// parent is handedOverOnAParent's parent task.
func (f testCrew) parent() Task {
	return Task{Doc{f.path("projects", "p", "tasks", parentTask+".md")}}
}

// The ways a parent moves that a clean restack follows: each moves it, and
// gives back the commit and the base the task's branch belongs on now.
var parentMoves = []struct {
	name string
	move func(t *testing.T, f testCrew) (onto, base string)
}{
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

// restack runs crew restack on the task, and gives back the ledger lock it
// may have kept.
func (f testCrew) restack() error {
	err := cmdRestack(f.Crew, []string{testTask})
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

// A clean restack after hand-over is crew's own: it starts no session, and
// leaves the task as a finished restack would, on the commit and base it
// belongs on now, with its PR, its worker and its evidence as they were.
func TestRestackOfAHandedOverTaskIsCrewsOwn(t *testing.T) {
	for _, m := range parentMoves {
		t.Run(m.name, func(t *testing.T) {
			f, task, body := handedOverOnAParent(t)
			f.workers("done", false)
			oldBaseSHA := task.Get("base_sha")
			onto, base := m.move(t, f)

			if err := f.restack(); err != nil {
				t.Fatalf("restack: %v", err)
			}
			if n := len(f.fakes.claude.Launches); n != 0 {
				t.Errorf("the restack started %d session(s), want none", n)
			}
			here := gitRepo{t, f.repo}.git("rev-parse", "refs/heads/"+testBranch)
			wt := gitRepo{t, f.worktree()}
			if head, there := wt.git("rev-parse", "HEAD"), (gitRepo{t, f.origin}).git("rev-parse", testBranch); head != here || there != here {
				t.Errorf("the branch is at %s here, %s in the worktree and %s on origin; want them the same", here, head, there)
			}
			if st := wt.git("status", "--porcelain"); st != "" {
				t.Errorf("the worktree isn't clean:\n%s", st)
			}
			if own := wt.git("log", "--format=%s", onto+".."+testBranch); own != "sort\npage" {
				t.Errorf("the branch has\n%s\nover %s; want the task's own commits, sort and page", own, onto)
			}
			idx := f.branches("p")
			if why := idx.restackReason(task, f.repo) + idx.retargetReason(task, f.repo); why != "" {
				t.Errorf("after the restack crew still says %q", why)
			}
			if task.Get("base_sha") != onto || !strings.HasPrefix(task.Get("earlier_base_shas"), oldBaseSHA) {
				t.Errorf("base_sha %s, earlier_base_shas %q; want %s, after %s", task.Get("base_sha"), task.Get("earlier_base_shas"), onto, oldBaseSHA)
			}
			pr := f.fakes.gh.PRs[0]
			if task.Base() != base || pr.Base != base || pr.Body != body {
				t.Errorf("the task's base is %s, and its PR targets %s with the body\n%s\nwant %s, and the body the hand-over wrote:\n%s", task.Base(), pr.Base, pr.Body, base, body)
			}
			if task.Status() != PROpen || task.WorkerJob() != "w1" || task.Get("worker_session") != "w1-session" {
				t.Errorf("the task is %s with worker %s (session %s); want pr-open with w1 (w1-session)", task.Status(), task.WorkerJob(), task.Get("worker_session"))
			}
			if err := checkEvidence(task, f.repo); err != nil {
				t.Errorf("after the restack, the evidence check says: %v", err)
			}

			// A review round takes the task out of pr-open; its hand-over
			// writes the body as recorded.
			f.fakes.gh.PRs[0].Body = ""
			if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
				t.Fatal(err)
			}
			if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
				t.Fatalf("hand-over after the restack: %v", err)
			}
			f.unlock()
			if got := f.fakes.gh.PRs[0].Body; got != body {
				t.Errorf("the next hand-over wrote the PR body\n%s\nwant\n%s", got, body)
			}
		})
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

// A restack whose rebase conflicts starts a restack session, told where crew's
// own try stopped, and leaves nothing half done: no rebase in progress, and the
// branch where it was here and on origin.
func TestACleanRestackThatConflictsStartsASession(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	conflictingParent(t, f)
	before := f.branchState(t)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if n := len(f.fakes.claude.Launches); n != 1 {
		t.Fatalf("restack started %d session(s), want one", n)
	}
	if l := f.lastLaunch(t); !strings.Contains(strings.Join(l, " "), "--model sonnet") {
		t.Errorf("the restack session started with %q, want it on Sonnet", l)
	}
	want := "crew tried this restack itself, and it stopped on conflicts in page.go. Your branch is where it was. Restack (" + parentTask + " moved): rebase your branch with"
	f.wantASessionTold(t, want, before)
	if task.Status() != Working {
		t.Errorf("the task is %s, want working", task.Status())
	}
	wt := gitRepo{t, f.worktree()}
	for _, dir := range []string{"rebase-merge", "rebase-apply"} {
		if _, err := os.Stat(wt.git("rev-parse", "--path-format=absolute", "--git-path", dir)); err == nil {
			t.Errorf("the worktree has a rebase in progress (%s)", dir)
		}
	}
	if head := wt.git("symbolic-ref", "HEAD"); head != "refs/heads/"+testBranch {
		t.Errorf("the worktree's HEAD is %s, want the task's branch", head)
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

// Uncommitted changes in the worktree are a session's to carry on from: crew
// leaves them as they are, and the restack session's prompt says so.
func TestRestackWithUncommittedChangesStartsASession(t *testing.T) {
	f, _, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	gitRepo{t, f.worktree()}.write("page.go", "package a // pages, half rewritten\n", "half-done.go", "package a\n")
	before := f.branchState(t)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	want := uncommittedChanges + " Once they're committed, restack as below. Restack (" + parentTask + " moved): rebase your branch with"
	f.wantASessionTold(t, want, before)
}

// A worktree off the task's branch is a session's to settle: crew rebases and
// pushes nothing, and leaves the worktree where it was.
func TestRestackOfAWorktreeOffItsBranchStartsASession(t *testing.T) {
	for _, c := range []struct{ name, switchTo string }{
		{"on another branch", "-c other"},
		{"on a detached HEAD", "--detach"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, _, _ := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[0].move(t, f)
			wt := gitRepo{t, f.worktree()}
			wt.git(append([]string{"switch", "--quiet"}, strings.Fields(c.switchTo)...)...)
			before, head := f.branchState(t), wt.git("rev-parse", "HEAD")

			if err := f.restack(); err != nil {
				t.Fatalf("restack: %v", err)
			}
			f.wantASessionTold(t, "Your worktree doesn't have your branch "+testBranch+" checked out, so crew didn't restack it itself.", before)
			if after := wt.git("rev-parse", "HEAD"); after != head {
				t.Errorf("the restack moved the worktree's HEAD to %s from %s", after, head)
			}
		})
	}
}

// A rebase that stops with no conflict (a pre-rebase hook refused it, say)
// starts a session told git's own last word, and leaves the branch as it was.
func TestACleanRestackThatGitStopsStartsASession(t *testing.T) {
	f, _, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	gitHook(t, f.repo, "pre-rebase", "echo 'pre-rebase: not on a Friday' >&2; exit 1")
	before := f.branchState(t)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	want := "crew tried this restack itself, and git stopped it: error: The pre-rebase hook refused to rebase. Your branch is where it was."
	f.wantASessionTold(t, want, before)
	if head := (gitRepo{t, f.worktree()}).git("symbolic-ref", "--short", "HEAD"); head != testBranch {
		t.Errorf("the worktree is on %s, want %s", head, testBranch)
	}
}

// A rebase drops merge commits, and with them a change made in a merge alone:
// crew pushes no rebase that lost one, and starts a session that's told so,
// with the branch where it was.
func TestACleanRestackThatWouldDropAMergesChangeStartsASession(t *testing.T) {
	f, _, _ := handedOverOnAParent(t)
	f.workers("done", false)
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", "-c", "side")
	wt.commit("side", "side.go", "package a // on the side\n")
	wt.git("switch", "-q", testBranch)
	wt.git("merge", "-q", "--no-ff", "--no-commit", "side")
	wt.write("merged.go", "package a // made in the merge\n")
	wt.git("add", "merged.go")
	wt.git("commit", "-qm", "merge side")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	parentMoves[0].move(t, f)
	before := f.branchState(t)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	want := "crew tried this restack itself, and the rebase changed your branch's work: a change made only in a merge commit, say, which a rebase drops. Your branch is where it was."
	f.wantASessionTold(t, want, before)
}

// crew's rebase moves no branch but the task's, whatever the user's git config
// says: rebase.updateRefs would otherwise move another branch that points into
// the task's commits, and the task's own branch before origin has the rebase.
func TestACleanRestackMovesNoOtherBranch(t *testing.T) {
	f, _, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	repo := gitRepo{t, f.repo}
	repo.git("config", "rebase.updateRefs", "true")
	repo.git("branch", "experiment", testBranch)
	experiment := repo.git("rev-parse", "experiment")

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if now := repo.git("rev-parse", "experiment"); now != experiment {
		t.Errorf("the restack moved the branch experiment to %s from %s", now, experiment)
	}
	if here, there := repo.git("rev-parse", testBranch), (gitRepo{t, f.origin}).git("rev-parse", testBranch); here != there {
		t.Errorf("the branch is at %s here and %s on origin, want the restack pushed", here, there)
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
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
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

// A clean restack that pushed but can't write the task file says so, with
// what to record, worked out before the push: the task file may not even be
// readable by then. Here the restack is a crew restack --again after an
// earlier session was sent it, retarget and all, and didn't make it. Once
// what it says is recorded, the task is on its base, its old cut is kept for
// the evidence, and crew makes the retarget.
func TestACleanRestackThatCantRecordItsBaseSaysSo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads and writes wherever it likes")
	}
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	oldBaseSHA := task.Get("base_sha")
	onto, base := parentMoves[1].move(t, f) // squash-merged into main
	task.Set("restack_sent", onto)
	task.Set("retarget_sent", base)
	tasks := filepath.Dir(task.Path)
	t.Cleanup(func() { os.Chmod(tasks, 0o755); os.Chmod(task.Path, 0o644) })
	gitHook(t, f.repo, "pre-push", "/bin/chmod a-w "+tasks+" && /bin/chmod a-r "+task.Path)

	err := cmdRestack(f.Crew, []string{testTask, "--again"})
	f.unlock()
	want := "pushed " + testTask + "'s restack onto " + cut(onto, 12) + ", but couldn't record its base ("
	set := "crew set " + testTask + " "
	record := "record it with " + set + "base " + base + "; " + set + "base_sha " + onto + "; " + set + "earlier_base_shas " + oldBaseSHA + "; " + set + "retarget_sent"
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), record) {
		t.Fatalf("restack that can't write the task file = %v, want it to say %q and end %q", err, want, record)
	}
	if there := (gitRepo{t, f.origin}).git("rev-parse", testBranch); !gitOK(f.origin, "merge-base", "--is-ancestor", onto, there) {
		t.Errorf("origin's branch is at %s, want the rebase onto %s pushed", there, cut(onto, 12))
	}

	os.Chmod(tasks, 0o755)
	os.Chmod(task.Path, 0o644)
	if b, sha := task.Base(), task.Get("base_sha"); b != parentBranch || sha != oldBaseSHA {
		t.Errorf("the task's base is %s at %s, want both as they were", b, sha)
	}
	for _, kv := range [][]string{{"base", base}, {"base_sha", onto}, {"earlier_base_shas", oldBaseSHA}, {"retarget_sent"}} {
		if err := cmdSet(f.Crew, append([]string{testTask}, kv...)); err != nil {
			t.Fatalf("crew set %s: %v", kv[0], err)
		}
	}
	gitRepo{t, f.repo}.git("fetch", "-q", "origin")
	if idx := f.branches("p"); !idx.onBase(task, f.repo) || !strings.HasPrefix(task.Get("earlier_base_shas"), oldBaseSHA) {
		t.Errorf("once the base is recorded, the task isn't on %s, or earlier_base_shas %q lost %s", base, task.Get("earlier_base_shas"), oldBaseSHA)
	}
	if err := f.restack(); err != nil || f.fakes.gh.PRs[0].Base != base {
		t.Errorf("restack once the base is recorded = %v, and the PR targets %s; want it retargeted to %s", err, f.fakes.gh.PRs[0].Base, base)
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

// A clean restack switches the worktree to a detached HEAD and back onto its
// branch. A post-checkout hook that fails on every checkout doesn't stop it
// (switchTo).
func TestARestackGoesOnWhenAPostCheckoutHookFails(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[1].move(t, f)
	gitHook(t, f.repo, "post-checkout", "exit 1")

	err := f.restack()
	idx := f.branches("p")
	if why := idx.restackReason(task, f.repo) + idx.retargetReason(task, f.repo); err != nil || why != "" {
		t.Errorf("restack = %v, and crew still says %q; want it restacked and recorded", err, why)
	}
	if head := (gitRepo{t, f.worktree()}).git("symbolic-ref", "--short", "HEAD"); head != testBranch {
		t.Errorf("after the restack the worktree is on %s, want %s", head, testBranch)
	}
}

// A retarget GitHub refuses after crew pushed the restack leaves the retarget
// due, and crew makes it once GitHub takes it. That holds too when an earlier
// restack session was sent the same retarget and never made it, and crew
// restack --again then made the restack with no session.
func TestARestackWhoseRetargetGitHubRefusesLeavesTheRetargetDue(t *testing.T) {
	for _, c := range []struct {
		name         string
		earlierSends bool
	}{
		{"crew's first try", false},
		{"after a session sent the retarget", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, body := handedOverOnAParent(t)
			f.workers("done", false)
			onto, _ := parentMoves[1].move(t, f) // squash-merged into main
			args := []string{testTask}
			if c.earlierSends {
				task.Set("restack_sent", onto)
				task.Set("retarget_sent", "main")
				args = append(args, "--again")
			}
			f.fakes.gh.NoEdits = true

			err := cmdRestack(f.Crew, args)
			f.unlock()
			if err != nil {
				t.Fatalf("restack: %v", err)
			}
			if here, there := (gitRepo{t, f.repo}).git("rev-parse", testBranch), (gitRepo{t, f.origin}).git("rev-parse", testBranch); here != there || task.Base() != "main" {
				t.Errorf("the branch is at %s here and %s on origin, with base %s; want the restack pushed and main recorded", here, there, task.Base())
			}
			idx := f.branches("p")
			if pr, why := f.fakes.gh.PRs[0], idx.retargetReason(task, f.repo); pr.Base != parentBranch || why != "PR targets "+parentBranch+", not main" {
				t.Errorf("the PR targets %s, and crew says %q; want it still on %s, with the retarget due", pr.Base, why, parentBranch)
			}

			f.fakes.gh.NoEdits = false
			if err := f.restack(); err != nil {
				t.Fatalf("restack once GitHub takes it: %v", err)
			}
			if pr := f.fakes.gh.PRs[0]; pr.Base != "main" || pr.Body != body || len(f.fakes.claude.Launches) != 0 {
				t.Errorf("the PR targets %s with the body\n%s\nand %d session(s) started; want main, the body as written, and none", pr.Base, pr.Body, len(f.fakes.claude.Launches))
			}
		})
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
