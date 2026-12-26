package main

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// stackedConflict is a stacked task whose base check stopped on a conflict once move
// had moved its base, and what the call it's come to has to settle. The parent's branch
// starts on main, and holds two commits.
func stackedConflict(t *testing.T, move func(t *testing.T, f testCrew)) (testCrew, Task, gitRepo, worker.Conflict) {
	t.Helper()
	f, task := baseCheckedTask(t, true)
	move(t, f)
	f.enter(t, task, worker.Observing{})
	f.driveOn(t, task)
	return f, task, gitRepo{t, f.worktree()}, f.toSettle(t, task)
}

// roundsConflict is a handed-over task whose branch conflicts with main in a.go, and
// what the call it's come to has to settle.
func roundsConflict(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) {
	t.Helper()
	f, task, wt := mergingBase(t)
	conflictingBase(t, f)
	f.driveOn(t, task)
	return f, task, wt, f.toSettle(t, task)
}

// conflictingBase pushes a commit to main that changes prTask's a.go.
func conflictingBase(t *testing.T, f testCrew) {
	t.Helper()
	f.pushFromElsewhere(t, "main", "a.go", "package a // the base pages its own way\n")
}

// squashedDifferently squash-merges the parent, whose two commits main then holds as
// one that differs from them, and in which main pages its own way too.
func squashedDifferently(t *testing.T, f testCrew) {
	t.Helper()
	f.pushFromElsewhere(t, "main", "page.go", "package a // main pages its own way\n")
	parentSquashMerged(t, f)
	f.pushFromElsewhere(t, "main", "parent.go", "package a // main's first\n", "parent2.go", "package a // main's second\n")
}

// settle is how a call does what it was told to about the conflict c, keeping both
// sides of what conflicts. It gives back the branch's newest commit.
func (g gitRepo) settle(c worker.Conflict) string {
	g.t.Helper()
	if c.Merge {
		return g.mergeKeepingBoth(string(c.Onto))
	}
	return g.rebaseKeepingBoth("--onto", string(c.Onto), c.Leaves[0])
}

// toSettle is the conflict the task has come to.
func (f testCrew) toSettle(t *testing.T, task Task) worker.Conflict {
	t.Helper()
	place, err := driver{Crew: f.Crew, task: task}.current()
	c := unsettledConflict(place.step)
	if err != nil || c == nil {
		t.Fatalf("the task is at %+v (%v), want a step that settles a conflict", place.step, err)
	}
	return *c
}

// settles is the turn of a call that settles the conflict the task has come to.
func (f testCrew) settles(t *testing.T, task Task) func() string {
	return func() string {
		head := gitRepo{t, f.worktree()}.settle(f.toSettle(t, task))
		return returning(worker.Resolved{Head: worker.Commit(head)})
	}
}

// mergeKeepingBoth merges commit into the branch, whose a.go conflicts.
func (g gitRepo) mergeKeepingBoth(commit string) string {
	g.t.Helper()
	if gitOK(g.repo, "merge", "--no-edit", commit) {
		g.t.Fatalf("the merge of %s doesn't conflict", commit)
	}
	return g.commit("Merge the base", "a.go", "package a // pages both ways\n")
}

// rebaseKeepingBoth runs git rebase with args. The later side of a conflict wins.
func (g gitRepo) rebaseKeepingBoth(args ...string) string {
	g.t.Helper()
	g.git(append([]string{"rebase", "-q", "-X", "theirs"}, args...)...)
	return g.git("rev-parse", "HEAD")
}

