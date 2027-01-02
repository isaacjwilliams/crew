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

// allParentMoves adds to parentMoves a merge that leaves the parent's branch on
// origin, where git still finds the task's branch starting on it.
var allParentMoves = append(slices.Clone(parentMoves), parentMove{"a parent squash-merged whose branch origin keeps", func(t *testing.T, f testCrew) (string, string) {
	f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
	if err := f.parent().SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
	return gitRepo{t, f.origin}.git("rev-parse", "main"), "main"
}})

// conflictingParent gives the parent a commit that changes page.go, which the
// task's own work adds too, so the task's rebase stops on it.
func conflictingParent(t *testing.T, f testCrew) {
	f.pushFromElsewhere(t, parentBranch, "page.go", "package a // the parent pages its own way\n")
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

// A base the task was given since crew was stopped stays: only base_sha moves, to where
// the task's commits start now.
func TestAStoppedRestackKeepsABaseSetSince(t *testing.T) {
	task := stackTask(t, t.TempDir(), testTask, "branch: "+testBranch, "base: release", "base_sha: aaa")
	rs := &Restack{Reason: "it merged", Branch: testBranch, Base: parentBranch, Onto: "bbb", NewBase: "main"}
	if err := rs.recordSettled(task); err != nil {
		t.Fatal(err)
	}
	if base, sha := task.Base(), task.Get("base_sha"); base != "release" || sha != "bbb" {
		t.Errorf("base %s, base_sha %s; want release and bbb", base, sha)
	}
	if says := "restack (it merged): crew was stopped once it had rebased the branch onto main at bbb"; !strings.Contains(contents(t, task.Doc), says) {
		t.Errorf("the Log doesn't say %q", says)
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

// another is a second crew command's Crew, on the same home and fakes.
func (f testCrew) another() *Crew {
	return &Crew{Home: f.Home, Settings: f.Settings, Host: f.Host, tools: f.tools}
}

// tick runs crew tick as it runs, but with the command of each step that has a
// process of its own run in this one (runStep), on a Crew of its own, so it takes
// the ledger lock as a crew process would. It gives back what those steps said when
// they failed.
func (f testCrew) tick(t *testing.T) string {
	t.Helper()
	failed, err := f.tickEnded(t)
	if err != nil {
		t.Fatalf("tick: %v", err)
	}
	return failed
}

// tickEnded is tick for a tick that may fail: it gives back what those steps
// said when they failed, and the tick's own error. As with a crew process, a
// step's stdout is thrown away, and its stderr goes where the tick asked.
func (f testCrew) tickEnded(t *testing.T) (string, error) {
	t.Helper()
	f.fakes.gh.Login = "me"
	var failed strings.Builder
	was := runStep
	t.Cleanup(func() { runStep = was })
	runStep = func(errs io.Writer, args ...string) int {
		f.fakes.steps = append(f.fakes.steps, strings.Join(args, " "))
		said := watchStreams(t)
		step := f.another()
		err := commands[args[0]](step, args[1:])
		step.unlock()
		code := exitCode(err)
		_, stderr := said()
		fmt.Fprint(cmp.Or[io.Writer](errs, os.Stderr), stderr)
		if err != nil && err.Error() != "" {
			fmt.Fprintf(&failed, "crew %s: %v\n", strings.Join(args, " "), err)
		}
		return code
	}
	err := cmdTick(f.Crew, []string{"--project", "p"})
	f.unlock()
	return failed.String(), err
}

// The points a restack can be stopped at, made by hand, for tests that
// start from a stopped restack and don't check how crew gets there: tests of the
// stops themselves use baseCheckStops, which stop crew's own. Each leaves the
// worktree as crew would have left it, with the restack recorded and not ended,
// and gives back the commit its rebase made, or "" when git was still making it.
//
// A driver pushes its rebase only once the restack has ended. So in the stops where
// origin has the rebase, someone else has pushed it.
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
	{"once the rebase was made, with no branch on it", func(t *testing.T, wt gitRepo, onto, cut string) string {
		wt.git("switch", "-q", "--detach")
		wt.git("rebase", "-q", "--onto", onto, cut)
		return wt.git("rev-parse", "HEAD")
	}},
	{"with the rebase on origin's branch alone", func(t *testing.T, wt gitRepo, onto, cut string) string {
		wt.git("switch", "-q", "--detach")
		wt.git("rebase", "-q", "--onto", onto, cut)
		wt.git("push", "-q", "--force", "origin", "HEAD:"+testBranch)
		return wt.git("rev-parse", "HEAD")
	}},
	{"with the rebase on both branches, before the base was recorded", func(t *testing.T, wt gitRepo, onto, cut string) string {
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
	gitRepo{t, f.repo}.git("fetch", "-q", "origin")
	reason = f.branches("p").restackReason(task, f.repo)
	wt := gitRepo{t, f.worktree()}
	cut := task.Get("base_sha")
	r := newRecord(byCrewDrive, recordsAfter(t, task, 0))
	r.Payload = &Restack{Reason: reason, Branch: testBranch, From: wt.git("rev-parse", "HEAD"), Base: task.Base(), Cut: cut, Onto: onto, NewBase: base}
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
	if rebased := stop(t, wt, onto, cut); rebased != "" {
		made := newRecord(byCrewDrive, recordsAfter(t, task, 0))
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

// takeRebase keeps the rebase that a stopped restack made, here or on origin,
// and never takes a commit off the branch here. Each case is where the restack
// was stopped, and what happened to the branch here since.
func TestTakeRebase(t *testing.T) {
	const goneOn = "Origin has its rebase, or part of it, and " + testBranch + " here may hold changes that origin's doesn't"
	since := func(wt gitRepo, tip string) { // the branch here goes on from tip
		wt.git("switch", "-q", "-C", testBranch, tip)
		wt.commit("since", "since.go", "package a // since\n")
	}
	for name, c := range map[string]struct {
		stop     int                                     // of restackStops
		before   func(wt gitRepo)                        // what's done before the restack
		then     func(wt gitRepo, from, onOrigin string) // from: origin's tip before the restack
		from     string                                  // whose tip the branch is left at: "here" or "origin"
		rebased  bool
		refusing string // what takeRebase says when it can't settle it
	}{
		"stopped during the rebase":       {stop: 0, from: "here"},
		"stopped before the branch moved": {stop: 1, from: "here"},
		"on origin's branch alone":        {stop: 2, from: "origin", rebased: true},
		"on both branches":                {stop: 3, from: "here", rebased: true},
		"on the branch here alone": {stop: 1, from: "here", rebased: true, then: func(wt gitRepo, _, _ string) {
			wt.git("switch", "-q", "-C", testBranch)
		}},
		"the rebase went on here": {stop: 3, from: "here", rebased: true, then: func(wt gitRepo, _, onOrigin string) {
			since(wt, onOrigin)
		}},
		"the rebase went on, on origin": {stop: 3, from: "origin", rebased: true, then: func(wt gitRepo, _, onOrigin string) {
			since(wt, onOrigin)
			wt.git("push", "-q", "origin", testBranch)
			wt.git("reset", "-q", "--hard", onOrigin)
		}},
		"the old branch went on here": {stop: 2, refusing: goneOn, then: func(wt gitRepo, from, _ string) {
			since(wt, from)
		}},
		"the old branch here was renamed, and went on": {stop: 2, from: "origin", rebased: true, then: func(wt gitRepo, _, _ string) {
			wt.git("switch", "-q", testBranch)
			wt.git("branch", "-m", "renamed")
			wt.commit("since", "since.go", "package a // since\n")
		}},
		"the branch here was started over": {stop: 2, refusing: goneOn, then: func(wt gitRepo, _, _ string) {
			wt.git("switch", "-q", "--orphan", "over")
			wt.commit("over", "over.go", "package a // over\n")
			wt.git("branch", "-M", testBranch)
		}},
		"an older clone": {stop: 2, from: "origin", rebased: true, then: func(wt gitRepo, from, _ string) {
			wt.git("switch", "-q", "-C", testBranch, from+"~1")
			forget(wt, from)
		}},
		"an older clone, on an older copy of its base's work": {stop: 2, from: "origin", rebased: true, then: func(wt gitRepo, from, _ string) {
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
		"an older clone, where the rebase went on": {stop: 3, from: "here", rebased: true, then: func(wt gitRepo, from, onOrigin string) {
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
			tipHere := func() string {
				tip, _ := git(wt.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+testBranch)
				return tip
			}
			want, head := tipHere(), wt.git("rev-parse", "HEAD")

			stopped, _ := openRestack(recordsAfter(t, task, 0))
			rebased, err := takeRebase(task, wt.repo, stopped)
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
			if err != nil || rebased != wantRebased {
				t.Errorf("takeRebase = %q, %v; want %q", rebased, err, wantRebased)
			}
			if on, at := wt.git("symbolic-ref", "--short", "HEAD"), wt.git("rev-parse", "HEAD"); on != testBranch || at != want {
				t.Errorf("the worktree is on %s at %s, want %s at %s", on, at, testBranch, want)
			}
		})
	}
}

// origin's branch can take the place of the branch here only when it holds every change
// made here since the two last shared a commit, judged by trees. A rebase onto a change
// next to the branch's lines still holds its work. So does a rebase of a commit and a
// later one that rewrote its line. A merge of the base, a merge's own change and a revert
// each count as a change, even when the rebase took the change the revert undid.
func TestReplacesOnlyWhatHoldsEveryChange(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	g := gitRepo{t, f.worktree()}
	start := g.commit("start", "shared", "1\n2\n3\n4\n5\n6\n7\n")
	own := g.commit("own work", "shared", "1\n2\n3\n4\nfive\n6\n7\n")
	more := g.commit("more own work", "more", "more\n")
	g.git("checkout", "-q", "--detach", own)
	reverted := g.commit("revert own work", "shared", "1\n2\n3\n4\n5\n6\n7\n")
	g.git("checkout", "-q", "--detach", start)
	nearby := g.commit("main changes a line near the branch's", "shared", "1\n2\nthree\n4\n5\n6\n7\n")
	g.git("cherry-pick", own)
	rebased := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "--detach", own)
	rewritten := g.commit("rewrite own work", "shared", "1\n2\n3\n4\nFIVE\n6\n7\n")
	g.git("checkout", "-q", "--detach", nearby)
	g.git("cherry-pick", own, rewritten)
	rebasedBoth := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "--detach", own)
	g.git("merge", "-q", "--no-edit", nearby)
	updated := g.git("rev-parse", "HEAD")
	merged := g.amend("merge", "a change of the merge's own\n")

	for _, c := range []struct {
		name, there, here string
		want              bool
	}{
		{"no branch here", own, "", true},
		{"a commit only origin has", more, own, true},
		{"a rebase onto a change next to the branch's", rebased, own, true},
		{"a rebase of a commit and one that rewrites its line", rebasedBoth, rewritten, true},
		{"a commit only here", own, more, false},
		{"a revert here", own, reverted, false},
		{"a revert here, and a rebase on origin of the change it undid", rebased, reverted, false},
		{"the base merged in here", own, updated, false},
		{"a merge here, with a change of its own", own, merged, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := replaces(g.repo, c.there, c.here); got != c.want {
				t.Errorf("replaces = %v, want %v", got, c.want)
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
	rebased, err := takeRebase(task, wt.repo, stopped)
	if rebased != "" || err != nil {
		t.Errorf("takeRebase = %q, %v; want no rebase", rebased, err)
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
	_, err := takeRebase(task, wt.repo, stopped)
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
	if rebased, err := takeRebase(task, wt.repo, stopped); rebased != wt.git("rev-parse", testBranch) || err != nil {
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
		stop    int // of restackStops
		onto    []string
		then    func(wt gitRepo, onOrigin string)
		rebased bool // takeRebase finds the rebase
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
			if rebased, err := takeRebase(task, wt.repo, stopped); (rebased != "") != c.rebased || err != nil {
				t.Errorf("takeRebase = %q, %v; want a rebase found: %v", rebased, err, c.rebased)
			}
			if on, at := wt.git("symbolic-ref", "--short", "HEAD"), wt.git("rev-parse", "HEAD"); on != "renamed" || at != tip {
				t.Errorf("the worktree is on %s at %s, want it on renamed at %s", on, at, tip)
			}
		})
	}
}
