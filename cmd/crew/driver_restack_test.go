package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// followed drives the task from step, and checks that it made moves, and no
// other. It gives back the last of them, or nil.
func (f testCrew) followed(t *testing.T, task Task, step worker.Step, moves ...string) *Stepped {
	t.Helper()
	// The driver stops at a step that makes a call.
	swapReading(t, func(worker.Step) reading { return nil })
	f.enter(t, task, step)
	before := len(recordsAfter(t, task, 0))
	f.driveOn(t, task)
	var last *Stepped
	var made []string
	for _, r := range recordsAfter(t, task, before) {
		if s := r.Stepped(); s != nil {
			last, made = s, append(made, s.Move)
		}
	}
	if !slices.Equal(made, moves) {
		t.Fatalf("the task made the moves %v, want %v; drive.log holds\n%s", made, moves, f.driveLog(t))
	}
	return last
}

// A task that's with the user follows its parent: crew rebases its branch,
// pushes it once, points the PR at the base with the body as it was, and hands
// it over again with no agent call. The hand-over's own base check finds nothing
// to do, and neither does the next driver.
func TestATaskWithTheUserFollowsItsParent(t *testing.T) {
	for _, m := range allParentMoves {
		t.Run(m.name, func(t *testing.T) {
			f, task, body := handedOverOnAParent(t)
			old, pushes := task.Get("base_sha"), countPushes(t, f)
			onto, base := m.move(t, f)
			check := func() {
				t.Helper()
				f.wantOn(t, task, onto, base, old, 1)
				f.wantOnOrigin(t, base)
				if n := pushes(); n != 1 {
					t.Errorf("crew pushed %d times, want once", n)
				}
				if now := f.fakes.gh.PRs[0].Body; now != body {
					t.Errorf("the PR's body is\n%s\nwant it as it was:\n%s", now, body)
				}
			}
			f.followed(t, task, worker.WithUser{}, "ParentMoved", "Clean", moveHandedOver)
			check()
			f.followed(t, task, worker.WithUser{})
			check()
		})
	}
}

// A task whose PR targets another branch than its base has the PR moved, with
// its body as it was, and no push. Uncommitted changes in the worktree stay as
// they are.
func TestATaskWithTheUserRetargetsItsPR(t *testing.T) {
	f, task, body := handedOverOnAParent(t)
	f.prTargets(t, task, "main")
	gitRepo{t, f.worktree()}.write("half-done.go", "package a // half done\n")
	before, pushes := f.branchState(t), countPushes(t, f)
	f.followed(t, task, worker.WithUser{}, "BaseChanged", "Retargeted", moveHandedOver)
	f.wantPR(t, parentBranch)
	f.wantUntouched(t, task, before)
	if n := pushes(); n != 0 {
		t.Errorf("crew pushed %d times, want none", n)
	}
	if now := f.fakes.gh.PRs[0].Body; now != body {
		t.Errorf("the PR's body is\n%s\nwant it as it was:\n%s", now, body)
	}
}