// What crew checks of a call that settled a conflict: where it left the branch, and
// what it left in it. Each case gives the reasons to refuse it, with short SHAs as SHA:
// none for one that holds.
func TestCheckResolved(t *testing.T) {
	onParent := func(move func(t *testing.T, f testCrew)) func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) {
		return func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) { return stackedConflict(t, move) }
	}
	// The task's last commit has the subject, author and time of its parent's.
	alikeCommits := func(t *testing.T, f testCrew) {
		wt := gitRepo{t, f.worktree()}
		wt.git("commit", "-q", "--amend", "-C", f.tipOf(t, parentBranch))
		wt.git("push", "-qf", "origin", testBranch)
		squashedDifferently(t, f)
	}
	// The base already has the change of the task's commit that looks like its parent's.
	alikeCommitInBase := func(t *testing.T, f testCrew) {
		alikeCommits(t, f)
		f.pushFromElsewhere(t, "main", "sort.go", gitRepo{t, f.worktree()}.git("show", "HEAD:sort.go")+"\n")
	}
	// The parent was rebased, with changes, and the task's branch merged that in.
	rebasedParentMergedIn := func(t *testing.T, f testCrew) {
		wt, old := gitRepo{t, f.worktree()}, f.tipOf(t, parentBranch)
		wt.git("checkout", "-q", "--detach", old+"~2")
		for _, file := range []string{"parent.go", "parent2.go"} {
			wt.commit("reworked", file, "package a // reworked\n")
			wt.git("commit", "-q", "--amend", "-C", old)
		}
		wt.git("push", "-qf", "origin", "HEAD:"+parentBranch)
		wt.git("checkout", "-q", testBranch)
		wt.git("merge", "-q", "--no-edit", "-X", "theirs", "origin/"+parentBranch)
		wt.git("push", "-q", "origin", testBranch)
	}
	for name, c := range map[string]struct {
		stopped func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict)
		call    func(wt gitRepo, c worker.Conflict)
		why     []string
	}{
		"a merge of the base": {roundsConflict, func(wt gitRepo, c worker.Conflict) { wt.settle(c) }, nil},
		"a merge left out":    {roundsConflict, func(gitRepo, worker.Conflict) {}, []string{"the branch isn't on its base: it lacks SHA, the commit of main it has to hold"}},
		"a rebase in place of a merge": {roundsConflict, func(wt gitRepo, c worker.Conflict) {
			wt.rebaseKeepingBoth(string(c.Onto))
		}, []string{"the branch lost commits it had: it has to keep each one up to SHA"}},
		"a merge with its markers left in": {roundsConflict, func(wt gitRepo, c worker.Conflict) {
			gitOK(wt.repo, "merge", string(c.Onto))
			wt.git("commit", "-q", "-a", "--no-edit")
		}, []string{"the branch's changes hold conflict markers: a.go:1, a.go:3, a.go:5"}},
		"a merge without the commit origin has": {func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) {
			f, task, wt := mergingBase(t)
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n")
			wt.write("theirs.go", "package a // half done\n")
			wt.git("reset", "-q")
			f.driveOn(t, task)
			return f, task, wt, f.toSettle(t, task)
		}, func(wt gitRepo, c worker.Conflict) {
			wt.commit("Theirs, half done", "theirs.go", "package a // half done\n")
			wt.git("merge", "-q", "--no-edit", string(c.Onto))
		}, []string{"the branch here never held SHA, which origin's has: bring that in first"}},

		"a restack onto a parent that gained commits":    {onParent(conflictingParent), func(wt gitRepo, c worker.Conflict) { wt.settle(c) }, nil},
		"a restack onto what a parent was squashed into": {onParent(squashedDifferently), func(wt gitRepo, c worker.Conflict) { wt.settle(c) }, nil},
		"a merge of a parent that gained commits": {onParent(conflictingParent), func(wt gitRepo, c worker.Conflict) {
			wt.git("merge", "-q", "--no-edit", "-X", "ours", string(c.Onto))
		}, []string{"the branch holds merges past its base, where only the task's own commits belong: SHA (Merge commit 'SHA' into " + testBranch + ")"}},
		"a plain rebase once a parent was squashed": {onParent(squashedDifferently), func(wt gitRepo, c worker.Conflict) {
			wt.rebaseKeepingBoth(string(c.Onto))
		}, []string{"the branch holds commits past its base that aren't the task's own, or copies of them: from elsewhere; from elsewhere"}},
		"a restack of a commit made in the same second as its parent's": {onParent(alikeCommits), func(wt gitRepo, c worker.Conflict) { wt.settle(c) }, nil},
		"a parent's commit kept in place of the task's that looks like it": {onParent(alikeCommitInBase), func(wt gitRepo, c worker.Conflict) {
			wt.rebaseKeepingBoth("--onto", string(c.Onto), c.Leaves[0]+"~1")
		}, []string{"the branch holds commits past its base that aren't the task's own, or copies of them: from elsewhere"}},
		"a plain rebase of a branch that merged its rebased parent": {onParent(rebasedParentMergedIn), func(wt gitRepo, c worker.Conflict) {
			wt.rebaseKeepingBoth(string(c.Onto))
		}, []string{"the branch holds commits past its base that aren't the task's own, or copies of them: from elsewhere; from elsewhere"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt, conflict := c.stopped(t)
			c.call(wt, conflict)
			head := wt.git("rev-parse", "HEAD")
			ended := Record{Payload: &CallEnded{Head: head}}
			err := checkResolved(driver{Crew: f.Crew, task: task}, []Record{ended}, conflict, worker.Resolved{Head: worker.Commit(head)})
			got := ""
			if err != nil {
				got = regexp.MustCompile(`\b[0-9a-f]{7,40}\b`).ReplaceAllString(err.Error(), "SHA")
			}
			if want := strings.Join(c.why, "\n"); got != want {
				t.Errorf("the check says\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// Markers a file held before the call, a test's data say, are nobody's to remove.
func TestMarkersFromBeforeTheCallAreLeft(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	wt := gitRepo{t, f.worktree()}
	wt.commit("data", "data.txt", "<<<<<<< ours\n=======\n>>>>>>> theirs\n")
	was := wt.git("rev-parse", "HEAD")
	if err := noMarkersLeft(wt.repo, task.Get("base_sha"), was); err != nil {
		t.Errorf("before the call changed anything, the check says %v", err)
	}
	wt.commit("more", "more.txt", ">>>>>>> theirs\n")
	wantRefusal(t, noMarkersLeft(wt.repo, task.Get("base_sha"), was), "the branch's changes hold conflict markers: more.txt:1")
}

// conflictRound records a round saying that the task's PR conflicts with base.
func conflictRound(t *testing.T, task Task, number int, base string) {
	t.Helper()
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: number, Conflict: BaseConflict{Base: base, At: "abc1234"}}})
}

// A stacked task's round of conflict waits for its restack: its parent is never merged
// in. Once its parent has merged, the restack settles the round, with no call.
func TestAStackedTasksConflictRoundWaitsForItsRestack(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.enter(t, task, worker.WithUser{})
	conflictRound(t, task, 1, parentBranch)
	before, old := f.branchState(t), task.Get("base_sha")
	a := takingTurns(t)
	f.driveTurns(t, task, a)
	wantSteps(t, task)
	f.wantUntouched(t, task, before)

	onto, base := parentMoves[1].move(t, f)
	f.driveTurns(t, task, a)
	if len(a.started) != 0 {
		t.Errorf("crew made %d calls, want none", len(a.started))
	}
	wantSteps(t, task, "restacking", "handing-over", "with-user", "merging-base 1", "handing-over", "with-user")
	f.wantOn(t, task, onto, base, old, 1)
	f.wantOnOrigin(t, base)
}

// A return that doesn't settle the conflict is refused with every reason, and none of
// it reaches origin. The task stays where it is, so its tries count up to the limit, and
// then the lead is asked.
func TestAWrongResolutionIsRefusedUpToTheLimit(t *testing.T) {
	for name, ready := range settlings {
		t.Run(name, func(t *testing.T) {
			s := ready(t)
			wrong := func() string {
				gitRepo{t, s.f.worktree()}.commit("half", "half.go", "<<<<<<< ours\n=======\n>>>>>>> theirs\n")
				return returning(worker.Resolved{Head: s.f.toSettle(t, s.task).Was}) // where the branch was
			}
			a := takingTurns(t, slices.Repeat([]func() string{wrong}, maxTries+1)...)
			before := s.f.originsBranch(t)
			s.f.driveTurns(t, s.task, a)
			s.f.driveTurns(t, s.task, a) // finds nothing to do until the question is answered
			if after := s.f.originsBranch(t); after != before {
				t.Errorf("origin's branch moved from %s to %s, which crew refused", before, after)
			}
			if len(a.started) != maxTries {
				t.Errorf("crew made %d calls, want %d", len(a.started), maxTries)
			}
			wantSteps(t, s.task, append(s.steps[:slices.Index(s.steps, s.at.Name())+1], "blocked")...)
			for i, end := range endsOf(t, s.task, s.at) {
				for _, why := range []string{"it gives ", "the branch isn't on its base", "the branch's changes hold conflict markers"} {
					if end.Outcome != callRefused || !strings.Contains(end.Why, why) {
						t.Errorf("call %d ended %s, since\n%s\nwant it refused, with %q", i+1, end.Outcome, end.Why, why)
					}
				}
			}
		})
	}
}

// Kinds of round that wait together are taken up one at a time, the conflict first though
// crew recorded the red CI before it, each up to a hand-over and each once. The evidence
// is gathered again once the conflict is settled.
func TestAConflictAndRedCITogetherAreTakenUpOnceEach(t *testing.T) {
	nothingLeftRunning(t)
	f, task, wt := withUserTask(t)
	f.fakes.gh.Login = "crewbot"
	conflictingBase(t, f)
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: 1, RedCI: RedCI{Head: "abc1234", Checks: []string{"test"}}}})
	conflictRound(t, task, 2, "main")
	a := takingTurns(t, f.settles(t, task), gathersHere(wt), explains(flakyOn("abc1234")))
	f.driveTurns(t, task, a)
	f.driveTurns(t, task, a) // finds nothing more to take up
	if len(a.started) != 3 {
		t.Errorf("crew made %d calls, want the conflict's, the evidence's and the red CI's", len(a.started))
	}
	wantSteps(t, task, "merging-base 2", "resolving", "gathering-evidence", "handing-over", "with-user", "fixing-ci 1", "handing-over", "with-user")
}

