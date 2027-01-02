package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// mergingBase is a task handed over before, with evidence recorded on its own
// work, that has come to MergingBase. A file on origin's main, base.go, has been
// added since crew last fetched it. It gives back the task's worktree too.
func mergingBase(t *testing.T) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.pushFromElsewhere(t, "main", "base.go", "package a // the base's\n")
	f.enter(t, task, worker.MergingBase{})
	return f, task, gitRepo{t, f.worktree()}
}

// originsMain is the commit origin's main is at.
func (f testCrew) originsMain(t *testing.T) string {
	return gitRepo{t, f.origin}.git("rev-parse", "main")
}

// wantMerged checks that the branch here and origin's are one commit, which
// holds origin's main and the commits before had, with `merges` merge commits
// more, and that the task was handed over, as it is only while its evidence is
// current.
func (f testCrew) wantMerged(t *testing.T, task Task, before string, merges string) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	here := wt.git("rev-parse", "refs/heads/"+testBranch)
	if f.originsBranch(t) != here {
		t.Errorf("origin's branch is at %s, want it at %s, as here", f.originsBranch(t), here)
	}
	for what, commit := range map[string]string{"the base's tip": f.originsMain(t), "the task's own commits": before} {
		if !gitOK(wt.repo, "merge-base", "--is-ancestor", commit, here) {
			t.Errorf("the branch lacks %s, %s", what, commit)
		}
	}
	if got := wt.git("show", here+":base.go"); got != "package a // the base's" {
		t.Errorf("the branch's base.go holds %q, want the base's", got)
	}
	if n := wt.git("rev-list", "--merges", "--count", before+".."+here); n != merges {
		t.Errorf("the branch gained %s merge commits, want %s", n, merges)
	}
	if at := lastStep(t, task); at != "with-user" {
		t.Errorf("the task is at %s, want it handed over; drive.log holds\n%s", at, f.driveLog(t))
	}
	wantOneMove(t, task, "Clean")
}

// updateBranch merges main into the task's branch on origin, as GitHub's
// "Update branch" does.
func (f testCrew) updateBranch(t *testing.T) {
	t.Helper()
	g := gitRepo{t, filepath.Join(t.TempDir(), "github")}
	runIn(t, f.origin, "git", "clone", "-q", "-b", testBranch, f.origin, g.repo)
	g.git("merge", "-q", "--no-edit", "origin/main")
	g.git("push", "-q", "origin", "HEAD:"+testBranch)
}