// Where a restack would be wasted, or has nowhere to go, the task stays with the
// user, and so does a PR whose branch doesn't start on its base. drive.log says
// what the move waits for.
func TestATaskWithTheUserStaysWhile(t *testing.T) {
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew, task Task)
		waits string // for what, as drive.log says; empty when no move is due
	}{
		"it's on its base": {func(*testing.T, testCrew, Task) {}, ""},
		"its parent needs a restack of its own": {func(t *testing.T, f testCrew, task Task) {
			parentGetsCommits(t, f)
			parentNeedsRestack(t, f)
		}, "needs a restack of its own first"},
		"the base it was given needs a restack of its own": {func(t *testing.T, f testCrew, task Task) {
			other := f.otherTask(t, otherBranch)
			gitRepo{t, f.repo}.git("branch", otherBranch, "origin/main")
			f.set(t, other, "base", parentBranch)
			f.giveBase(t, task, otherBranch)
		}, "needs a restack of its own first"},
		"its parent is abandoned": {func(t *testing.T, f testCrew, task Task) {
			f.prTargets(t, task, "main") // the PR waits with the branch
			if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
				t.Fatal(err)
			}
		}, "was abandoned; give the task another base"},
		"origin lacks the branch its parent merged into": {func(t *testing.T, f testCrew, task Task) {
			parentSquashMerged(t, f)
			f.set(t, f.parent(), "base", "agent/gone")
		}, "origin has no branch agent/gone"},
		"origin lacks its base, and its branch needn't move": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "base", "agent/gone")
		}, "origin has no branch agent/gone, the task's base"},
		"the last restack left its branch off its base": {func(t *testing.T, f testCrew, task Task) {
			parentGetsCommits(t, f)
			f.enter(t, task, worker.Restacking{Target: f.tipOf(t, parentBranch)})
		}, "the last move left the branch off " + parentBranch},
		"someone pointed its PR elsewhere after the last retarget": {func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.Retargeting{Base: parentBranch})
			f.prTargets(t, task, "main")
		}, ""},
		"its branch doesn't start on its base, and nobody gave it that one": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "base", "main")
		}, "the branch holds commits main lacks"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			c.ready(t, f, task)
			before, target := f.branchState(t), f.fakes.gh.PRs[0].Base
			f.followed(t, task, worker.WithUser{})
			f.wantUntouched(t, task, before)
			f.wantPR(t, target)
			if log := f.driveLog(t); c.waits == "" && log != "" || !strings.Contains(log, c.waits) {
				t.Errorf("drive.log says\n%s\nwant what the move waits for: %q", log, c.waits)
			}
		})
	}
}

// A task whose PR has merged no longer follows its parent: it makes its last move,
// and crew leaves its branch and its PR as they were.
func TestAMergedTaskDoesntFollowItsParent(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentGetsCommits(t, f)
	if err := task.SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
	before, target := f.branchState(t), f.fakes.gh.PRs[0].Base
	f.followed(t, task, worker.WithUser{}, "Merged")
	f.wantUntouched(t, task, before)
	f.wantPR(t, target)
}

// Only the task's records say what was sent: the last restack or retarget isn't
// sent again, whatever came of it, and any other is. restack_sent and
// retarget_sent, which crew restack keeps, say nothing to the driver.
func TestATaskWithTheUserIsSentToATargetOnce(t *testing.T) {
	restackDue := func(t *testing.T, f testCrew, _ Task) worker.Step {
		parentGetsCommits(t, f)
		return worker.Restacking{Target: gitRepo{t, f.origin}.git("rev-parse", parentBranch)}
	}
	retargetDue := func(t *testing.T, f testCrew, task Task) worker.Step {
		f.prTargets(t, task, "main")
		return worker.Retargeting{Base: parentBranch}
	}
	for name, c := range map[string]struct {
		due  func(t *testing.T, f testCrew, task Task) worker.Step
		sent func(due worker.Step) []worker.Step // the steps on record
		want []string
	}{
		"the same restack":  {restackDue, func(due worker.Step) []worker.Step { return []worker.Step{due} }, nil},
		"another restack":   {restackDue, func(worker.Step) []worker.Step { return []worker.Step{worker.Restacking{Target: "1234567"}} }, []string{"ParentMoved", "Clean", moveHandedOver}},
		"the same retarget": {retargetDue, func(due worker.Step) []worker.Step { return []worker.Step{due} }, nil},
		"a retarget, with a restack since": {retargetDue, func(due worker.Step) []worker.Step {
			return []worker.Step{due, worker.Restacking{Target: "1234567"}}
		}, []string{"BaseChanged", "Retargeted", moveHandedOver}},
		"only front matter": {restackDue, func(worker.Step) []worker.Step { return nil }, []string{"ParentMoved", "Clean", moveHandedOver}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			due := c.due(t, f, task)
			f.set(t, task, "restack_sent", gitRepo{t, f.origin}.git("rev-parse", parentBranch), "retarget_sent", parentBranch)
			for _, s := range c.sent(due) {
				f.enter(t, task, s)
			}
			f.followed(t, task, worker.WithUser{}, c.want...)
		})
	}
}