// A settling is a task that has come to a conflict only a call can settle, where it goes
// from there up to the next step's call, and what holds of it then.
type settling struct {
	f     testCrew
	task  Task
	at    worker.Step // the step that settles it
	steps []string
	want  func()
}

// wantMovedOntoMain checks that the task's branch, which started at old, its records and
// its PR are on main now.
func (f testCrew) wantMovedOntoMain(t *testing.T, task Task, old string) func() {
	return func() {
		t.Helper()
		f.wantOn(t, task, f.originsMain(t), "main", old, restacks(t, task)) // one cut short begins again
		f.wantOnOrigin(t, "main")
	}
}

// settlings are the ways a task comes to such a conflict.
var settlings = map[string]func(t *testing.T) settling{
	"a round": func(t *testing.T) settling {
		nothingLeftRunning(t)
		f, task, wt := withUserTask(t)
		conflictingBase(t, f)
		conflictRound(t, task, 1, "main")
		before := wt.git("rev-parse", "HEAD")
		return settling{f, task, worker.Resolving{}, []string{"merging-base 1", "resolving", "gathering-evidence"}, func() {
			t.Helper()
			f.wantOnOrigin(t, "main")
			for _, commit := range []string{f.originsMain(t), before} {
				if !holds(wt.repo, "HEAD", commit) {
					t.Errorf("the branch lacks %s, of main or its own", commit)
				}
			}
		}}
	},
	"a base check": func(t *testing.T) settling {
		f, task := baseCheckedTask(t, true)
		old := task.Get("base_sha")
		squashedDifferently(t, f)
		f.enter(t, task, worker.HandingOver{})
		return settling{f, task, worker.Resolving{}, []string{"resolving", "handing-over", "gathering-evidence"}, f.wantMovedOntoMain(t, task, old)}
	},
	"a restack": func(t *testing.T) settling {
		nothingLeftRunning(t)
		f, task, _ := handedOverOnAParent(t)
		old := task.Get("base_sha")
		squashedDifferently(t, f)
		f.enter(t, task, worker.WithUser{})
		return settling{f, task, worker.ResolvingRestack{}, []string{"restacking", "resolving-restack", "handing-over", "gathering-evidence"}, f.wantMovedOntoMain(t, task, old)}
	},
}

