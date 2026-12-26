package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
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
	if to := f.driveOn(t, task); to != "resolving" {
		t.Fatalf("the driver came to the work of %q, want resolving's call", to)
	}
	return f, task, gitRepo{t, f.worktree()}, f.resolving(t, task).Conflict
}

// roundsConflict is a handed-over task whose branch conflicts with main in a.go, and
// what the call it's come to has to settle.
func roundsConflict(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) {
	t.Helper()
	f, task, wt := mergingBase(t)
	conflictingBase(t, f)
	if to := f.driveOn(t, task); to != "resolving" {
		t.Fatalf("the driver came to the work of %q, want resolving's call", to)
	}
	return f, task, wt, f.resolving(t, task).Conflict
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
	return g.rebaseKeepingBoth("--onto", string(c.Onto), string(c.Leaves[0]))
}

// settles is the turn of a call that settles the conflict the task has come to.
func (f testCrew) settles(t *testing.T, task Task) func() string {
	return func() string {
		head := gitRepo{t, f.worktree()}.settle(f.resolving(t, task).Conflict)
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
	const (
		lacksMain   = "the branch isn't on its base: it lacks SHA, the commit of main it has to hold"
		lacksParent = "the branch isn't on its base: it lacks SHA, the commit of " + parentBranch + " it has to hold"
		merged      = "the branch holds merges past its base, where only the task's own commits belong: "
	)
	round := roundsConflict
	onParent := func(move func(t *testing.T, f testCrew)) func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) {
		return func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) { return stackedConflict(t, move) }
	}
	for name, c := range map[string]struct {
		stopped func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict)
		call    func(wt gitRepo, c worker.Conflict)
		why     []string
	}{
		"a merge of the base": {round, func(wt gitRepo, c worker.Conflict) { wt.settle(c) }, nil},
		"a merge left out":    {round, func(gitRepo, worker.Conflict) {}, []string{lacksMain}},
		"a rebase in place of a merge": {round, func(wt gitRepo, c worker.Conflict) {
			wt.rebaseKeepingBoth(string(c.Onto))
		}, []string{"the branch lost commits it had: it has to keep each one up to SHA"}},
		"a merge with its markers left in": {round, func(wt gitRepo, c worker.Conflict) {
			gitOK(wt.repo, "merge", string(c.Onto))
			wt.git("commit", "-q", "-a", "--no-edit")
		}, []string{"the branch's changes hold conflict markers: a.go:1, a.go:3, a.go:5"}},
		"a merge without the commit origin has": {func(t *testing.T) (testCrew, Task, gitRepo, worker.Conflict) {
			f, task, wt := mergingBase(t)
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n")
			wt.write("theirs.go", "package a // half done\n")
			wt.git("reset", "-q")
			f.driveOn(t, task)
			return f, task, wt, f.resolving(t, task).Conflict
		}, func(wt gitRepo, c worker.Conflict) {
			wt.commit("Theirs, half done", "theirs.go", "package a // half done\n")
			wt.git("merge", "-q", "--no-edit", string(c.Onto))
		}, []string{"the branch here never held SHA, which origin's has: bring that in first"}},

		"a restack onto a parent that gained commits": {onParent(conflictingParent), func(wt gitRepo, c worker.Conflict) { wt.settle(c) }, nil},
		"a restack onto what a parent was squashed into": {onParent(squashedDifferently), func(wt gitRepo, c worker.Conflict) {
			wt.settle(c)
		}, nil},
		"a restack left out": {onParent(conflictingParent), func(gitRepo, worker.Conflict) {}, []string{lacksParent}},
		"a merge of a parent that gained commits": {onParent(conflictingParent), func(wt gitRepo, c worker.Conflict) {
			wt.git("merge", "-q", "--no-edit", "-X", "ours", string(c.Onto))
		}, []string{merged + "SHA (Merge commit 'SHA' into " + testBranch + ")"}},
		"a plain rebase once a parent was squashed": {onParent(squashedDifferently), func(wt gitRepo, c worker.Conflict) {
			wt.rebaseKeepingBoth(string(c.Onto))
		}, []string{"the branch holds commits past its base that aren't the task's own, or copies of them: from elsewhere; from elsewhere"}},
		"a merge once a parent was squashed": {onParent(squashedDifferently), func(wt gitRepo, c worker.Conflict) {
			wt.git("merge", "-q", "--no-edit", "-X", "ours", string(c.Onto))
		}, []string{merged + "SHA (Merge commit 'SHA' into " + testBranch + ")",
			"the branch holds commits past its base that aren't the task's own, or copies of them: from elsewhere; from elsewhere"}},
		"markers left while the restack is left out": {onParent(conflictingParent), func(wt gitRepo, _ worker.Conflict) {
			wt.commit("half", "half.go", "<<<<<<< ours\n=======\n>>>>>>> theirs\n")
		}, []string{lacksParent, "the branch's changes hold conflict markers: half.go:1, half.go:2, half.go:3"}},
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

// conflicts is withUserTask's, whose PR has stopped merging into main since move
// changed main: crew catch-up has recorded the round.
func conflicts(t *testing.T, move func(t *testing.T, f testCrew)) (testCrew, Task, gitRepo) {
	t.Helper()
	nothingLeftRunning(t)
	f, task, wt := withUserTask(t)
	move(t, f)
	conflictRound(t, task, 1, "main")
	return f, task, wt
}

// conflictRound records a round saying that the task's PR conflicts with base.
func conflictRound(t *testing.T, task Task, number int, base string) {
	t.Helper()
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: number, Conflict: BaseConflict{Base: base, At: "abc1234"}}})
}