// A move to the base that isn't made again leaves nothing of its reason to the
// move made instead: a call sent to answer comments isn't told of the base.
func TestABaseMoveNotMadeAgainLeavesNoReason(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.prTargets(t, task, "main")
	f.enter(t, task, worker.Retargeting{Base: parentBranch})
	commented(t, task, 1, convo("10", "Why?"))
	if made := f.followed(t, task, worker.WithUser{}, "Comments"); made.Why != "" {
		t.Errorf("the comments' move gives the reason %q, want none", made.Why)
	}
}

// The last restack or retarget is the one recorded last, though an earlier one is
// timed after it: it came from a machine whose clock was fast, say.
func TestTheLastTargetSentGoesByTheOrderNotTheTimes(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.prTargets(t, task, "main")
	f.enter(t, task, worker.Retargeting{Base: parentBranch})
	f.enter(t, task, worker.Restacking{Target: "1234567"})
	dateAhead(t, task, 24*time.Hour, func(_ []Record, r Record) bool {
		return r.Stepped() != nil && r.Stepped().Step == worker.Retargeting{}.Name()
	})
	f.followed(t, task, worker.WithUser{}, "BaseChanged", "Retargeted", moveHandedOver)
}

// restackBlockers are what stops crew from making a restack itself, on a branch whose
// base has moved, and what the call that settles it is told it faces.
var restackBlockers = map[string]struct {
	stop  func(t *testing.T, f testCrew, base string)
	faces stopReason
}{
	"a conflict": {func(t *testing.T, f testCrew, base string) {
		f.pushFromElsewhere(t, base, "page.go", "package a // the base pages its own way\n")
	}, inConflict + ": page.go"},
	"uncommitted changes": {func(t *testing.T, f testCrew, _ string) {
		gitRepo{t, f.worktree()}.write("page.go", "package a // half done\n")
	}, uncommittedWork},
	"uncommitted changes in the way of origin's commits": {func(t *testing.T, f testCrew, _ string) {
		f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n", "theirs2.go", "package a // theirs too\n")
		gitRepo{t, f.worktree()}.write("theirs.go", "package a // half done\n")
	}, uncommittedWork},
	"a worktree off its branch": {func(t *testing.T, f testCrew, _ string) {
		gitRepo{t, f.worktree()}.git("switch", "-q", "-c", "elsewhere")
	}, offItsBranch},
	"a change made in a merge": {func(t *testing.T, f testCrew, _ string) { f.changeInAMerge(t) }, workChanged},
}

// A restack that needs judgment goes to a call, told what it faces, with the
// branch, the worktree, origin and the PR as they were.
func TestARestackThatNeedsJudgmentGoesToACall(t *testing.T) {
	for name, c := range restackBlockers {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			parentGetsCommits(t, f)
			c.stop(t, f, parentBranch)
			before, baseSHA := f.branchState(t), task.Get("base_sha")
			at := f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
			if want := parentTask + " moved, and " + string(c.faces); at.Step != "resolving-restack" || at.Why != want {
				t.Errorf("the task went to %s, told %q; want resolving-restack, told %q", at.Step, at.Why, want)
			}
			f.wantUntouched(t, task, before)
			f.wantPR(t, parentBranch)
			if task.Base() != parentBranch || task.Get("base_sha") != baseSHA {
				t.Errorf("base is %s, and base_sha %s; want both as they were", task.Base(), task.Get("base_sha"))
			}
		})
	}
}