// wantCarriedOn checks that the task went where it goes when nothing stops crew, with
// one call having settled the conflict and one push.
func (s settling) wantCarriedOn(t *testing.T, pushes int) {
	t.Helper()
	returned := 0
	for _, end := range endsOf(t, s.task, s.at) {
		if end.Outcome == callReturned {
			returned++
		}
	}
	if returned != 1 || pushes != 1 {
		t.Errorf("%d calls settled the conflict and crew pushed %d times, want one of each", returned, pushes)
	}
	wantSteps(t, s.task, s.steps...)
	s.want()
}

// Wherever crew is killed on its way through a conflict, up to the next step's call, the
// next driver carries on: no finished call runs again, and origin's branch, the task's
// base and its PR end as when nothing stopped crew.
func TestASettledConflictCarriesOnAfterAStop(t *testing.T) {
	for name, ready := range settlings {
		t.Run(name, func(t *testing.T) {
			for nth, stopped := 1, true; stopped; nth++ {
				t.Run(fmt.Sprintf("before write %d", nth), func(t *testing.T) {
					s := ready(t)
					pushes := countPushes(t, s.f)
					a := takingTurns(t, s.f.settles(t, s.task))
					writes := 0
					k := s.f.killWhen(t, func(string) bool {
						writes++
						return writes == nth && len(a.started) < 2 // up to the next step's call
					}, false)
					err := s.f.drive(s.task, a, stepPrompt)
					if stopped = k.dead; stopped {
						k.clear()
						s.f.driveTurns(t, s.task, a)
					} else if err != nil {
						t.Fatal(err)
					}
					s.wantCarriedOn(t, pushes())
				})
			}
		})
	}
}

