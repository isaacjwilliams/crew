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
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Adds paging.\n")}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, f, sha, "go test ./...: ok")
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
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
		t.Errorf("the restack session's prompt is\n%s\nwant it to say\n%s", prompt, want)
	}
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
	if after := f.branchState(t); after != before {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
	}
}

// While the worker is busy, restack changes nothing; once it's idle, the
// restack goes through.
func TestRestackWaitsForABusyWorker(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("working", true)
	parentMoves[0].move(t, f)
	before, state := contents(t, task.Doc), f.branchState(t)

	err := f.restack()
	if err == nil || !strings.HasPrefix(err.Error(), "worker w1 is busy (") || !strings.HasSuffix(err.Error(), "). crew tick restacks 001-task once it's free") {
		t.Errorf("restack while the worker is busy = %v, want it to wait", err)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the restack changed the task file to\n%s\nfrom\n%s", after, before)
	}
	if after := f.branchState(t); after != state {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, state)
	}

	f.workers("done", false)
	if err := f.restack(); err != nil {
		t.Fatalf("restack once the worker is idle: %v", err)
	}
	if why := f.branches("p").restackReason(task, f.repo); why != "" || len(f.fakes.claude.Launches) != 0 {
		t.Errorf("once the worker is idle, crew still says %q, and started %d session(s); want it restacked, with none", why, len(f.fakes.claude.Launches))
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

// A task moved to another base or branch while a restack waits for the lock
// isn't restacked by the plan crew made before: crew leaves its branches and
// PR as they are, for the next tick to restack it as it is now.
func TestRestackOfATaskMovedWhileItWaitedForTheLockWaits(t *testing.T) {
	const renamed = "agent/renamed"
	for _, c := range []struct {
		name, key, value, want string
	}{
		{"onto another base", "base", "main", testTask + "'s base is main now, not " + parentTask + "'s branch; not restacking it onto "},
		{"to another branch at the same commit", "branch", renamed, testTask + "'s branch is " + renamed + " now, not " + testBranch + "; not restacking it onto "},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, body := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[0].move(t, f)
			repo := gitRepo{t, f.repo}
			repo.git("push", "-q", "origin", testBranch+":refs/heads/"+renamed)
			repo.git("fetch", "-q", "origin")
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			state, other := f.branchState(t), gitRepo{t, f.origin}.git("rev-parse", renamed)
			lock, err := flock(f.path(".crew.lock"), 0, time.Sleep)
			if err != nil {
				t.Fatal(err)
			}
			f.fakes.onSleep = func(time.Duration) {
				if err := task.Set(c.key, c.value); err != nil {
					t.Fatal(err)
				}
				lock.Close()
			}

			err = f.sendRebase(p, f.branches("p"), task, f.parent(), "", false)
			f.unlock()
			if err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("restack of a task moved while it waited = %v, want it to say %q", err, c.want)
			}
			if after := f.branchState(t); after != state {
				t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, state)
			}
			if after := (gitRepo{t, f.origin}).git("rev-parse", renamed); after != other {
				t.Errorf("the restack moved origin's %s to %s, from %s", renamed, after, other)
			}
			if pr := f.fakes.gh.PRs[0]; pr.Base != parentBranch || pr.Body != body {
				t.Errorf("the PR targets %s with the body\n%s\nwant %s and the body the hand-over wrote", pr.Base, pr.Body, parentBranch)
			}
		})
	}
}