// A restack a call settles leaves the task where a clean one does, however its base
// moved and whatever stopped crew: with the user, its own commits on the base on origin,
// its records and its PR as TestATaskWithTheUserFollowsItsParent has them. None of the
// work crew stopped at is lost, and evidence is gathered again when the task's own work
// changed.
func TestARestackACallSettledEndsWhereACleanOneDoes(t *testing.T) {
	type baseMove = func(t *testing.T, f testCrew) (onto, base string)
	aGivenBase := func(t *testing.T, f testCrew) (string, string) {
		f.otherTask(t, otherBranch)
		f.giveBase(t, Task{Doc{Path: f.path("projects", "p", "tasks", testTask+".md")}}, otherBranch)
		return f.tipOf(t, otherBranch), otherBranch
	}
	conflicts := map[string]baseMove{"a base the lead gave": aGivenBase}
	for _, m := range allParentMoves {
		conflicts[m.name] = m.move
	}
	const squashed = "a parent squash-merged from several commits"
	squashMerged := map[string]baseMove{squashed: conflicts[squashed]}

	for blocker, c := range map[string]struct {
		moves         map[string]baseMove // each blocker with one move, and a conflict with them all
		before, after func(wt gitRepo)    // what the call does before it moves the branch, and after
		own           string              // the task's commits, newest first
		holds         map[string]string   // what origin's branch holds of the work, by file
		gathers       bool                // evidence is gathered again
	}{
		"a conflict": {
			moves: conflicts,
			own:   "sort\npage", holds: map[string]string{"page.go": "package a // pages"}, gathers: true,
		},
		"uncommitted changes": {
			moves:  squashMerged,
			before: func(wt gitRepo) { wt.git("commit", "-qam", "half done") },
			own:    "half done\nsort\npage", holds: map[string]string{"page.go": "package a // half done"}, gathers: true,
		},
		"uncommitted changes in the way of origin's commits": {
			moves: squashMerged,
			before: func(wt gitRepo) {
				wt.git("add", "theirs.go")
				wt.git("commit", "-qm", "half done")
				wt.rebaseKeepingBoth("origin/" + testBranch)
			},
			own:     "half done\nfrom elsewhere to agent/task\nsort\npage",
			holds:   map[string]string{"theirs.go": "package a // half done", "theirs2.go": "package a // theirs too"},
			gathers: true,
		},
		"a worktree off its branch": {
			moves:  squashMerged,
			before: func(wt gitRepo) { wt.git("switch", "-q", testBranch) },
			own:    "sort\npage",
		},
		"a change made in a merge": {
			moves: squashMerged,
			after: func(wt gitRepo) { wt.commit("merged", "merged.go", "package a // made in the merge\n") },
			own:   "merged\nside\nsort\npage", holds: map[string]string{"merged.go": "package a // made in the merge"}, gathers: true,
		},
	} {
		for moved, move := range c.moves {
			t.Run(blocker+", "+moved, func(t *testing.T) {
				f, task, _ := handedOverOnAParent(t)
				nothingLeftRunning(t)
				old, wt := task.Get("base_sha"), gitRepo{t, f.worktree()}
				_, base := move(t, f)
				restackBlockers[blocker].stop(t, f, base)
				onto := f.tipOf(t, base)
				pushes := countPushes(t, f)
				f.enter(t, task, worker.WithUser{})
				a := takingTurns(t, func() string {
					conflict := f.toSettle(t, task)
					if c.before != nil {
						c.before(wt)
					}
					wt.settle(conflict)
					if c.after != nil {
						c.after(wt)
					}
					return returning(worker.Resolved{Head: worker.Commit(wt.git("rev-parse", "HEAD"))})
				}, gathersHere(wt))
				f.driveTurns(t, task, a)
				f.driveTurns(t, task, a) // finds nothing more to do

				steps := []string{"restacking", "resolving-restack", "handing-over", "with-user"}
				if c.gathers {
					steps = slices.Insert(steps, 3, "gathering-evidence", "handing-over")
				}
				wantSteps(t, task, steps...)
				f.wantOnOrigin(t, base)
				if n := pushes(); n != 1 {
					t.Errorf("crew pushed %d times, want once", n)
				}
				if own := wt.git("log", "--format=%s", onto+".."+testBranch); own != c.own || !holds(wt.repo, testBranch, onto) {
					t.Errorf("the branch has\n%s\nover %s; want it there, with the task's own commits:\n%s", own, base, c.own)
				}
				for file, want := range c.holds {
					if got := wt.git("show", testBranch+":"+file); got != want {
						t.Errorf("%s holds %q, want %q", file, got, want)
					}
				}
				if task.Base() != base || task.Get("base_sha") != onto || task.Get("earlier_base_shas") != old {
					t.Errorf("base %s, base_sha %s, earlier_base_shas %q; want %s, %s and %s", task.Base(), task.Get("base_sha"), task.Get("earlier_base_shas"), base, onto, old)
				}
				// The PR's body is what crew hand-over writes for the task as it is now.
				body := f.fakes.gh.PRs[0].Body
				f.fakes.gh.PRs[0].Body = ""
				f.enter(t, task, worker.HandingOver{})
				if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
					t.Fatal(err)
				}
				if next := f.fakes.gh.PRs[0].Body; body != next {
					t.Errorf("the PR's body is\n%s\nwant what the next hand-over writes:\n%s", body, next)
				}
			})
		}
	}
}

