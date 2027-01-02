package main

import (
	"cmp"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// giveBase gives the task another base, as a lead does.
func (f testCrew) giveBase(t *testing.T, task Task, base string) {
	t.Helper()
	err := cmdSet(f.Crew, []string{task.ID(), "base", base})
	f.unlock()
	if err != nil {
		t.Fatalf("crew set %s base %s: %v", task.ID(), base, err)
	}
}

// tipOf is the commit origin's branch is at.
func (f testCrew) tipOf(t *testing.T, branch string) string {
	t.Helper()
	return gitRepo{t, f.origin}.git("rev-parse", branch)
}

// otherGetsCommits adds a commit to otherBranch, the branch of otherTask's task.
func otherGetsCommits(t *testing.T, f testCrew) {
	f.pushFromElsewhere(t, otherBranch, "other2.go", "package a // more of the other's\n")
}

// moveBranch rebases the task's own commits onto commit, here and on origin, as
// a worker does.
func (f testCrew) moveBranch(t *testing.T, task Task, commit string) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	wt.git("fetch", "-q", "origin")
	wt.git("rebase", "-q", "--onto", commit, task.Get("base_sha"))
	wt.git("push", "-q", "--force", "origin", testBranch)
}

// restackedByACall takes the task from the user to a call, which clears an edit left
// in the worktree and moves the branch to the latest commit of base. The task is then
// back with the user, with no other call.
func (f testCrew) restackedByACall(t *testing.T, task Task, base string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.worktree(), "page.go"), []byte("package a // not committed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
	gitRepo{t, f.worktree()}.git("checkout", "--", "page.go")
	f.moveBranch(t, task, "origin/"+base)
	f.followed(t, task, worker.ResolvingRestack{}.Resolved(worker.Resolved{}), moveHandedOver)
}

// A base someone gave the task needs no call when the branch holds none of its
// old parent's work that the base lacks: crew follows the base as it follows any
// parent. TestWhenABranchHasNothingToLeave has the rule.
func TestAGivenBaseTakesNoCall(t *testing.T) {
	t.Parallel()
	holdsTheParent := func(t *testing.T, f testCrew) Task {
		gitRepo{t, f.origin}.git("branch", otherBranch, parentBranch)
		return reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: pr-open", "base: main", "branch: "+otherBranch)
	}
	for name, given := range map[string]func(t *testing.T, f testCrew, task Task) (base string){
		"when the branch starts there": func(t *testing.T, f testCrew, task Task) string {
			holdsTheParent(t, f)
			f.giveBase(t, task, otherBranch)
			otherGetsCommits(t, f)
			return otherBranch
		},
		"when the branch started there before that parent was squash-merged": func(t *testing.T, f testCrew, task Task) string {
			other := holdsTheParent(t, f)
			f.giveBase(t, task, otherBranch)
			f.followed(t, task, worker.WithUser{}, "BaseChanged", "Retargeted", moveHandedOver)
			f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
			gitRepo{t, f.origin}.git("branch", "-D", otherBranch)
			f.set(t, other, "status", string(Merged))
			return "main"
		},
		"when that parent had merged, and the base holds its work": func(t *testing.T, f testCrew, task Task) string {
			parentSquashMerged(t, f)
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
			return otherBranch
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			base := given(t, f, task)
			f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)
			f.wantOwnCommitsOn(t, task, base)
		})
	}
}

// Once crew's own rebase has put the branch on a given base, the branch has followed it
// for good: a call that later moves it to that base's new commits is the last.
func TestAGivenBaseCrewReachedItselfIsFollowedForGood(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	parentSquashMerged(t, f)
	f.otherTask(t, otherBranch)
	f.giveBase(t, task, otherBranch)
	f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)

	otherGetsCommits(t, f)
	f.restackedByACall(t, task, otherBranch)
	f.wantOwnCommitsOn(t, task, otherBranch)
}

// crew can be stopped once its rebase has moved the branch to a given base. The next
// driver takes the PR there too, with no call.
func TestAGivenBaseAStoppedRebaseReachedIsFollowed(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	parentSquashMerged(t, f)
	f.otherTask(t, otherBranch)
	f.giveBase(t, task, otherBranch)
	f.stoppedRestack(t, task, f.tipOf(t, otherBranch), otherBranch, restackStops[3].stop)
	f.followed(t, task, worker.WithUser{}, "BaseChanged", "Retargeted", moveHandedOver)
	f.wantOwnCommitsOn(t, task, otherBranch)
}