// With origin and GitHub out of reach once the call has returned, the rest is done when
// they're back, with no second call.
func TestASettledConflictWaitsForOrigin(t *testing.T) {
	for name, ready := range settlings {
		t.Run(name, func(t *testing.T) {
			s := ready(t)
			pushes := countPushes(t, s.f)
			comeBack := func() {}
			a := takingTurns(t, func() string {
				comeBack = s.f.goAway(t)
				return s.f.settles(t, s.task)()
			})
			before := s.f.originsBranch(t)
			s.f.driveTurns(t, s.task, a)
			if after := s.f.originsBranch(t); after != before {
				t.Errorf("origin is out of reach, but its branch moved to %s", after)
			}
			comeBack()
			s.f.driveTurns(t, s.task, a)
			s.wantCarriedOn(t, pushes())
		})
	}
}

// The base may move on again while the call works, and another task's fetch bring that
// in. The branch the call put on the base as it was goes on to the new one from there,
// with no second call and none of the parent's commits.
func TestAParentThatMovesDuringTheCallIsFollowed(t *testing.T) {
	for name, move := range map[string]func(t *testing.T, f testCrew) (base string){
		"rebased": func(t *testing.T, f testCrew) string {
			parentRebased(t, f)
			return parentBranch
		},
		"squash-merged": func(t *testing.T, f testCrew) string {
			f.pushFromElsewhere(t, "main", "page.go", "package a // the parent pages its own way\n")
			parentSquashMerged(t, f)
			return "main"
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			old := task.Get("base_sha")
			conflictingParent(t, f)
			f.enter(t, task, worker.Exhaling{})
			var given, base string
			a := takingTurns(t, func() string {
				given = string(f.toSettle(t, task).Onto)
				settled := f.settles(t, task)()
				base = move(t, f)
				gitRepo{t, f.worktree()}.git("fetch", "-q", "--prune", "origin")
				return settled
			})
			f.driveTurns(t, task, a)
			wantSteps(t, task, "resolving", "exhaling")
			onto := gitRepo{t, f.origin}.git("rev-parse", base)
			f.wantOn(t, task, onto, base, given+" "+old, 2)
			f.wantOnOrigin(t, base)
		})
	}
}