func TestRestackSentWhileItWaitedForTheLockIsNotSentAgain(t *testing.T) {
	f, task, body := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	repo := gitRepo{t, f.repo}
	repo.git("fetch", "-q", "origin")
	onto := repo.git("rev-parse", "origin/"+parentBranch)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	state := f.branchState(t)
	other, err := flock(f.path(".crew.lock"), 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.onSleep = func(time.Duration) {
		if err := task.Set("restack_sent", onto); err != nil {
			t.Fatal(err)
		}
		other.Close()
	}

	err = f.sendRebase(p, f.branches("p"), task, f.parent(), "", false)
	f.unlock()
	if want := testTask + "'s worker was already asked to restack onto " + cut(onto, 12); err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("restack sent while it waited = %v, want it to say %q", err, want)
	}
	if after := f.branchState(t); after != state {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, state)
	}
	if pr := f.fakes.gh.PRs[0]; pr.Base != parentBranch || pr.Body != body {
		t.Errorf("the PR targets %s with the body\n%s\nwant %s and the body the hand-over wrote", pr.Base, pr.Body, parentBranch)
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
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
		t.Errorf("the restack session's prompt is\n%s\nwant it to say\n%s", prompt, want)
	}
	if after := f.branchState(t); after != before {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
	}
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
			before := f.branchState(t) + "\n" + wt.git("rev-parse", "HEAD")

			if err := f.restack(); err != nil {
				t.Fatalf("restack: %v", err)
			}
			want := "Your worktree doesn't have your branch " + testBranch + " checked out, so crew didn't restack it itself."
			if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
				t.Errorf("the restack session's prompt is\n%s\nwant it to say\n%s", prompt, want)
			}
			if after := f.branchState(t) + "\n" + wt.git("rev-parse", "HEAD"); after != before {
				t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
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
	f.gitHook(t, "pre-rebase", "echo 'pre-rebase: not on a Friday' >&2; exit 1")
	before := f.branchState(t)

	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	want := "crew tried this restack itself, and git stopped it: error: The pre-rebase hook refused to rebase. Your branch is where it was."
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
		t.Errorf("the restack session's prompt is\n%s\nwant it to say\n%s", prompt, want)
	}
	if head := (gitRepo{t, f.worktree()}).git("symbolic-ref", "--short", "HEAD"); head != testBranch {
		t.Errorf("the worktree is on %s, want %s", head, testBranch)
	}
	if after := f.branchState(t); after != before {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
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
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
		t.Errorf("the restack session's prompt is\n%s\nwant it to say\n%s", prompt, want)
	}
	if after := f.branchState(t); after != before {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
	}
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
	if want := disagreement(task, f.repo); want == "" || !strings.Contains(f.lastPrompt(t), want) {
		t.Errorf("the restack session's prompt is\n%s\nwant it to say\n%s", f.lastPrompt(t), want)
	}
	if after := f.branchState(t); after != before {
		t.Errorf("the restack changed the branch or worktree to\n%s\nfrom\n%s", after, before)
	}
	if pr := f.fakes.gh.PRs[0]; pr.Base != parentBranch || pr.Body != body {
		t.Errorf("the PR targets %s with the body\n%s\nwant %s and the body the hand-over wrote", pr.Base, pr.Body, parentBranch)
	}
}