// A restack whose push origin refuses follows a parent that moves again before a
// push goes through: once origin takes it, the branch is on where the parent is
// then, with only the task's own commits.
func TestARestackWhosePushIsRefusedFollowsAParentThatMovesAgain(t *testing.T) {
	for _, m := range []parentMove{parentMoves[0], parentMoves[2]} { // new commits, a rebase
		t.Run(m.name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			old := task.Get("base_sha")
			first, _ := parentMoves[0].move(t, f)
			f.enter(t, task, worker.Restacking{})
			accept := f.refusePushes(t)
			f.driveOn(t, task)
			accept() // the hook would refuse the parent's push too
			onto, base := m.move(t, f)
			accept = f.refusePushes(t)
			f.driveOn(t, task)

			accept()
			f.driveOn(t, task)
			// The first rebase was kept though its push was refused, so there
			// are two restacks, and first is an earlier base.
			f.wantOn(t, task, onto, base, first+" "+old, 2)
			f.wantOnOrigin(t, base)
		})
	}
}

// A restack crew made while origin refused its push may meet a conflict, with origin still
// refusing as the next driver starts. The restack reaches origin before the call starts.
func TestARestackWhosePushWaitedReachesOriginBeforeACall(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	wt := gitRepo{t, f.worktree()}
	parentGetsCommits(t, f)
	f.enter(t, task, worker.WithUser{})
	var onOrigin string
	a := takingTurns(t, func() string {
		onOrigin = f.originsBranch(t)
		return f.settles(t, task)()
	})
	accept := f.refusePushes(t)
	f.driveTurns(t, task, a)
	accept()
	restacked := wt.git("rev-parse", "HEAD")

	conflictingParent(t, f)
	f.onPush(t, "[ -e refused ] && exit 0\n: >refused\nexit 1") // refuses once
	f.driveTurns(t, task, a)
	if onOrigin != restacked {
		t.Errorf("origin's branch is at %s as the call starts, want %s, where crew's restack left it\ndrive.log:\n%s", onOrigin, restacked, f.driveLog(t))
	}
}

// Wherever crew was killed in a restack, the next driver leaves what one that
// was never stopped leaves: one push, one rebase kept, and one move. The base
// check's tests have every way a parent moves around a rebase that was stopped.
func TestARestackThatWasKilledIsFinishedOnce(t *testing.T) {
	const move = `"Clean"`
	stops := []baseCheckStop{
		{name: "after the push, before the retarget", rebased: true, stop: killedAtPREdit(move)},
		{name: "before the move was written", rebased: true, stop: killedAtWrite(move)},
		{name: "before the move's commit", rebased: true, stop: func(t *testing.T, f testCrew, task Task, _, _ string) {
			f.killAt(t, move, true).drive(task)
		}},
	}
	for _, s := range baseCheckStops {
		if s.name != "after the push" { // that one is killed at a call, and a restack makes none
			stops = append(stops, s)
		}
	}
	for _, s := range stops {
		t.Run(s.name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			old, pushes := task.Get("base_sha"), countPushes(t, f)
			onto, base := parentMoves[1].move(t, f) // squash-merged into main
			f.enter(t, task, worker.Restacking{Target: onto})
			s.stop(t, f, task, onto, base)
			if to := f.driveOn(t, task); to != "handing-over" {
				t.Fatalf("the driver came to the work of %q, want handing-over", to)
			}
			began := 2 // the stopped rebase is given up, and another made
			if s.rebased {
				began = 1
			}
			f.wantOn(t, task, onto, base, old, began)
			f.wantOnOrigin(t, base)
			if n := pushes(); n != 1 {
				t.Errorf("crew pushed %d times, want once", n)
			}
			wantOneMove(t, task, "Clean")
		})
	}
}