// wantSettledRound checks that the branch here and origin's are one commit, which holds
// main's newest one and before, and that a hand-over followed.
func (f testCrew) wantSettledRound(t *testing.T, task Task, before string) {
	t.Helper()
	f.wantOnOrigin(t, "main")
	for what, commit := range map[string]string{"main's newest commit": f.originsMain(t), "the commits it had": before} {
		if !holds(f.worktree(), "HEAD", commit) {
			t.Errorf("the branch lacks %s", what)
		}
	}
	if at := lastStep(t, task); at != "with-user" {
		t.Errorf("the task is at %s, want it handed over; drive.log holds\n%s", at, f.driveLog(t))
	}
}

// A round of conflict that git merges cleanly takes no call, and keeps the evidence.
// One that needs a call takes one, and the evidence is gathered again after it.
func TestAConflictRoundEndsInAHandOver(t *testing.T) {
	clean := func(t *testing.T, f testCrew) { f.pushFromElsewhere(t, "main", "base.go", "package a // the base's\n") }
	for name, c := range map[string]struct {
		move  func(t *testing.T, f testCrew)
		calls int
		steps []string
	}{
		"git merges it": {clean, 0, []string{"merging-base 1", "handing-over", "with-user"}},
		"a call has to": {conflictingBase, 2, []string{"merging-base 1", "resolving", "gathering-evidence", "handing-over", "with-user"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := conflicts(t, c.move)
			before := wt.git("rev-parse", "HEAD")
			a := takingTurns(t, f.settles(t, task), gathersHere(wt))
			f.driveTurns(t, task, a)
			f.driveTurns(t, task, a) // finds nothing more to take up
			if len(a.started) != c.calls {
				t.Errorf("crew made %d calls, want %d", len(a.started), c.calls)
			}
			wantSteps(t, task, c.steps...)
			f.wantSettledRound(t, task, before)
		})
	}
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

// A return that doesn't settle the conflict is refused with every reason, which the next
// call is told. The task stays where it is, so its tries count up to the limit, and then
// the lead is asked. Each case's wrong turn is one crew has to refuse.
func TestAWrongResolutionIsRefusedUpToTheLimit(t *testing.T) {
	for name, c := range map[string]struct {
		ready func(t *testing.T) (testCrew, Task)
		wrong func(wt gitRepo, c worker.Conflict)
		whys  []string
		steps []string
	}{
		"a round": {
			func(t *testing.T) (testCrew, Task) {
				f, task, _ := conflicts(t, conflictingBase)
				return f, task
			},
			func(wt gitRepo, _ worker.Conflict) {
				wt.commit("half", "half.go", "<<<<<<< ours\n=======\n>>>>>>> theirs\n")
			},
			[]string{"it gives ", "the branch isn't on its base", "the branch's changes hold conflict markers"},
			[]string{"merging-base 1", "resolving", "blocked"},
		},
		"a base check": {
			func(t *testing.T) (testCrew, Task) {
				f, task := baseCheckedTask(t, true)
				conflictingParent(t, f)
				f.enter(t, task, worker.HandingOver{})
				return f, task
			},
			func(wt gitRepo, c worker.Conflict) {
				wt.commit("more", "more.go", "package a\n")
				gitOK(wt.repo, "merge", "-q", "--no-edit", "-X", "ours", string(c.Onto))
			},
			[]string{"it gives ", "the branch holds merges past its base"},
			[]string{"resolving", "blocked"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := c.ready(t)
			wrong := func() string {
				conflict := f.resolving(t, task).Conflict
				c.wrong(gitRepo{t, f.worktree()}, conflict)
				return returning(worker.Resolved{Head: conflict.Was}) // where the branch was
			}
			a := takingTurns(t, slices.Repeat([]func() string{wrong}, maxTries+1)...)
			f.driveTurns(t, task, a)
			f.driveTurns(t, task, a) // it waits for the answer
			if len(a.started) != maxTries {
				t.Errorf("crew made %d calls, want %d", len(a.started), maxTries)
			}
			wantSteps(t, task, c.steps...)
			ends := endsOf(t, task, worker.Resolving{})
			for i, end := range ends {
				for _, why := range c.whys {
					if end.Outcome != callRefused || !strings.Contains(end.Why, why) {
						t.Errorf("call %d ended %s, since\n%s\nwant it refused, with %q", i+1, end.Outcome, end.Why, why)
					}
				}
				if i+1 < len(a.started) && !strings.Contains(a.started[i+1].Prompt, end.Why) {
					t.Errorf("call %d isn't told why the one before was refused:\n%s", i+2, a.started[i+1].Prompt)
				}
			}
		})
	}
}

// Kinds of round that wait together are taken up one at a time, the conflict first,
// each up to a hand-over and each once, whichever crew recorded first.
func TestAConflictAndRedCITogetherAreTakenUpOnceEach(t *testing.T) {
	conflict := func(t *testing.T, f testCrew, task Task, number int) { conflictRound(t, task, number, "main") }
	red := func(t *testing.T, _ testCrew, task Task, number int) {
		recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: number, RedCI: RedCI{Head: "abc1234", Checks: []string{"test"}}}})
	}
	for name, c := range map[string]struct {
		first, second func(t *testing.T, f testCrew, task Task, number int)
		conflict, red string
	}{
		"the conflict first": {conflict, red, "merging-base 1", "fixing-ci 2"},
		"the red CI first":   {red, conflict, "merging-base 2", "fixing-ci 1"},
	} {
		t.Run(name, func(t *testing.T) {
			nothingLeftRunning(t)
			f, task, wt := withUserTask(t)
			f.fakes.gh.Login = "crewbot"
			conflictingBase(t, f)
			c.first(t, f, task, 1)
			c.second(t, f, task, 2)
			a := takingTurns(t, f.settles(t, task), gathersHere(wt), explains(flakyOn("abc1234")))
			f.driveTurns(t, task, a)
			f.driveTurns(t, task, a) // finds nothing more to take up
			if len(a.started) != 3 {
				t.Errorf("crew made %d calls, want the conflict's, the evidence's and the red CI's", len(a.started))
			}
			wantSteps(t, task, c.conflict, "resolving", "gathering-evidence", "handing-over", "with-user", c.red, "handing-over", "with-user")
		})
	}
}