// A base that merges cleanly reaches origin in one merge commit, and the task
// is handed over with the evidence it had.
func TestMergingBasePushesACleanMerge(t *testing.T) {
	for name, c := range map[string]struct {
		ready  func(t *testing.T, f testCrew, wt gitRepo)
		merges string
	}{
		"a base that moved since the last fetch": {func(*testing.T, testCrew, gitRepo) {}, "1"},
		"a base the branch holds already": {func(t *testing.T, f testCrew, wt gitRepo) {
			wt.git("fetch", "-q", "origin")
			wt.git("merge", "-q", "--no-edit", "origin/main")
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
		}, "0"},
		"a branch updated on GitHub": {func(t *testing.T, f testCrew, _ gitRepo) { f.updateBranch(t) }, "1"},
		"a branch updated on GitHub before the base moved again": {func(t *testing.T, f testCrew, _ gitRepo) {
			f.updateBranch(t)
			f.pushFromElsewhere(t, "main", "base2.go", "package a // the base's second\n")
		}, "2"},
		"uncommitted changes out of its way": {func(t *testing.T, _ testCrew, wt gitRepo) {
			for file, text := range map[string]string{"a.go": "package a // half done\n", "notes.txt": "to do\n"} {
				if err := os.WriteFile(filepath.Join(wt.repo, file), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}, "1"},
		"staged changes out of its way": {func(_ *testing.T, _ testCrew, wt gitRepo) {
			wt.write("a.go", "package a // half done\n")
		}, "1"},
		"a hook that fails once the branch has moved": {func(t *testing.T, f testCrew, _ gitRepo) {
			gitHook(t, f.repo, "post-merge", "exit 1")
		}, "1"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := mergingBase(t)
			c.ready(t, f, wt)
			before := wt.git("rev-parse", "HEAD")
			uncommitted := wt.git("status", "--porcelain") + wt.git("diff")
			f.driveOn(t, task)
			f.wantMerged(t, task, before, c.merges)
			if after := wt.git("status", "--porcelain") + wt.git("diff"); after != uncommitted {
				t.Errorf("the worktree's uncommitted changes are\n%s\nwant\n%s", after, uncommitted)
			}
		})
	}
}

// What git can't merge on its own goes to a call, which is told why. crew
// publishes nothing, and leaves the branch and the worktree as they were.
func TestMergingBaseSendsAMergeItCantMakeToACall(t *testing.T) {
	t.Parallel()
	const cant = "crew couldn't bring the branch up to date with origin/main: "
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew, wt gitRepo)
		why   []string // what the call is told
	}{
		"a conflict": {func(t *testing.T, f testCrew, _ gitRepo) {
			f.pushFromElsewhere(t, "main", "a.go", "package a // the base pages its own way\n")
		}, []string{cant + "the merge of origin/main conflicts in a.go"}},
		"uncommitted changes in the base's way": {func(t *testing.T, _ testCrew, wt gitRepo) {
			wt.write("base.go", "package a // half done\n")
			wt.git("reset", "-q")
		}, []string{cant + "git stopped the merge of origin/main: ", "would be overwritten by merge", "base.go"}},
		"uncommitted changes in the way of origin's own commits": {func(t *testing.T, f testCrew, wt gitRepo) {
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n")
			wt.write("theirs.go", "package a // half done\n")
			wt.git("reset", "-q")
		}, []string{cant + "git stopped the merge of origin/" + testBranch + ": ", "would be overwritten by merge", "theirs.go"}},
		"a worktree off its branch": {func(_ *testing.T, _ testCrew, wt gitRepo) {
			wt.git("switch", "-q", "--detach")
		}, []string{cant + "the worktree isn't on the task's branch, " + testBranch}},
		"a merge left half-made": {func(_ *testing.T, _ testCrew, wt gitRepo) {
			wt.git("fetch", "-q", "origin")
			wt.git("merge", "-q", "--no-commit", "origin/main")
		}, []string{cant + "the worktree holds a merge that was never finished"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := mergingBase(t)
			c.ready(t, f, wt)
			before := f.branchState(t)
			if to := f.driveOn(t, task); to != "resolving" {
				t.Fatalf("the driver came to the work of %q, want resolving's call", to)
			}
			f.wantUntouched(t, task, before)
			if at := f.resolving(t, task); at.Then != worker.BaseChecked(worker.GatheringEvidence{}) {
				t.Errorf("the task is at %+v, want the evidence gathered next", at)
			}
			at, _ := newest(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
			for _, want := range c.why {
				if told := at.Stepped().Why; !strings.Contains(told, want) {
					t.Errorf("the call is told\n%s\nwant %q in it", told, want)
				}
			}
		})
	}
}

// wantWaits drives the task, and checks that it is left at MergingBase, waiting on
// what on names, for why, with nothing written in the ledger.
func (f testCrew) wantWaits(t *testing.T, task Task, on, why string) {
	t.Helper()
	before := ledgerFiles(t, task)
	f.driveOn(t, task)
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("the ledger holds\n%s\nwant it as it was\n%s", after, before)
	}
	if want := "merging-base waits on " + on + ": "; !strings.Contains(f.driveLog(t), want) || !strings.Contains(f.driveLog(t), why) {
		t.Errorf("drive.log holds\n%s\nwant %q and %q in it", f.driveLog(t), want, why)
	}
}

// A branch that has diverged from origin's waits for a person: crew merges
// nothing into it, and pushes nothing over origin's.
func TestMergingBaseLeavesADivergedBranch(t *testing.T) {
	f, task, wt := mergingBase(t)
	wt.commit("ours", "ours.go", "package a // ours\n")
	f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n")
	before := f.branchState(t)
	f.wantWaits(t, task, "a person", "a commit the branch here never held")
	f.wantUntouched(t, task, before)
}

// With origin out of reach nothing merges, and the next driver that reaches it
// makes the move.
func TestMergingBaseWaitsForTheBase(t *testing.T) {
	t.Parallel()
	f, task, wt := mergingBase(t)
	own := wt.git("rev-parse", "HEAD")
	before := f.branchState(t)
	comeBack := f.goAway(t)
	f.wantWaits(t, task, "origin", "does not appear to be a git repository")
	f.wantUntouched(t, task, before)
	comeBack()
	f.driveOn(t, task)
	f.wantMerged(t, task, own, "1")
}