// Wherever crew was killed in a retarget, the PR ends on the task's base, after
// one move.
func TestARetargetThatWasKilledIsFinishedOnce(t *testing.T) {
	for name, c := range map[string]struct {
		text   string
		landed bool
	}{
		"before the new base was recorded": {"\npr_base: " + parentBranch + "\n", false},
		"before the move was written":      {`"Retargeted"`, false},
		"before the move's commit":         {`"Retargeted"`, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			f.prTargets(t, task, "main")
			f.enter(t, task, worker.Retargeting{Base: parentBranch})
			f.killAt(t, c.text, c.landed).drive(task)
			if to := f.driveOn(t, task); to != "handing-over" {
				t.Fatalf("the driver came to the work of %q, want handing-over", to)
			}
			f.wantOnOrigin(t, parentBranch)
			wantOneMove(t, task, "Retargeted")
		})
	}
}

// While origin or GitHub refuses any of a step's work, the task stays at the
// step, with no call and nothing counted, however many drivers try. The first
// one they answer finishes it, with no second rebase.
func TestARestackOrARetargetWaitsForOriginAndGitHub(t *testing.T) {
	away := func(t *testing.T, f testCrew) func() {
		wt := gitRepo{t, f.worktree()}
		cutOff(wt)
		return func() { f.reconnect(wt) }
	}
	gitHubAway := func(_ *testing.T, f testCrew) func() {
		f.fakes.gh.Down = true
		return func() { f.fakes.gh.Down = false }
	}
	noEdits := func(_ *testing.T, f testCrew) func() {
		f.fakes.gh.NoEdits = true
		return func() { f.fakes.gh.NoEdits = false }
	}
	refused := func(t *testing.T, f testCrew) func() { return f.refusePushes(t) }
	for name, c := range map[string]struct {
		step   worker.Step
		refuse func(t *testing.T, f testCrew) (accept func())
		pushed bool // before the wait
	}{
		"a restack, with origin away":               {worker.Restacking{}, away, false},
		"a restack, with GitHub away":               {worker.Restacking{}, gitHubAway, false},
		"a restack, with its push refused":          {worker.Restacking{}, refused, false},
		"a restack, with its retarget refused":      {worker.Restacking{}, noEdits, true},
		"a retarget, with origin away":              {worker.Retargeting{}, away, false},
		"a retarget, with GitHub away":              {worker.Retargeting{}, gitHubAway, false},
		"a retarget, with GitHub refusing the edit": {worker.Retargeting{}, noEdits, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			old, was := task.Get("base_sha"), f.originsBranch(t)
			onto, base, waitsOn := old, parentBranch, "main"
			_, restacking := c.step.(worker.Restacking)
			if restacking {
				onto, base = parentMoves[1].move(t, f) // squash-merged into main
				waitsOn = parentBranch
			} else {
				f.prTargets(t, task, "main")
			}
			f.enter(t, task, c.step)
			accept := c.refuse(t, f)
			for range 2 {
				if to := f.driveOn(t, task); to != "" || lastStep(t, task) != c.step.Name() {
					t.Fatalf("the driver came to the work of %q, at %s; want it to wait at %s", to, lastStep(t, task), c.step.Name())
				}
			}
			f.wantPR(t, waitsOn)
			if at := f.originsBranch(t); (at != was) != c.pushed {
				t.Errorf("origin's branch is at %s, and was at %s; pushed before the wait: %v", at, was, c.pushed)
			}

			accept()
			if to := f.driveOn(t, task); to != "handing-over" {
				t.Fatalf("once they answer, the driver came to the work of %q, want handing-over; drive.log holds\n%s", to, f.driveLog(t))
			}
			if restacking {
				f.wantOn(t, task, onto, base, old, 1)
			}
			f.wantOnOrigin(t, base)
		})
	}
}