// crew set can be stopped once it has recorded a base, before it sets it. The task can
// still get to that base with its parent's merge, and takes no other call there.
func TestABaseRecordedAndNeverSetTakesNoCallOnceItsParentMerges(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	f.giveBase(t, task, "main")
	f.set(t, task, "base", parentBranch) // as it was before crew set wrote it
	parentSquashMerged(t, f)
	f.restackedByACall(t, task, "main")
	f.wantOwnCommitsOn(t, task, "main")
}

// crew can be stopped as it records that a call reached the given base. The next driver
// hands the task over, with no second call.
func TestADriverStoppedAsItSettlesAGivenBaseTakesNoSecondCall(t *testing.T) {
	resolved := worker.ResolvingRestack{}.Resolved(worker.Resolved{})
	for name, other := range map[string]struct {
		merges bool
		base   string // where the call takes the branch
	}{
		"on that base":                    {false, otherBranch},
		"on main, where that base merged": {true, "main"},
	} {
		for write, text := range map[string]string{"base": "\nbase_sha: ONTO\n", "given base's end": `"base_followed"`} {
			t.Run(name+", before the "+write+" is written", func(t *testing.T) {
				f, task, _ := handedOverOnAParent(t)
				f.giveBase(t, task, "main")
				otherTask := f.otherTask(t, otherBranch)
				f.giveBase(t, task, otherBranch)
				if other.merges {
					f.mergeCommit(t, otherBranch)
					f.set(t, otherTask, "status", string(Merged))
				}
				f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
				f.moveBranch(t, task, "origin/"+other.base)
				f.enter(t, task, resolved)
				f.killAt(t, strings.ReplaceAll(text, "ONTO", f.tipOf(t, other.base)), false).drive(task)

				f.followed(t, task, resolved, moveHandedOver)
				f.wantOwnCommitsOn(t, task, other.base)
			})
		}
	}
}

// A task whose base was cleared has none to follow. The base it's given next still goes
// to a call: the branch holds its old parent's commits, whatever a driver found between.
func TestABaseGivenAfterOneWasClearedGoesToACall(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	f.giveBase(t, task, "")
	f.followed(t, task, worker.WithUser{})
	f.giveBase(t, task, "main")
	f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
}

// Someone can move the branch to the default branch by hand before they give the
// task that base. Its PR follows, with no call.
func TestAPRFollowsABranchMovedToMainByHand(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	f.set(t, f.parent(), "status", string(Abandoned))
	f.moveBranch(t, task, "origin/main")
	f.giveBase(t, task, "main")
	f.followed(t, task, worker.WithUser{}, "BaseChanged", "Retargeted", moveHandedOver)
	f.wantOwnCommitsOn(t, task, "main")
}

// toGiveRelease is a task whose branch and PR are on main, and a branch of origin's,
// release, that's where main is.
func toGiveRelease(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, _ := withUserTask(t)
	f.prTargets(t, task, "main")
	f.set(t, task, "base_sha", f.tipOf(t, "main"))
	gitRepo{t, f.origin}.git("branch", "release", "main")
	return f, task
}

// mainMergedIn gives main a commit that release lacks, and merges it into the task's
// branch. The task's file doesn't say then that its own commits start after it.
func (f testCrew) mainMergedIn(t *testing.T) {
	t.Helper()
	f.pushFromElsewhere(t, "main", "news.go", "package a // main's\n")
	wt := gitRepo{t, f.worktree()}
	wt.git("fetch", "-q", "origin")
	wt.git("merge", "-q", "--no-edit", "origin/main")
	wt.git("push", "-q", "origin", testBranch)
}

// A PR stays where it is while its branch holds commits the given base lacks: there, it
// would show them as the task's.
func TestAPRStaysWhileItsBranchHoldsCommitsTheGivenBaseLacks(t *testing.T) {
	f, task := toGiveRelease(t)
	f.mainMergedIn(t)
	f.giveBase(t, task, "release")
	f.followed(t, task, worker.WithUser{})
	f.wantPR(t, "main")
	if log := f.driveLog(t); !strings.Contains(log, "the branch holds commits release lacks") {
		t.Errorf("drive.log doesn't say why the PR stays:\n%s", log)
	}
}