// A merge whose push origin refuses isn't on the branch here either, so no later
// driver can publish it once the task has another base.
func TestMergingBaseDropsAMergeItCantPush(t *testing.T) {
	t.Parallel()
	f, task, wt := mergingBase(t)
	own := wt.git("rev-parse", "HEAD")
	before := f.branchState(t)
	accept := f.refusePushes(t)
	f.wantWaits(t, task, "origin", "pushes are paused")
	f.wantUntouched(t, task, before)
	accept()
	wt.git("push", "-q", "origin", own+":refs/heads/release")
	f.pushFromElsewhere(t, "release", "release.go", "package a // the release's\n")
	f.set(t, task, "base", "release")
	f.driveOn(t, task)
	wantOneMove(t, task, "Clean")
	f.wantPublished(t, "release.go", true)
	f.wantPublished(t, "base.go", false)
}

// A commit made here while crew pushes its merge leaves the two for a person to
// bring together. Each run says whose merge origin has: crew's own.
func TestMergingBaseWaitsOnACommitMadeDuringItsPush(t *testing.T) {
	f, task, wt := mergingBase(t)
	whilePushing(t, f, `git commit -q --allow-empty -m "Made meanwhile"`)
	for range 2 {
		f.wantWaits(t, task, "a person", "origin's "+testBranch+" has crew's own merge, ")
	}
	if log := f.driveLog(t); strings.Contains(log, "someone else") {
		t.Errorf("drive.log blames someone else for crew's merge:\n%s", log)
	}
	if made := wt.git("log", "-1", "--format=%s"); made != "Made meanwhile" {
		t.Errorf("the branch here is at %q, want the commit made meanwhile", made)
	}
}