// A fault on this machine fails the driver, even while the step waits on GitHub
// too: another try would only meet the fault again.
func TestARestackFailsOnALocalFaultWhileItWaitsOnGitHub(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.prTargets(t, task, "main")
	f.fakes.gh.NoEdits = true
	f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // pushed from elsewhere\n")
	gitRepo{t, f.worktree()}.write("theirs.go", "package a // in the way\n")
	f.enter(t, task, worker.Restacking{})
	if err := f.driveWith(task, watched(t)); err == nil || !strings.Contains(err.Error(), "fast-forward") {
		t.Errorf("the driver says %v, want that it can't fast-forward the branch", err)
	}
}

// followSteps are the two steps, each with what makes its work due.
var followSteps = map[string]struct {
	step worker.Step
	due  func(t *testing.T, f testCrew, task Task)
}{
	"a restack":  {worker.Restacking{}, func(t *testing.T, f testCrew, _ Task) { parentGetsCommits(t, f) }},
	"a retarget": {worker.Retargeting{}, func(t *testing.T, f testCrew, task Task) { f.prTargets(t, task, "main") }},
}

// stepAlone runs the work of step alone, with no fetch before it (driverAt).
func (f testCrew) stepAlone(t *testing.T, task Task, step worker.Step) {
	t.Helper()
	d, place := f.driverAt(t, task, step)
	if _, err := d.advance(place); err != nil {
		t.Fatal(err)
	}
	if at := lastStep(t, task); at != "handing-over" {
		t.Fatalf("the task is at %s, want handing-over", at)
	}
}

// Neither step loses a commit: one that only origin's branch has, as it is now,
// comes here first, and one that only the branch here has reaches origin.
func TestARestackOrARetargetKeepsCommitsFromBothSides(t *testing.T) {
	for name, s := range followSteps {
		for side, commit := range commitsOnOneSide {
			t.Run(name+", "+side, func(t *testing.T) {
				f, task, _ := handedOverOnAParent(t)
				s.due(t, f, task)
				commit(t, f)
				f.stepAlone(t, task, s.step)
				if files := (gitRepo{t, f.worktree()}).git("diff", "--name-only", "origin/"+parentBranch, testBranch); files != "more.go\npage.go\nsort.go" {
					t.Errorf("over the parent the branch changes\n%s\nwant more.go, page.go and sort.go", files)
				}
				f.wantOnOrigin(t, parentBranch)
			})
		}
	}
}

// When the branch here and origin's each hold commits the other lacks, crew
// changes neither, nor the PR, and the task waits for a person. A rebase that
// would conflict starts no call meanwhile.
func TestARestackOrARetargetWaitsWhileTheBranchesDisagree(t *testing.T) {
	for name, s := range followSteps {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			s.due(t, f, task)
			conflictingParent(t, f)
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n")
			gitRepo{t, f.worktree()}.commit("ours", "ours.go", "package a // ours\n")
			before, target := f.branchState(t), f.fakes.gh.PRs[0].Base
			f.followed(t, task, s.step)
			f.wantUntouched(t, task, before)
			f.wantPR(t, target)
			if log := f.driveLog(t); !strings.Contains(log, s.step.Name()+" waits on a person: ") || !strings.Contains(log, "someone else pushed it") {
				t.Errorf("drive.log doesn't say what the task waits for:\n%s", log)
			}
		})
	}
}