// Someone can give the task a base once it's at a retarget to another. The PR doesn't go
// there while the branch isn't on it, whenever the branch got the commits that base lacks.
func TestARetargetLeavesThePRWhenItsBranchIsNotOnTheGivenBase(t *testing.T) {
	t.Parallel()
	give := func(t *testing.T, f testCrew, task Task) { f.giveBase(t, task, "release") }
	merge := func(t *testing.T, f testCrew, _ Task) { f.mainMergedIn(t) }
	for name, steps := range map[string][]func(*testing.T, testCrew, Task){
		"main merged in before": {merge, give},
		"main merged in since":  {give, merge},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := toGiveRelease(t)
			for _, do := range steps {
				do(t, f, task)
			}
			f.stepAlone(t, task, worker.Retargeting{Base: "main"})
			f.wantPR(t, "main")
		})
	}
}

// wantOwnCommitsOn checks that the branch, here and on origin, holds the task's own
// commits alone on base's tip, and that its PR and its file say so too.
func (f testCrew) wantOwnCommitsOn(t *testing.T, task Task, base string) {
	t.Helper()
	onto := f.tipOf(t, base)
	if own := (gitRepo{t, f.worktree()}).git("log", "--format=%s", onto+".."+testBranch); own != "sort\npage" {
		t.Errorf("the branch has\n%s\nover %s; want the task's own commits, sort and page", own, base)
	}
	if task.Base() != base || task.Get("base_sha") != onto {
		t.Errorf("base %s, base_sha %s; want %s, %s", task.Base(), task.Get("base_sha"), base, onto)
	}
	f.wantOnOrigin(t, base)
}

// A task given a base while its branch is off it goes to a call, which is told what
// to keep: the task's own work may need the old parent's. The call comes wherever the
// PR is, and crew leaves the branch and the PR as they were for it. TestWhenCrewCanRebase has
// when crew tries the move itself.
func TestAGivenBaseGoesToACall(t *testing.T) {
	t.Parallel()
	give := func(base string) func(t *testing.T, f testCrew, task Task) {
		return func(t *testing.T, f testCrew, task Task) { f.giveBase(t, task, base) }
	}
	for name, c := range map[string]struct {
		given func(t *testing.T, f testCrew, task Task)
		step  worker.Step // WithUser when nil
		onto  string      // the branch the task belongs on then; main when empty
	}{
		"while its parent is live": {given: give("main")},
		"at a step":                {given: give("main"), step: worker.Observing{}},
		"with no PR": {given: func(t *testing.T, f testCrew, task Task) {
			f.fakes.gh.PRs = nil
			f.set(t, task, "pr", "", "pr_base", "", "pr_state", "", "pr_mode", "none")
			f.giveBase(t, task, "main")
		}},
		"with its PR moved there too": {given: func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, "main")
			f.prTargets(t, task, "main")
		}},
		"when it's another live task's branch": {given: func(t *testing.T, f testCrew, task Task) {
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
		}, onto: otherBranch},
		"when it's the branch of a task that has merged since": {given: func(t *testing.T, f testCrew, task Task) {
			other := f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
			f.mergeCommit(t, otherBranch)
			f.set(t, other, "status", string(Merged))
		}},
		"when its parent was put on the task's branch": {given: func(t *testing.T, f testCrew, task Task) {
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
			f.giveBase(t, f.parent(), testBranch)
		}, onto: otherBranch},
		"when it's main, and its parent was put on the task's branch": {given: func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, "main")
			f.giveBase(t, f.parent(), testBranch)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			c.given(t, f, task)
			before, start, target := f.branchState(t), task.Get("base_sha"), task.Get("pr_base")
			step, moves := worker.Step(worker.WithUser{}), []string{"ParentMoved", moveConflicted}
			if c.step != nil {
				step, moves = c.step, []string{moveConflicted}
			}

			entered := f.followed(t, task, step, moves...)
			onto := cmp.Or(c.onto, "main")
			if want := "the task's base is " + onto + " now, and the branch doesn't start there: move it onto " + f.tipOf(t, onto) + ", keeping only the task's own commits, which come after " + start; entered.Why != want {
				t.Errorf("the call is told %q, want %q", entered.Why, want)
			}
			f.wantUntouched(t, task, before)
			f.wantPR(t, target)
		})
	}
}