// A call told of a blocker is also told to bring origin's commits in first, but
// only while origin's branch is ahead: merging the base alone would then make
// the two diverge.
func TestMergingBaseTellsACallWhenOriginIsAhead(t *testing.T) {
	inTheWay := func(t *testing.T, f testCrew) {
		if err := os.WriteFile(filepath.Join(f.worktree(), "base.go"), []byte("half done\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mergedHereToo := func(wt gitRepo) {
		wt.git("fetch", "-q", "origin")
		wt.git("merge", "-q", "--no-edit", "origin/main")
		wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	}
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew, wt gitRepo)
		ahead bool
	}{
		"a file in the way of the merge crew just pushed": {func(t *testing.T, f testCrew, _ gitRepo) {
			whilePushing(t, f, "echo half done >base.go")
		}, true},
		"a file in the way of an earlier merge, and the base has moved since": {func(t *testing.T, f testCrew, _ gitRepo) {
			f.updateBranch(t)
			f.pushFromElsewhere(t, "main", "more.go", "package a // more\n")
			inTheWay(t, f)
		}, true},
		"a worktree off a branch that's level with origin's": {func(_ *testing.T, _ testCrew, wt gitRepo) {
			mergedHereToo(wt)
			wt.git("switch", "-q", "--detach")
		}, false},
		"a branch rewritten here without the merge origin has": {func(t *testing.T, f testCrew, wt gitRepo) {
			mergedHereToo(wt)
			wt.git("reset", "-q", "--hard", "HEAD~1")
			wt.commit("Ours", "base.go", "package a // ours\n")
			f.refusePushes(t)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := mergingBase(t)
			c.ready(t, f, wt)
			if to := f.driveOn(t, task); to != "resolving" {
				t.Fatalf("the driver came to the work of %q, want resolving's call; drive.log holds\n%s", to, f.driveLog(t))
			}
			at, _ := newest(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
			told := at.Stepped().Why
			if got := strings.Contains(told, "origin/"+testBranch+" is ahead of the branch here"); got != c.ahead {
				t.Errorf("the call is told origin's branch is ahead: %v, want %v; it's told\n%s", got, c.ahead, told)
			}
		})
	}
}

// whilePushing has a line of shell run in the task's worktree, once, while crew
// pushes.
func whilePushing(t *testing.T, f testCrew, line string) {
	t.Helper()
	ran := filepath.Join(t.TempDir(), "ran")
	gitHook(t, f.repo, "pre-push", `[ -e "`+ran+`" ] && exit 0
: >"`+ran+`"
unset GIT_DIR
cd "`+f.worktree()+`" && `+line+` >&2`)
}

// wantPublished checks whether origin's copy of the task's branch holds a file.
func (f testCrew) wantPublished(t *testing.T, file string, want bool) {
	t.Helper()
	files := strings.Fields(gitRepo{t, f.origin}.git("ls-tree", "-r", "--name-only", testBranch))
	if got := slices.Contains(files, file); got != want {
		t.Errorf("origin's branch holds %s: %v, want %v; it holds %v", file, got, want, files)
	}
}

// A driver stopped just before the step's move is written, or before it's
// committed, leaves the next one to end where it would have.
func TestMergingBaseStoppedBeforeItsMovesCommit(t *testing.T) {
	for name, landed := range map[string]bool{"before the move is written": false, "before it's committed": true} {
		t.Run("a clean merge, "+name, func(t *testing.T) {
			f, task, wt := mergingBase(t)
			own := wt.git("rev-parse", "HEAD")
			f.killAt(t, `"Clean"`, landed).drive(task)
			pushed := f.originsBranch(t)
			pushes := countPushes(t, f)
			f.driveOn(t, task)
			f.wantMerged(t, task, own, "1")
			if f.originsBranch(t) != pushed || pushes() != 0 {
				t.Errorf("the next driver pushed %d time(s), and left origin's branch at %s, want it at %s with no push", pushes(), f.originsBranch(t), pushed)
			}
		})
		t.Run("a conflict, "+name, func(t *testing.T) {
			f, task, _ := mergingBase(t)
			f.pushFromElsewhere(t, "main", "a.go", "package a // the base pages its own way\n")
			before := f.branchState(t)
			f.killAt(t, `"Conflicted"`, landed).drive(task)
			if to := f.driveOn(t, task); to != "resolving" {
				t.Errorf("the driver came to the work of %q, want resolving's call", to)
			}
			f.wantUntouched(t, task, before)
			wantOneMove(t, task, moveConflicted)
		})
	}
}

// A restack that crew was stopped in once origin had its rebase is settled
// before the merge: until then, the branch here seems to have diverged.
func TestMergingBaseSettlesARestackFirst(t *testing.T) {
	t.Parallel()
	f, task := baseCheckedTask(t, true)
	squashMerged, onceOriginHadIt := parentMoves[1], restackStops[2]
	onto, base := squashMerged.move(t, f)
	f.stoppedRestack(t, task, onto, base, onceOriginHadIt.stop)
	old := task.Get("base_sha")
	f.enter(t, task, worker.MergingBase{})
	if to := f.driveOn(t, task); to != "handing-over" {
		t.Fatalf("the driver came to the work of %q, want handing-over; drive.log holds\n%s", to, f.driveLog(t))
	}
	const rebases = 1 // the one crew was stopped in
	f.wantOn(t, task, onto, base, old, rebases)
}

// A driver stopped while git moved the branch here to a merge origin has can
// leave the merge's changes in the worktree, staged, with the branch where it
// was. The next one moves it.
func TestMergingBaseFinishesAMoveGitWasStoppedIn(t *testing.T) {
	t.Parallel()
	f, task, wt := mergingBase(t)
	own := wt.git("rev-parse", "HEAD")
	f.updateBranch(t)
	wt.git("fetch", "-q", "origin")
	wt.git("read-tree", "-m", "-u", "HEAD", "origin/"+testBranch) // staged, with the branch where it was
	f.driveOn(t, task)
	f.wantMerged(t, task, own, "1")
	if left := wt.git("status", "--porcelain"); left != "" {
		t.Errorf("the worktree holds uncommitted changes:\n%s", left)
	}
}

// What stops the merge commit from being made at all, and isn't a conflict, is
// nothing a call on the branch can settle: the step fails, and says why.
func TestMergingBaseFailsWhenItCantCommit(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew, task Task, wt gitRepo)
		why   string
	}{
		"a base origin doesn't have": {func(t *testing.T, f testCrew, task Task, _ gitRepo) {
			f.set(t, task, "base", "release")
		}, "origin/release doesn't exist"},
		"a commit the user's config says to sign, with nothing to sign it": {func(_ *testing.T, _ testCrew, _ Task, wt gitRepo) {
			wt.git("config", "commit.gpgSign", "true")
			wt.git("config", "gpg.program", "false")
		}, "gpg failed to sign"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := mergingBase(t)
			c.ready(t, f, task, wt)
			before := f.branchState(t)
			if err := f.driveWith(task, watched(t)); err == nil || !strings.Contains(err.Error(), c.why) {
				t.Errorf("the driver says %v, want %q in it", err, c.why)
			}
			if at := lastStep(t, task); at != "merging-base" {
				t.Errorf("the task is at %s, want it left at merging-base", at)
			}
			f.wantUntouched(t, task, before)
		})
	}
}