// A round whose call asks a question goes on with the answer, and is taken up once.
func TestAConflictRoundsQuestionIsAnsweredOnce(t *testing.T) {
	f, task, wt := conflicts(t, conflictingBase)
	before := wt.git("rev-parse", "HEAD")
	a := takingTurns(t, func() string { return asks }, f.settles(t, task), gathersHere(wt))
	f.driveTurns(t, task, a)
	answerOpen(t, task, "Drop it.")
	f.driveTurns(t, task, a)
	if len(a.started) != 3 || !strings.Contains(a.started[1].Prompt, "Drop it.") {
		t.Fatalf("crew made %d calls, want three, the second told the answer", len(a.started))
	}
	wantSteps(t, task, "merging-base 1", "resolving", "blocked", "resolving", "gathering-evidence", "handing-over", "with-user")
	f.wantSettledRound(t, task, before)
}

// A settling is a task that has come to a conflict only a call can settle, where it goes
// from there up to the next step's call, and what holds of it then.
type settling struct {
	f     testCrew
	task  Task
	steps []string
	want  func()
}

// settlings are the two ways a task comes to such a conflict.
var settlings = map[string]func(t *testing.T) settling{
	"a round": func(t *testing.T) settling {
		f, task, wt := conflicts(t, conflictingBase)
		before := wt.git("rev-parse", "HEAD")
		return settling{f, task, []string{"merging-base 1", "resolving", "gathering-evidence"}, func() {
			t.Helper()
			f.wantOnOrigin(t, "main")
			if !holds(wt.repo, "HEAD", f.originsMain(t)) || !holds(wt.repo, "HEAD", before) {
				t.Error("the branch lacks its base's newest commit, or one it had")
			}
		}}
	},
	"a base check": func(t *testing.T) settling {
		f, task := baseCheckedTask(t, true)
		old := task.Get("base_sha")
		squashedDifferently(t, f)
		f.enter(t, task, worker.HandingOver{})
		return settling{f, task, []string{"resolving", "handing-over", "gathering-evidence"}, func() {
			t.Helper()
			f.wantOn(t, task, f.originsMain(t), "main", old, restacks(t, task)) // one cut short begins again
			f.wantOnOrigin(t, "main")
		}}
	},
}