// A branch someone has moved since its task was given another base goes to a call
// where they left it, wherever that is: crew can't tell which commits are the task's
// own, and the call is told so.
func TestABranchMovedSinceItsBaseWasGivenGoesToACall(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		move func(t *testing.T, f testCrew, task Task)
		onto string // the branch the task belongs on then
	}{
		"onto that base": {func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, otherBranch)
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
		}, otherBranch},
		"with its old parent, rewritten again since a driver noted where it starts": {func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, otherBranch)
			parentRebased(t, f)
			f.moveBranch(t, task, "origin/"+parentBranch)
			f.set(t, task, "base_sha", f.tipOf(t, parentBranch))
			parentRebased(t, f)
		}, otherBranch},
		"onto that base, which was then set back": {func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, otherBranch)
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
			f.giveBase(t, task, parentBranch)
		}, parentBranch},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.otherTask(t, otherBranch)
			c.move(t, f, task)
			before := f.branchState(t)
			entered := f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
			if want := "the task's base is " + c.onto + " now: move the branch onto " + f.tipOf(t, c.onto) + ", keeping only the task's own commits. Someone has moved the branch since the task was given another base, so crew can't tell which commits those are"; entered.Why != want {
				t.Errorf("the call is told %q, want %q", entered.Why, want)
			}
			f.wantUntouched(t, task, before)
			f.wantPR(t, parentBranch)
		})
	}
}

// Once the call has moved the branch of a task that was with the user, crew
// points the PR at the new base, and the task is back with the user. It stays there,
// even once its old parent takes in its branch.
func TestATaskWhoseCallReachedItsGivenBaseIsBackWithTheUser(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	f.set(t, f.parent(), "status", string(Abandoned))
	f.giveBase(t, task, "main")
	f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
	gitRepo{t, f.worktree()}.git("rebase", "-q", "--onto", "origin/main", task.Get("base_sha"))
	f.followed(t, task, worker.ResolvingRestack{}.Resolved(worker.Resolved{}), moveHandedOver)
	f.wantOwnCommitsOn(t, task, "main")
	f.followed(t, task, worker.WithUser{})
	origin := gitRepo{t, f.origin}
	origin.git("branch", "-f", parentBranch, testBranch)
	f.pushFromElsewhere(t, parentBranch, "parent.go", "package a // the parent's, on the task's\n")
	f.followed(t, task, worker.WithUser{})
	f.wantOwnCommitsOn(t, task, "main")
}

// A call can leave the branch off the base the task was given. The drivers that
// follow keep what it left, call nobody else, and hand nothing over: drive.log
// says who the task waits for.
func TestABranchACallLeftOffItsGivenBaseWaits(t *testing.T) {
	t.Parallel()
	commitsMore := func(wt gitRepo) { wt.commit("more", "more.go", "package a // more\n") }
	for left, c := range map[string]struct {
		base   string
		step   worker.Step                    // WithUser when nil
		before func(t *testing.T, f testCrew) // what became of the old parent before the base was given
		call   func(wt gitRepo)
	}{
		"with a commit more":            {base: "main", call: commitsMore},
		"with a commit more, at a step": {base: "main", step: worker.Observing{}, call: commitsMore},
		"merged with a base that has a merged parent's work, and conflicts": {base: otherBranch, before: func(t *testing.T, f testCrew) {
			parentSquashMerged(t, f)
			gitRepo{t, f.origin}.git("branch", "-f", otherBranch, "main")
			f.pushFromElsewhere(t, otherBranch, "page.go", "package a // the other's pages\n")
		}, call: func(wt gitRepo) { wt.git("merge", "-q", "--no-edit", "-X", "ours", "origin/"+otherBranch) }},
	} {
		t.Run(left, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.otherTask(t, otherBranch)
			if c.before != nil {
				c.before(t, f)
			}
			f.giveBase(t, task, c.base)
			var resolved worker.Step
			if c.step == nil {
				f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
				resolved = worker.ResolvingRestack{}.Resolved(worker.Resolved{})
			} else {
				f.followed(t, task, c.step, moveConflicted)
				resolved = f.resolving(t, task).Resolved(worker.Resolved{})
			}
			wt := gitRepo{t, f.worktree()}
			c.call(wt)
			leftAt := wt.git("rev-parse", "HEAD")
			f.enter(t, task, resolved)
			for n := range 3 {
				records, logged := len(recordsAfter(t, task, 0)), len(f.driveLog(t))
				if to := f.driveOn(t, task); to != "" {
					t.Fatalf("driver %d came to the work of %q, want it to wait", n+1, to)
				}
				if added := recordsAfter(t, task, records); len(added) != 0 {
					t.Errorf("driver %d recorded %+v, want nothing", n+1, added)
				}
				if here := wt.git("rev-parse", testBranch); here != leftAt || f.originsBranch(t) != leftAt {
					t.Errorf("after driver %d the branch is at %s here and %s on origin, want %s, where the call left it", n+1, here, f.originsBranch(t), leftAt)
				}
				f.wantPR(t, parentBranch)
				if log := f.driveLog(t)[logged:]; !strings.Contains(log, resolved.Name()+" waits on someone to move the branch") || !strings.Contains(log, "left the branch off "+c.base) {
					t.Errorf("driver %d's drive.log says\n%s\nwant whom the task waits on, and why", n+1, log)
				}
			}
		})
	}
}