// A commit someone makes on the branch while crew makes the merge stays on it:
// crew starts over, and merges with that commit.
func TestMergingBaseKeepsACommitMadeMeanwhile(t *testing.T) {
	t.Parallel()
	f, task, wt := mergingBase(t)
	own := wt.git("rev-parse", "HEAD")
	whileSigning(t, wt, `-c commit.gpgSign=false commit -q --allow-empty -m "Made meanwhile"`)
	f.driveOn(t, task)
	f.wantMerged(t, task, own, "1")
	if log := wt.git("log", "--format=%s", own+"..HEAD"); !strings.Contains(log, "Made meanwhile") {
		t.Errorf("the branch gained\n%s\nwant the commit made meanwhile in it", log)
	}
}

// whileSigning has git run a git command in the worktree, once, while crew makes
// its merge commit: git calls the program that signs it.
func whileSigning(t *testing.T, wt gitRepo, command string) {
	t.Helper()
	dir := t.TempDir()
	signer := filepath.Join(dir, "gpg")
	script := `#!/bin/sh
if [ ! -e "` + dir + `/ran" ]; then
	: >"` + dir + `/ran"
	git -C "` + wt.repo + `" ` + command + ` >&2 || exit 1
fi
/bin/cat >/dev/null
echo "[GNUPG:] SIG_CREATED " >&2
echo signature
`
	if err := os.WriteFile(signer, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	wt.git("config", "commit.gpgSign", "true")
	wt.git("config", "gpg.program", signer)
}

// mergeOf gives the commit crew can publish, or why it can't be, and leaves the
// branch and the worktree as they were.
func TestMergeOf(t *testing.T) {
	t.Parallel()
	onto := func(t *testing.T, wt gitRepo) { wt.git("merge", "-q", "--no-edit", "origin/main") }
	for name, c := range map[string]struct {
		ready   func(t *testing.T, wt gitRepo) // before crew reads where the branch is
		then    func(t *testing.T, wt gitRepo) // after
		merged  string                         // how the commit relates to the branch's
		blocker string
		err     error
	}{
		"a base with commits of its own": {merged: "a merge"},
		"a base the branch holds":        {ready: onto, merged: "the branch's"},
		"a base that holds the branch": {ready: func(t *testing.T, wt gitRepo) {
			wt.git("reset", "-q", "--hard", "origin/main~1")
		}, merged: "the base's"},
		"a staged file in the way": {ready: func(t *testing.T, wt gitRepo) {
			wt.write("base.go", "package a // half done\n")
		}, blocker: "git stopped the merge of origin/main: "},
		"a commit made meanwhile": {then: func(t *testing.T, wt gitRepo) {
			wt.commit("Meanwhile", "ours.go", "package a // ours\n")
		}, err: errBranchMoved},
		"another branch checked out meanwhile": {then: func(t *testing.T, wt gitRepo) {
			wt.git("switch", "-q", "-c", "side")
		}, err: errBranchMoved},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, wt := mergingBase(t)
			wt.git("fetch", "-q", "origin")
			if c.ready != nil {
				c.ready(t, wt)
			}
			ours, base := wt.git("rev-parse", "HEAD"), wt.git("rev-parse", "origin/main")
			if c.then != nil {
				c.then(t, wt)
			}
			before := f.branchState(t)
			merged, blocker, err := mergeOf(wt.repo, testBranch, ours, "origin/main", base)
			if after := f.branchState(t); after != before {
				t.Errorf("mergeOf left the branch and the worktree at\n%s\nwant them as they were\n%s", after, before)
			}
			if err != c.err || !strings.HasPrefix(blocker, c.blocker) || (blocker == "") != (c.blocker == "") {
				t.Errorf("mergeOf's blocker is %q and its error %v, want %q and %v", blocker, err, c.blocker, c.err)
			}
			kind := ""
			switch {
			case merged == ours:
				kind = "the branch's"
			case merged == base:
				kind = "the base's"
			case merged != "" && wt.git("log", "-1", "--format=%P", merged) == ours+" "+base:
				kind = "a merge"
			}
			if kind != c.merged {
				t.Errorf("mergeOf gave the commit %q, %q; want %q", merged, kind, c.merged)
			}
		})
	}
}