// A settled conflict may meet another before anything has pushed it. It reaches origin
// before the next call starts.
func TestASettledConflictReachesOriginBeforeTheNextCall(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	conflictingParent(t, f)
	f.enter(t, task, worker.Exhaling{})
	var settled, onOrigin string
	a := takingTurns(t, func() string {
		result := f.settles(t, task)()
		settled = gitRepo{t, f.worktree()}.git("rev-parse", "HEAD")
		f.pushFromElsewhere(t, parentBranch, "page.go", "package a // the parent pages a third way\n")
		return result
	}, func() string {
		onOrigin = f.originsBranch(t)
		return f.settles(t, task)()
	})
	f.driveTurns(t, task, a)
	wantSteps(t, task, "resolving", "exhaling", "resolving", "exhaling")
	if onOrigin != settled {
		t.Errorf("origin's branch is at %s as the second call starts, want %s, what the first left\ndrive.log:\n%s", onOrigin, settled, f.driveLog(t))
	}
}

// The call is told what a person resolving the conflict by hand needs: the commit to
// bring the branch up to, where the task's own commits start, and what stopped crew.
func TestTheSettlingCallIsToldWhatItNeeds(t *testing.T) {
	for name, ready := range settlings {
		t.Run(name, func(t *testing.T) {
			s := ready(t)
			a := takingTurns(t) // the first call ends at a usage limit
			s.f.driveTurns(t, s.task, a)
			c := s.f.toSettle(t, s.task)
			how, stopped := "`git merge "+string(c.Onto)+"`", "the merge of origin/main conflicts in a.go"
			if !c.Merge {
				how, stopped = fmt.Sprintf("`git rebase --onto %s %s`", c.Onto, c.Leaves[0]), "the rebase conflicts: page.go"
			}
			for _, want := range []string{how, string(c.Was), stopped} {
				if !strings.Contains(a.started[0].Prompt, want) {
					t.Errorf("the call was told\n%s\nwant %q in it", a.started[0].Prompt, want)
				}
			}
		})
	}
}

// A call brings in the commit only origin has the way that keeps both sides' work, even
// when the branch here has gained commits of its own. The rebase it may use for that is
// onto origin's branch: only one onto the base needs --onto.
func TestTheCallIsToldHowToBringInOriginsCommits(t *testing.T) {
	for name, c := range map[string]struct {
		conflict worker.Conflict
		want     []string
	}{
		"for a merge": {worker.Conflict{Was: "was", Onto: "onto", Merge: true}, []string{
			"`git merge --ff-only origin/" + testBranch + "`, or `git merge origin/" + testBranch + "` when the branch here has commits origin's lacks",
		}},
		"for a move": {worker.Conflict{Was: "was", Onto: "onto", Leaves: []string{"aaa"}}, []string{
			"`git merge --ff-only origin/" + testBranch + "`, or `git rebase origin/" + testBranch + "` when the branch here has commits origin's lacks",
			"Don't rebase onto the base without `--onto`",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			told := conflictTold(c.conflict, testBranch)
			for _, want := range c.want {
				if !strings.Contains(told, want) {
					t.Errorf("the call is told\n%s\nwant %q in it", told, want)
				}
			}
		})
	}
}

// Where crew can't give one commit to cut the branch at, the call is told what it knows.
func TestAMoveWithNoOneCutSaysWhatIsKnown(t *testing.T) {
	for want, leaves := range map[string][]string{
		"Find the task's own commits":                                   nil,
		"None of these commits is the task's own":                       {"aaa", "bbb"},
		"`git rebase --onto` has to leave them all behind: aaa, bbb.\n": {"aaa", "bbb"},
	} {
		if told := conflictTold(worker.Conflict{Was: "was", Onto: "onto", Leaves: leaves}, testBranch); !strings.Contains(told, want) {
			t.Errorf("with %q to leave behind, the call is told\n%s\nwant %q in it", leaves, told, want)
		}
	}
}