func TestDisagreement(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	start := g.commit("start", "shared", "1\n2\n3\n4\n5\n6\n7\n")
	g.git("checkout", "-q", "-b", "agent/t")
	own := g.commit("own work", "shared", "1\n2\n3\n4\nfive\n6\n7\n")
	more := g.commit("more own work", "more", "more\n")
	g.git("checkout", "-q", "main")
	nearby := g.commit("main changes a line near the branch's", "shared", "1\n2\nthree\n4\n5\n6\n7\n")
	g.git("update-ref", "refs/remotes/origin/main", "HEAD")
	g.git("checkout", "-q", "-b", "rebased", own)
	g.git("rebase", "-q", nearby)
	rebased := g.git("rev-parse", "HEAD")
	g.merge("merged", own, nearby)
	merged := g.amend("merge", "a change of the merge's own\n")
	g.git("checkout", "-q", "main")
	task := stackTask(t, t.TempDir(), "001-t", "base: main", "branch: agent/t", "base_sha: "+start)

	opening := func(here, there string) string {
		return "Your branch agent/t and origin's disagree: it's at " + cut(here, 12) + " here and at " + cut(there, 12) + " on origin, as last fetched."
	}
	holdsAll := func(here, there string) string {
		return opening(here, there) + " Yours holds every change origin's does (a rebase not yet pushed, say), so once it's ready, push it over origin's with `crew force-push 001-t " + there + "`."
	}
	lacks := func(since string) func(here, there string) string {
		return func(here, there string) string {
			return opening(here, there) + " Origin's holds changes yours doesn't: compare its commits (`git log --oneline " + cut(since, 12) + ".." + cut(there, 12) + "`) with yours, bring those changes in before you push, and push nothing whose lease would drop them."
		}
	}
	for _, c := range []struct {
		name, here, there string
		want              func(here, there string) string
	}{
		{"the same commit", own, own, func(_, _ string) string { return "" }},
		{"a commit only origin has", own, more, lacks(start)},
		{"a commit only here", more, own, holdsAll},
		{"a rebase not yet pushed, onto a change next to the branch's", rebased, own, holdsAll},
		{"a merge only origin has, with a change of its own", own, merged, lacks(nearby)},
	} {
		g.git("update-ref", "refs/heads/agent/t", c.here)
		g.git("update-ref", "refs/remotes/origin/agent/t", c.there)
		if got, want := disagreement(task, g.repo), c.want(c.here, c.there); got != want {
			t.Errorf("%s: disagreement says\n%s\nwant\n%s", c.name, got, want)
		}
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
				t.Setenv("GIT_CONFIG_COUNT", "2") // drops TestMain's core.hooksPath, so hooks run
				post := filepath.Join(g.repo, ".git", "hooks", "post-checkout")
				os.Remove(post)
				if hook != "" {
					if err := os.WriteFile(post, []byte("#!/bin/sh\n"+hook+"\n"), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				if got := switchTo(g.repo, c.head, c.commit, c.args...); got != c.want {
					t.Errorf("with the post-checkout hook %q, switchTo = %v, want %v", hook, got, c.want)
				}
			}
		})
	}
}