// A file that was touched but holds what it did isn't in the merge's way. Nothing
// here may run git status or git diff first: both would refresh the index.
func TestMergeOfTakesATouchedFileAsUnchanged(t *testing.T) {
	_, _, wt := mergingBase(t)
	wt.git("fetch", "-q", "origin")
	wt.git("reset", "-q", "--hard", "origin/main")
	ours := wt.commit("Ours", "ours.go", "package a // ours\n")
	wt.git("update-ref", "refs/remotes/origin/main", wt.git("commit-tree", "-p", "origin/main", "-m", "Drop base.go", "origin/main~1^{tree}"))
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(filepath.Join(wt.repo, "base.go"), old, old); err != nil {
		t.Fatal(err)
	}
	if merged, blocker, err := mergeOf(wt.repo, testBranch, ours, "origin/main", wt.git("rev-parse", "origin/main")); merged == "" || blocker != "" || err != nil {
		t.Errorf("mergeOf = %q, %q, %v; want a merge", merged, blocker, err)
	}
}

// A file in the way stops the move, and what stopped it names origin's copy of
// the branch, whose commits those are.
func TestMoveToMergeSaysWhatIsInTheWay(t *testing.T) {
	f, _, wt := mergingBase(t)
	f.updateBranch(t)
	wt.git("fetch", "-q", "origin")
	wt.write("base.go", "package a // half done\n")
	before := f.branchState(t)
	blocker, err := moveToMerge(wt.repo, testBranch, f.originsBranch(t))
	if want := "git stopped the merge of origin/" + testBranch + ": "; err != nil || !strings.HasPrefix(blocker, want) || !strings.Contains(blocker, "base.go") {
		t.Errorf("moveToMerge = %q, %v; want %q and the file in the way", blocker, err, want)
	}
	if after := f.branchState(t); after != before {
		t.Errorf("the branch and the worktree are at\n%s\nwant them as they were\n%s", after, before)
	}
}

// Another branch someone checked out while crew pushed isn't moved to the merge.
func TestMoveToMergeLeavesAnotherBranchAlone(t *testing.T) {
	_, _, wt := mergingBase(t)
	wt.git("fetch", "-q", "origin")
	wt.git("switch", "-q", "-c", "side")
	at := wt.git("rev-parse", "HEAD")
	merged := wt.git("commit-tree", "-p", at, "-p", "origin/main", "-m", "Merge", "origin/main^{tree}")
	if blocker, err := moveToMerge(wt.repo, testBranch, merged); blocker != "" || err != errBranchMoved {
		t.Errorf("moveToMerge = %q, %v; want %v", blocker, err, errBranchMoved)
	}
	if now := wt.git("rev-parse", "side"); now != at {
		t.Errorf("side moved from %s to %s", at, now)
	}
}

// A merge that conflicts makes no commit, and says where: the files, or what git
// said when it names none.
func TestMergeCommitSaysWhereItConflicts(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew, wt gitRepo)
		where string
	}{
		"in two files": {func(t *testing.T, f testCrew, wt gitRepo) {
			wt.commit("Ours", "base.go", "package a // ours\n")
			f.pushFromElsewhere(t, "main", "a.go", "package a // the base pages its own way\n")
		}, "in a.go, base.go"},
		"in no one file": {splitDirectory, "in no one file: CONFLICT (directory rename split)"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, wt := mergingBase(t)
			c.ready(t, f, wt)
			wt.git("fetch", "-q", "origin")
			commit, conflict, err := mergeCommit(wt.repo, "HEAD", "origin/main", "Merge")
			if commit != "" || err != nil || !strings.HasPrefix(conflict, c.where) {
				t.Errorf("mergeCommit = %q, %q, %v; want no commit, and a conflict %s", commit, conflict, err, c.where)
			}
		})
	}
}