// wantCarriedOn checks that the task went where it goes when nothing stops crew, with
// one call having settled the conflict and one push.
func (s settling) wantCarriedOn(t *testing.T, pushes int) {
	t.Helper()
	returned := 0
	for _, end := range endsOf(t, s.task, worker.Resolving{}) {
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
					k := s.f.killBeforeWrite(t, a, nth)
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

// killBeforeWrite has crew killed just before its nth write to the ledger, unless a's
// second call has started by then.
func (f testCrew) killBeforeWrite(t *testing.T, a *watchedAgent, nth int) *kill {
	k, writes := &kill{f: f, t: t}, 0
	t.Cleanup(func() { rename = os.Rename })
	rename = func(old, new string) error {
		if writes++; writes == nth && len(a.started) < 2 {
			k.now()
		}
		if k.dead {
			return errors.New("crew was killed")
		}
		return os.Rename(old, new)
	}
	return k
}

// A call that was at work when its driver died is carried on by the step's next call,
// which is told of the conflict again and that one was cut short.
func TestACutShortSettlingIsCarriedOn(t *testing.T) {
	for name, ready := range settlings {
		t.Run(name, func(t *testing.T) {
			nothingLeftRunning(t)
			s := ready(t)
			pushes := countPushes(t, s.f)
			a := watched(t, agenttest.Exits())
			a.during = func() {
				a.call.CloseInput()
				<-a.exited
				runtime.Goexit()
			}
			s.f.driveUntilDead(s.task, a)
			a.left = true
			told := conflictTold(s.f.resolving(t, s.task).Conflict, testBranch)
			a.starting = func(agent.Spec) error {
				if len(a.started) == 1 {
					a.Then(agenttest.Returns(s.f.settles(t, s.task)()))
				} else {
					a.Then(agenttest.EndsWith(limitOver))
				}
				return nil
			}
			s.f.driveTurns(t, s.task, a)
			for _, want := range []string{told, cutShortTold} {
				if !strings.Contains(a.started[1].Prompt, want) {
					t.Errorf("the next call was told\n%s\nwant %q in it", a.started[1].Prompt, want)
				}
			}
			s.wantCarriedOn(t, pushes())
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
				given = string(f.resolving(t, task).Conflict.Onto)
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

// The call is told what a person resolving the conflict by hand needs: the commit to
// bring the branch up to, where the task's own commits start, and what stopped crew.
func TestTheSettlingCallIsToldWhatItNeeds(t *testing.T) {
	for name, ready := range settlings {
		t.Run(name, func(t *testing.T) {
			s := ready(t)
			var c worker.Conflict
			a := takingTurns(t, func() string {
				c = s.f.resolving(t, s.task).Conflict
				return s.f.settles(t, s.task)()
			})
			s.f.driveTurns(t, s.task, a)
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

// Where crew can't give one commit to cut the branch at, the call is told what it knows.
func TestAMoveWithNoOneCutSaysWhatIsKnown(t *testing.T) {
	for want, leaves := range map[string][]worker.Commit{
		"Find the task's own commits":                                   nil,
		"None of these commits is the task's own":                       {"aaa", "bbb"},
		"`git rebase --onto` has to leave them all behind: aaa, bbb.\n": {"aaa", "bbb"},
	} {
		if told := conflictTold(worker.Conflict{Was: "was", Onto: "onto", Leaves: leaves}, testBranch); !strings.Contains(told, want) {
			t.Errorf("with %q to leave behind, the call is told\n%s\nwant %q in it", leaves, told, want)
		}
	}
}