// gitHook gives the task's repo the hook name (pre-push, say) running
// script, as a project's own hook would.
func (f testCrew) gitHook(t *testing.T, name, script string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_COUNT", "2") // drops TestMain's core.hooksPath, so hooks run
	if err := os.WriteFile(filepath.Join(f.repo, ".git", "hooks", name), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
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
	f.gitHook(t, "pre-push", `rm -- "$0"; exec git --git-dir="`+f.origin+`" update-ref refs/heads/`+testBranch+" "+theirs)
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
	f.gitHook(t, "pre-push", "echo 'pre-push: the build is broken' >&2; exit 1")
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

	f.gitHook(t, "pre-push", "exit 0")
	if err := f.restack(); err != nil {
		t.Fatalf("the next restack: %v", err)
	}
	if why := f.branches("p").restackReason(task, f.repo); why != "" || len(f.fakes.claude.Launches) != 0 {
		t.Errorf("after the next restack crew says %q, and started %d session(s); want it restacked, with none", why, len(f.fakes.claude.Launches))
	}
}

// A clean restack that pushed but can't write the task file says so, with
// what to record. After a squash merge, the base and its cut have to move
// together: once they're recorded, the task is on its base and nothing is due.
func TestACleanRestackThatCantRecordItsBaseSaysSo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes wherever it likes")
	}
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	onto, base := parentMoves[1].move(t, f)
	tasks := filepath.Dir(task.Path)
	t.Cleanup(func() { os.Chmod(tasks, 0o755) })
	f.gitHook(t, "pre-push", "/bin/chmod a-w "+tasks)

	err := f.restack()
	want := "pushed " + testTask + "'s restack onto " + cut(onto, 12) + ", but couldn't record its base ("
	record := "record it with crew set " + testTask + " base " + base + " and crew set " + testTask + " base_sha " + onto
	if err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), record) {
		t.Fatalf("restack that can't write the task file = %v, want it to say %q and end %q", err, want, record)
	}
	if there := (gitRepo{t, f.origin}).git("rev-parse", testBranch); !gitOK(f.origin, "merge-base", "--is-ancestor", onto, there) {
		t.Errorf("origin's branch is at %s, want the rebase onto %s pushed", there, cut(onto, 12))
	}
	if b, sha := task.Base(), task.Get("base_sha"); b != parentBranch || sha == onto {
		t.Errorf("the task's base is %s at %s, want both as they were", b, sha)
	}

	os.Chmod(tasks, 0o755)
	for _, kv := range [][]string{{"base", base}, {"base_sha", onto}} {
		if err := cmdSet(f.Crew, append([]string{testTask}, kv...)); err != nil {
			t.Fatalf("crew set %s: %v", kv[0], err)
		}
	}
	gitRepo{t, f.repo}.git("fetch", "-q", "origin")
	if idx := f.branches("p"); !idx.onBase(task, f.repo) {
		t.Errorf("once the base is recorded, the task isn't on %s", base)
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
	f.gitHook(t, "pre-push", "git rev-parse refs/heads/"+testBranch+" >"+seen)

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
	f.gitHook(t, "post-checkout", "exit 1")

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
// due, and crew makes it once GitHub takes it.
func TestARestackWhoseRetargetGitHubRefusesLeavesTheRetargetDue(t *testing.T) {
	f, task, body := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[1].move(t, f) // squash-merged into main
	f.fakes.gh.NoEdits = true

	if err := f.restack(); err != nil {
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
}

// A round that reaches the worker while a restack is cut short, with origin's
// branch moved, tells the worker its branch and origin's disagree.
func TestARoundWhileARestackIsCutShortSaysTheBranchesDisagree(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	theirs := originMovesOnPush(t, f)
	if err := f.restack(); err == nil {
		t.Fatal("restack pushed over a branch origin moved")
	}
	ours := gitRepo{t, f.repo}.git("rev-parse", testBranch)

	f.sendARound(t, task)
	want := "Your branch " + testBranch + " and origin's disagree: it's at " + cut(ours, 12) + " here and at " + cut(theirs, 12) + " on origin"
	if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
		t.Errorf("the round's prompt is\n%s\nwant it to say\n%s", prompt, want)
	}
	if here, there := (gitRepo{t, f.repo}).git("rev-parse", testBranch), (gitRepo{t, f.origin}).git("rev-parse", testBranch); here != ours || there != theirs {
		t.Errorf("the branch is at %s here and %s on origin, want %s and %s", here, there, ours, theirs)
	}
}

// Tick says crew restacked a task itself when the restack is done once its
// step is through, and that it sent the restack when a session has it to do.
func TestTickSaysWhoMadeARestack(t *testing.T) {
	for _, c := range []struct {
		name   string
		rebase bool // whether the step moves the branch onto the parent's tip
		news   string
	}{
		{"crew, itself", true, "restacked by crew (" + parentTask + " moved)"},
		{"a session", false, "restack sent to its worker (" + parentTask + " moved)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[0].move(t, f)
			gitRepo{t, f.repo}.git("fetch", "-q", "origin") // as crew sync does first
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			as, err := f.listAgents()
			if err != nil {
				t.Fatal(err)
			}
			steps := recordSteps(t)
			if c.rebase {
				stepDoes(t, "git -C "+f.repo+" update-ref refs/heads/"+testBranch+" refs/remotes/origin/"+parentBranch)
			}
			f.tickTask(p, f.branches("p"), task, as, false, &tickNews{c: f.Crew})

			if got, want := steps(), []string{"restack " + task.Path}; !slices.Equal(got, want) {
				t.Errorf("tick ran the steps %q, want %q", got, want)
			}
			news, _ := filepath.Glob(f.path("news", "*.log"))
			if len(news) != 1 || !strings.HasSuffix(strings.TrimSpace(contents(t, Doc{news[0]})), "\tp\t001-task: "+c.news) {
				t.Errorf("tick's news is in %q; want one line saying %q", news, c.news)
			}
		})
	}
}