// splitDirectory gives the branch a new file in a directory whose others the
// base moves to two places, half to each, so git can't tell where the new one
// belongs. git names no file in that conflict.
func splitDirectory(t *testing.T, f testCrew, wt gitRepo) {
	t.Helper()
	g := gitRepo{t, filepath.Join(t.TempDir(), "elsewhere")}
	runIn(t, f.origin, "git", "clone", "-q", "-b", "main", f.origin, g.repo)
	for _, dir := range []string{"old", "left", "right"} {
		if err := os.Mkdir(filepath.Join(g.repo, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"1", "2", "3", "4"} {
		g.write("old/"+name, strings.Repeat(name+"\n", 20))
	}
	g.git("commit", "-q", "-m", "A directory")
	g.git("push", "-q", "origin", "main")

	wt.git("fetch", "-q", "origin")
	wt.git("merge", "-q", "--no-edit", "origin/main")
	wt.commit("A file in the directory", "old/new", "new\n")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)

	g.git("mv", "old/1", "old/2", "left")
	g.git("mv", "old/3", "old/4", "right")
	g.git("commit", "-q", "-m", "Split the directory")
	g.git("push", "-q", "origin", "main")
}

// A task given another base while crew merges, which keeps no other crew command
// from the ledger, isn't moved on by the merge of the old one: the merge starts
// over with the new base. Only a push that had started publishes the old one.
//
// The step runs by itself, since the driver's own sync with origin would run the
// hooks first.
func TestMergingBaseStartsOverWhenTheBaseChangesMeanwhile(t *testing.T) {
	for name, c := range map[string]struct {
		mains     string // the file main changes
		hold      func(t *testing.T, f testCrew) (started, release func())
		published bool
	}{
		"before crew pushes":           {"main.go", holdMove, false},
		"before crew finds a conflict": {"a.go", holdMove, false},
		"while crew pushes":            {"main.go", holdPush, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := mergingBase(t)
			wt.git("push", "-q", "origin", "main:refs/heads/release")
			f.pushFromElsewhere(t, "release", "release.go", "package a // the release's\n")
			f.pushFromElsewhere(t, "main", c.mains, "package a // the base's own way\n")
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n") // for the step to move up to first
			wt.write("notes.txt", "to do\n")
			done := f.changeWhile(t, c.hold, func() { f.set(t, task, "base", "release") })
			if err := (driver{Crew: f.Crew, task: task}).mergeBase(worker.MergingBase{}); err != nil {
				t.Error(err)
			}
			done()
			wantOneMove(t, task, "Clean")
			f.wantPublished(t, "release.go", true)
			f.wantPublished(t, "base.go", c.published)
			if left := wt.git("status", "--porcelain"); left != "A  notes.txt" {
				t.Errorf("the worktree's uncommitted changes are\n%s\nwant only notes.txt's, as they were", left)
			}
		})
	}
}

// A task moved off its merged parent's branch while crew merges that one starts
// over too, though the base it belongs on was the parent's own all along.
func TestMergingBaseStartsOverWhenTheTaskLeavesAMergedParent(t *testing.T) {
	f, task, wt := mergingBase(t)
	wt.git("push", "-q", "origin", "main:refs/heads/agent/parent")
	f.pushFromElsewhere(t, "agent/parent", "parent.go", "package a // the parent's\n")
	f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n") // for the step to move up to first
	reportTask(t, f.Crew, "p", "002-parent", false, "project: p", "status: merged", "base: main", "branch: agent/parent")
	f.set(t, task, "base", "agent/parent")
	done := f.changeWhile(t, holdMove, func() { f.set(t, task, "base", "main") })
	if err := (driver{Crew: f.Crew, task: task}).mergeBase(worker.MergingBase{}); err != nil {
		t.Error(err)
	}
	done()
	wantOneMove(t, task, "Clean")
	f.wantPublished(t, "base.go", true)
	f.wantPublished(t, "parent.go", false)
}

// holdMove holds crew in the post-merge hook, once git has moved the branch,
// until the test lets it go. It gives back a func that waits until it's there,
// and one that lets it go.
func holdMove(t *testing.T, f testCrew) (started, release func()) {
	t.Helper()
	hold, started, release := shellHold(t, "crew never moved the branch")
	gitHook(t, f.repo, "post-merge", hold)
	return started, release
}