// A branch a call left off its given base moves there once crew can do that itself:
// the old parent has merged, and the base has its work.
func TestABranchACallLeftOffFollowsItsMergedParentsWork(t *testing.T) {
	t.Parallel()
	for at, moves := range map[worker.Step][]string{
		worker.WithUser{}:    {"ParentMoved", "Clean", moveHandedOver},
		worker.HandingOver{}: {moveHandedOver},
	} {
		t.Run(at.Name(), func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
			f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
			f.followed(t, task, worker.WithUser{})
			parentSquashMerged(t, f)
			f.pushFromElsewhere(t, otherBranch, "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
			f.followed(t, task, at, moves...)
			f.wantOwnCommitsOn(t, task, otherBranch)
		})
	}
}

// Given yet another base, a task whose branch a call left off the last one goes
// to a call for that one.
func TestATaskLeftOffAGivenBaseGoesToACallForTheNext(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	f.otherTask(t, otherBranch)
	f.giveBase(t, task, "main")
	f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
	f.followed(t, task, worker.WithUser{})
	f.giveBase(t, task, otherBranch)
	f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
}

// crew split gives a task stacked on the split one its last piece as its base.
func TestABaseGivenByASplit(t *testing.T) {
	t.Parallel()
	onPiece := func(start string) func(t *testing.T, f testCrew) {
		return func(t *testing.T, f testCrew) {
			gitRepo{t, f.origin}.git("branch", "agent/004-b", start)
			f.pushFromElsewhere(t, "agent/004-b", "b.go", "package a // the last piece\n")
		}
	}
	for name, c := range map[string]struct {
		pieces func(t *testing.T, f testCrew) // what reaches origin once a driver has run
		moves  []string
		pr     string // what the PR targets then
	}{
		"goes to a call when the piece lacks the split task's commits": {onPiece("main"), []string{"ParentMoved", moveConflicted}, parentBranch},
		"goes to none when the branch starts on the piece":             {onPiece(parentBranch), []string{"ParentMoved", "Clean", moveHandedOver}, "agent/004-b"},
	} {
		for when, late := range map[string]bool{"": false, ", even one that reaches origin later": true} {
			t.Run(name+when, func(t *testing.T) {
				f, task, _ := handedOverOnAParent(t)
				if !late {
					c.pieces(t, f)
				}
				taskOnMain(t, f.Crew, "003-a", Draft)
				taskOnMain(t, f.Crew, "004-b", Draft)
				splitTask(t, f.Crew, parentTask, "003-a", "004-b")
				f.set(t, f.parent(), "status", string(Abandoned))
				if late {
					before := f.branchState(t)
					f.followed(t, task, worker.WithUser{})
					f.wantUntouched(t, task, before)
					f.wantPR(t, parentBranch)
					if log := f.driveLog(t); !strings.Contains(log, "origin has no branch agent/004-b") {
						t.Errorf("drive.log says\n%s\nwant what the move waits for", log)
					}
					c.pieces(t, f)
				}
				f.followed(t, task, worker.WithUser{}, c.moves...)
				f.wantPR(t, c.pr)
			})
		}
	}
}

// A hand-over waits for the branch of a base the task was given to reach origin:
// until then the task isn't on its base, and crew can't tell what the move takes.
func TestAHandOverWaitsForAGivenBaseToReachOrigin(t *testing.T) {
	t.Parallel()
	for _, builtOn := range []string{parentBranch, "main"} {
		t.Run("built on "+builtOn, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			if builtOn == "main" {
				f.moveBranch(t, task, "origin/main")
				f.set(t, task, "base", "main", "base_sha", f.tipOf(t, "main"))
				f.prTargets(t, task, "main")
			}
			reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "base: main", "branch: "+otherBranch)
			f.giveBase(t, task, otherBranch)
			f.followed(t, task, worker.HandingOver{})
			if log := f.driveLog(t); !strings.Contains(log, "origin has no branch "+otherBranch) {
				t.Errorf("drive.log says\n%s\nwant what the hand-over waits for", log)
			}
			f.wantPR(t, builtOn)
		})
	}
}