// What changes once the task is at one of the two steps is followed too: the
// step does what's still its own, and the hand-over's base check the rest.
func TestARestackOrARetargetFollowsWhatChangedSince(t *testing.T) {
	// mergesWhile has the parent merge while the call hold holds is running.
	mergesWhile := func(t *testing.T, f testCrew, hold func(t *testing.T, f testCrew) (started, release func())) {
		t.Cleanup(f.changeWhile(t, hold, func() {
			if err := f.parent().SetStatus(Merged, "crew sync"); err != nil {
				t.Error(err)
			}
		}))
	}
	for name, c := range map[string]struct {
		step    worker.Step
		changes func(t *testing.T, f testCrew, task Task) (onto, base string)
		moves   []string
		rebases int
	}{
		"the parent moved again before a restack": {worker.Restacking{Target: "1234567"}, func(t *testing.T, f testCrew, _ Task) (string, string) {
			return parentMoves[0].move(t, f)
		}, []string{"Clean", moveHandedOver}, 1},
		"the parent merged before a retarget": {worker.Retargeting{Base: parentBranch}, func(t *testing.T, f testCrew, task Task) (string, string) {
			f.prTargets(t, task, "release")
			return parentMoves[1].move(t, f)
		}, []string{"Retargeted", moveHandedOver}, 1},
		"the parent merged while crew restacked": {worker.Restacking{}, func(t *testing.T, f testCrew, _ Task) (string, string) {
			parentGetsCommits(t, f)
			f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n", "parent3.go", "package a // the parent's third\n")
			mergesWhile(t, f, holdBranchRebase)
			return gitRepo{t, f.origin}.git("rev-parse", "main"), "main"
		}, []string{"Clean", moveHandedOver}, 2},
		"the parent merged while GitHub retargeted the PR": {worker.Retargeting{Base: parentBranch}, func(t *testing.T, f testCrew, task Task) (string, string) {
			f.prTargets(t, task, "release")
			f.pushFromElsewhere(t, "main", "parent.go", "package a // the parent's first\n", "parent2.go", "package a // the parent's second\n")
			mergesWhile(t, f, holdRetarget)
			return gitRepo{t, f.origin}.git("rev-parse", "main"), "main"
		}, []string{"Retargeted", moveHandedOver}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			old := task.Get("base_sha")
			onto, base := c.changes(t, f, task)
			f.followed(t, task, c.step, c.moves...)
			f.wantOn(t, task, onto, base, old, c.rebases)
			f.wantOnOrigin(t, base)
		})
	}
}

// A PR waits to be retargeted until its branch starts on the new base: before
// that, it would show the parent's commits as the task's.
func TestARetargetLeavesThePRUntilItsBranchIsOnTheBase(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentSquashMerged(t, f)
	before := f.branchState(t)
	f.stepAlone(t, task, worker.Retargeting{Base: "main"})
	f.wantPR(t, parentBranch)
	f.wantUntouched(t, task, before)
}

// A restack leaves alone a PR that already targets the branch's base.
func TestARestackLeavesAPRAlreadyOnItsBaseAlone(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	parentGetsCommits(t, f)
	f.fakes.gh.NoEdits = true // an edit would hold the restack up
	f.followed(t, task, worker.Restacking{}, "Clean")
}

// A parent abandoned once the task is at a restack leaves the branch nowhere to
// go: crew leaves it as it was, and the hand-over asks the lead for a new base.
func TestARestackWhoseParentIsAbandonedAsksTheLead(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentGetsCommits(t, f)
	if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
		t.Fatal(err)
	}
	before := f.branchState(t)
	f.followed(t, task, worker.Restacking{}, "Clean", "AskedBase")
	entered, _ := lastDriverRecord(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil && r.Stepped().Move == "Clean" })
	if want := parentTask + " was abandoned, so crew left the branch where it was"; entered.Stepped().Why != want {
		t.Errorf("the hand-over was entered because %q, want %q", entered.Stepped().Why, want)
	}
	f.wantUntouched(t, task, before)
	f.wantPR(t, parentBranch)
}

const otherBranch = "agent/other"
