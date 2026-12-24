package main

import (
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

// A base someone gave the task needs no call when the branch holds none of its
// old parent's work that the base lacks: crew follows the base as it follows any
// parent.
func TestAGivenBaseTakesNoCall(t *testing.T) {
	onOther := func(move func(t *testing.T, f testCrew, task Task)) func(t *testing.T, f testCrew, task Task) string {
		return func(t *testing.T, f testCrew, task Task) string {
			f.otherTask(t, otherBranch)
			move(t, f, task)
			otherGetsCommits(t, f)
			return otherBranch
		}
	}
	holdsTheParent := func(t *testing.T, f testCrew) Task {
		gitRepo{t, f.origin}.git("branch", otherBranch, parentBranch)
		return reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: pr-open", "base: main", "branch: "+otherBranch)
	}
	for name, given := range map[string]func(t *testing.T, f testCrew, task Task) (base string){
		"when it was set back since": func(t *testing.T, f testCrew, task Task) string {
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
			f.giveBase(t, task, parentBranch)
			parentRebased(t, f)
			return parentBranch
		},
		"when the branch had moved there already": onOther(func(t *testing.T, f testCrew, task Task) {
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
			f.giveBase(t, task, otherBranch)
		}),
		"when the branch was moved there since": onOther(func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, otherBranch)
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
		}),
		"when it was given before the branch was made": onOther(func(t *testing.T, f testCrew, task Task) {
			cut := task.Get("base_sha")
			f.set(t, task, "base_sha", "") // as before crew dispatch makes the branch, on the base given
			f.giveBase(t, task, otherBranch)
			f.set(t, task, "base_sha", cut)
			f.moveBranch(t, task, f.tipOf(t, otherBranch))
			f.set(t, task, "base_sha", f.tipOf(t, otherBranch), "earlier_base_shas", cut) // the fixture recorded its evidence on the old start
		}),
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
		"when the branch started there, and that parent was squash-merged before any driver ran": func(t *testing.T, f testCrew, task Task) string {
			other := holdsTheParent(t, f)
			f.giveBase(t, task, otherBranch)
			f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
			f.set(t, other, "status", string(Merged))
			return "main"
		},
		"when the branch started there, and that parent was merged with a merge commit before any driver ran": func(t *testing.T, f testCrew, task Task) string {
			other := holdsTheParent(t, f)
			f.giveBase(t, task, otherBranch)
			f.mergeCommit(t, otherBranch) // before any fetch, so crew never saw the branch on origin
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

// Someone can move the branch to the default branch by hand, before they give the
// task that base or after. Its PR follows, with no call.
func TestAPRFollowsABranchMovedToMainByHand(t *testing.T) {
	for name, move := range map[string]func(t *testing.T, f testCrew, task Task){
		"before its base was given": func(t *testing.T, f testCrew, task Task) {
			f.moveBranch(t, task, "origin/main")
			f.giveBase(t, task, "main")
		},
		"after its base was given": func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, "main")
			f.moveBranch(t, task, "origin/main")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.set(t, f.parent(), "status", string(Abandoned))
			move(t, f, task)
			f.followed(t, task, worker.WithUser{}, "BaseChanged", "Retargeted", moveHandedOver)
			f.wantOwnCommitsOn(t, task, "main")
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

func noTask(*testing.T, testCrew) Task       { return Task{} }
func liveTask(t *testing.T, f testCrew) Task { return f.otherTask(t, otherBranch) }

// The bases someone can give a task that lack the work of the parent it was built
// on. ready makes the base's branch, and since is what happens to it after it's
// given, before any driver runs.
var basesOffTheParentsWork = []struct {
	name  string
	given string
	ready func(t *testing.T, f testCrew) Task // the task whose branch it is, if any
	since func(t *testing.T, f testCrew, other Task)
	onto  string // the branch the task belongs on then
}{
	{"main", "main", noTask, func(*testing.T, testCrew, Task) {}, "main"},
	{"another live task's branch", otherBranch, liveTask, func(*testing.T, testCrew, Task) {}, otherBranch},
	{"the branch of a task that has merged since", otherBranch, liveTask, func(t *testing.T, f testCrew, other Task) {
		f.pushFromElsewhere(t, "main", "other.go", "package a // another task's\n")
		gitRepo{t, f.origin}.git("branch", "-D", otherBranch)
		f.set(t, other, "status", string(Merged))
	}, "main"},
}

// A task given a base that lacks the work of the parent it was built on goes to
// a call, which is told what to keep: the task's own work may need the parent's.
// It does whatever became of the parent, and wherever the PR is, and crew leaves
// the branch and the PR as they were for the call.
func TestAGivenBaseWithoutTheParentsWorkGoesToACall(t *testing.T) {
	abandon := func(t *testing.T, f testCrew) { f.set(t, f.parent(), "status", string(Abandoned)) }
	nothing := func(*testing.T, testCrew) {}
	for _, base := range basesOffTheParentsWork {
		for parent, was := range map[string]struct {
			before, after func(t *testing.T, f testCrew)
		}{
			"abandoned first": {abandon, nothing},
			"abandoned since": {nothing, abandon},
			"still live":      {nothing, nothing},
		} {
			for pr, target := range map[string]string{"no PR": "", "its PR on the parent": parentBranch, "its PR moved too": base.given} {
				for at, c := range map[string]struct {
					step  worker.Step
					moves []string
				}{
					"with the user": {worker.WithUser{}, []string{"ParentMoved", moveConflicted}},
					"at a step":     {worker.Observing{}, []string{moveConflicted}},
				} {
					t.Run(strings.Join([]string{base.name, "parent " + parent, pr, at}, "/"), func(t *testing.T) {
						f, task := baseCheckedTask(t, target != "")
						if target == "" {
							f.set(t, task, "pr_mode", "none")
						}
						other := base.ready(t, f)
						was.before(t, f)
						f.giveBase(t, task, base.given)
						if target != "" {
							f.prTargets(t, task, target)
						}
						was.after(t, f)
						base.since(t, f, other)
						before, start := f.branchState(t), task.Get("base_sha")

						entered := f.followed(t, task, c.step, c.moves...)
						if want := "the task's base is " + base.onto + " now, and the branch doesn't start there: move it, keeping only the task's own commits, the ones after " + start; entered.Why != want {
							t.Errorf("the call is told %q, want %q", entered.Why, want)
						}
						f.wantUntouched(t, task, before)
						f.wantPR(t, target)
					})
				}
			}
		}
	}
}

// Once the call has moved the branch of a task that was with the user, crew
// points the PR at the new base, and the task is back with the user.
func TestATaskWhoseCallReachedItsGivenBaseIsBackWithTheUser(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.set(t, f.parent(), "status", string(Abandoned))
	f.giveBase(t, task, "main")
	f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
	gitRepo{t, f.worktree()}.git("rebase", "-q", "--onto", "origin/main", task.Get("base_sha"))
	f.followed(t, task, worker.ResolvingRestack{}.Resolved(worker.Resolved{}), moveHandedOver)
	f.wantOwnCommitsOn(t, task, "main")
	f.followed(t, task, worker.WithUser{})
}

// A call can leave the branch off the base the task was given. The drivers that
// follow keep what it left, call nobody else, and hand nothing over: drive.log
// says who the task waits for.
func TestABranchACallLeftOffItsGivenBaseWaits(t *testing.T) {
	for left, c := range map[string]struct {
		base string
		call func(t *testing.T, f testCrew, wt gitRepo)
	}{
		"with a commit more": {"main", func(t *testing.T, f testCrew, wt gitRepo) { wt.commit("more", "more.go", "package a // more\n") }},
		"merged with the base": {otherBranch, func(t *testing.T, f testCrew, wt gitRepo) {
			wt.git("merge", "-q", "--no-edit", "origin/"+otherBranch)
		}},
	} {
		for at, step := range map[string]worker.Step{"with the user": worker.WithUser{}, "at a step": worker.Observing{}} {
			t.Run(left+"/"+at, func(t *testing.T) {
				f, task, _ := handedOverOnAParent(t)
				f.otherTask(t, otherBranch)
				f.giveBase(t, task, c.base)
				var resolved worker.Step
				if _, withUser := step.(worker.WithUser); withUser {
					f.followed(t, task, step, "ParentMoved", moveConflicted)
					resolved = worker.ResolvingRestack{}.Resolved(worker.Resolved{})
				} else {
					f.followed(t, task, step, moveConflicted)
					resolved = f.resolving(t, task).Resolved(worker.Resolved{})
				}
				wt := gitRepo{t, f.worktree()}
				c.call(t, f, wt)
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
}

// Given yet another base, a task whose branch a call left off the last one goes
// to a call for that one.
func TestATaskLeftOffAGivenBaseGoesToACallForTheNext(t *testing.T) {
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
	f, task, _ := handedOverOnAParent(t)
	reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "base: main", "branch: "+otherBranch)
	f.giveBase(t, task, otherBranch)
	f.followed(t, task, worker.HandingOver{})
	if log := f.driveLog(t); !strings.Contains(log, "origin has no branch "+otherBranch) {
		t.Errorf("drive.log says\n%s\nwant what the hand-over waits for", log)
	}
	f.wantPR(t, parentBranch)
}
