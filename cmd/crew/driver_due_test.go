package main

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// startsDrivers runs crew tick, and gives back the drivers it started. It fails the
// test if the tick ran crew followup or crew restack, or started, resumed, stopped or
// removed a background session.
func (f testCrew) startsDrivers(t *testing.T) []string {
	t.Helper()
	drivers := recordSteps(t)
	f.fakes.steps = nil
	said := watchTerminal(t)
	f.tick(t)
	started := strings.Count(said(), ": its driver started\n")
	waitUntil(t, "each driver ran", func() bool { return len(drivers()) >= started })
	for _, step := range f.fakes.steps {
		if command, _, _ := strings.Cut(step, " "); slices.Contains([]string{"followup", "restack"}, command) {
			t.Errorf("the tick ran crew %s", step)
		}
	}
	f.sessionsLeftAlone(t)
	return drivers()
}

// startsADriver runs crew tick, and checks that it started a driver for the task and no
// other.
func (f testCrew) startsADriver(t *testing.T, task Task) {
	t.Helper()
	if got, want := f.startsDrivers(t), []string{"drive " + task.Path}; !slices.Equal(got, want) {
		t.Fatalf("the tick started the drivers %q, want %q", got, want)
	}
}

// makesTask makes a task in a crew home of its own.
type makesTask func(t *testing.T) (testCrew, Task)

// withUser is a task that's with the user, with nothing for crew to do.
func withUser(t *testing.T) (testCrew, Task) {
	f, task, _ := withUserTask(t)
	f.set(t, task, "base_sha", f.tipOf(t, "main"))
	return f, task
}

// withARound is a task that's with the user, with a round of comments to work on.
func withARound(t *testing.T) (testCrew, Task) {
	f, task := withUser(t)
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: 1, Comments: []UserComment{convo("5", "Rename it.")}}})
	return f, task
}

// withALeftCall is a task whose driver died after its call returned.
func withALeftCall(t *testing.T) (testCrew, Task) {
	nothingLeftRunning(t)
	f, task := atStep(worker.Observing{})(t)
	f.leaveAReturnedCall(t, task, watched(t, agenttest.Returns(foundNone)), false)
	return f, task
}

// withAKeptReturn is a task whose call returned, with no move after it.
func withAKeptReturn(t *testing.T) (testCrew, Task) {
	f, task := atStep(worker.Observing{})(t)
	step, _ := lastDriverRecord(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
	call := add(t, task, Record{Payload: &Called{Step: step.ID, Role: agent.Observer, Session: "s", Host: f.Host}})
	add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callReturned, Result: []byte(foundOne)}})
	return f, task
}

// withACommit is a task from made whose branch has a commit that origin lacks.
func withACommit(made makesTask) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f, task := made(t)
		gitRepo{t, task.Worktree()}.commit("unpushed", "unpushed.txt", "a")
		return f, task
	}
}

// deleteBranch deletes the task's branch on origin, as GitHub does when its PR merges, and
// fetches that.
func (f testCrew) deleteBranch(t *testing.T) {
	t.Helper()
	gitRepo{t, f.origin}.git("branch", "-D", testBranch)
	gitRepo{t, f.repo}.git("fetch", "-q", "--prune", "origin")
}

// atStep is a task that has just entered step.
func atStep(step worker.Step) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f := newTestCrew(t, "git")
		return f, f.enter(t, implemented(t, f.task(t)), step)
	}
}

// atAStepCrewCantLoad is a task whose step this crew doesn't know.
func atAStepCrewCantLoad(t *testing.T) (testCrew, Task) {
	f, task := atStep(worker.WithUser{})(t)
	addUnchecked(t, task, Stepped{Step: "waiting", Move: "Implemented"})
	return f, task
}

// withAQuestion is a task whose worker asked a question.
func withAQuestion(t *testing.T) (testCrew, Task) {
	f := newTestCrew(t, "git")
	step := worker.AddressingObserver{}
	task := f.taskAt(t, step)
	id := opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which page?"})
	f.moves(t, task, "Asked", worker.Asked(step, id))
	return f, task
}

func withAnAnswer(t *testing.T) (testCrew, Task) {
	f, task := withAQuestion(t)
	answerOpen(t, task, "The first.")
	return f, task
}

// asksForABase is a task that waits to be given another base, since its parent was
// abandoned.
func asksForABase(t *testing.T) (testCrew, Task) {
	f, task, _ := handedOverOnAParent(t)
	parentGetsCommits(t, f)
	end(t, f.parent(), Abandoned)
	f.followed(t, task, worker.Restacking{}, "Clean", "AskedBase")
	return f, task
}

func parentMoved(t *testing.T) (testCrew, Task) {
	f, task, _ := handedOverOnAParent(t)
	parentMoves[0].move(t, f)
	return f, f.enter(t, task, worker.WithUser{})
}

// endedAs is a task from made that was merged or abandoned since.
func endedAs(to Status, made makesTask) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f, task := made(t)
		end(t, task, to)
		return f, task
	}
}

// holdAtALimit has the project's calls wait at a usage limit that the last call of
// another task, abandoned since, met.
func (f testCrew) holdAtALimit(t *testing.T) {
	t.Helper()
	other := f.enter(t, reportTask(t, f.Crew, "p", "003-limited", false), worker.Observing{})
	limited(t, f, other, agent.UsageLimit{})
	end(t, other, Abandoned)
	f.moves(t, other, "Abandon", worker.Abandoned{})
}

// A driver is due for a task it has something to do for, unless a pause or a usage limit
// holds that back.
func TestADriverIsDue(t *testing.T) {
	type due struct{ free, paused, limited bool }
	always, unlessPaused, unlessHeld, never := due{true, true, true}, due{true, false, true}, due{true, false, false}, due{}
	stopped := atStep(worker.Stop(worker.Observing{}))
	for name, c := range map[string]struct {
		task makesTask
		want due
	}{
		"a call left open": {withALeftCall, always},
		"a call left open, task stopped": {func(t *testing.T) (testCrew, Task) {
			f, task := withALeftCall(t)
			return f, f.enter(t, task, worker.Stop(worker.Observing{}))
		}, always},
		"a merge":                {endedAs(Merged, atStep(worker.WithUser{})), always},
		"an abandon":             {endedAs(Abandoned, atStep(worker.Observing{})), always},
		"a merge once stopped":   {endedAs(Merged, stopped), always},
		"a step crew can't load": {atAStepCrewCantLoad, always},

		"a restack crew was stopped in": {func(t *testing.T) (testCrew, Task) {
			f, task := baseCheckedTask(t, true)
			onto, base := parentMoves[0].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
			return f, f.enter(t, task, worker.Observing{})
		}, unlessPaused},
		"a base to record": {func(t *testing.T) (testCrew, Task) {
			f, task := withUser(t)
			f.set(t, task, "base_sha", "")
			return f, task
		}, unlessPaused},
		"another base": {func(t *testing.T) (testCrew, Task) {
			f, task, _ := handedOverOnAParent(t)
			f.enter(t, task, worker.WithUser{})
			f.giveBase(t, task, "main")
			return f, task
		}, unlessPaused},
		"a step crew does":   {atStep(worker.Restacking{}), unlessPaused},
		"a return to act on": {withAKeptReturn, unlessPaused},
		"a call to make":     {atStep(worker.Observing{}), unlessHeld},
		"a round":            {withARound, unlessHeld},
		// Only a fetch would show whether the resolution can be judged here. That's the
		// driver's to make: one made here would fail, and a limit wouldn't hold the driver.
		"a resolution to judge, whose branch isn't here": {func(t *testing.T) (testCrew, Task) {
			f, task := atStep(worker.JudgingResolution{Then: worker.GatheringEvidence{}})(t)
			f.movesHere(t, task)
			cutOff(gitRepo{t, f.repo})
			return f, task
		}, unlessHeld},
		"an answered question": {withAnAnswer, unlessHeld},

		"a commit to push, with the user": {withACommit(withUser), always},
		"a commit to push, stopped":       {withACommit(stopped), always},
		"a commit to push, with a conflict to settle": {func(t *testing.T) (testCrew, Task) {
			f, task := withUser(t)
			was := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
			f.enter(t, task, worker.Stop(worker.Resolving{Conflict: worker.Conflict{Was: worker.Commit(was)}, Then: worker.Observing{}}))
			gitRepo{t, task.Worktree()}.commit("half settled", "a.txt", "a")
			return f, task
		}, never},
		"a commit to push, on a branch someone else pushed to": {func(t *testing.T) (testCrew, Task) {
			f, task := withACommit(withUser)(t)
			f.pushFromElsewhere(t, testBranch, "b.txt", "b")
			gitRepo{t, f.repo}.git("fetch", "-q", "origin")
			return f, task
		}, never},
		"a commit to push, on a branch gone after its PR opened": {func(t *testing.T) (testCrew, Task) {
			f, task := withACommit(withUser)(t)
			f.deleteBranch(t)
			return f, task
		}, never},
		"a spike's commit": {func(t *testing.T) (testCrew, Task) {
			f, task := withACommit(atStep(worker.WithReader{}))(t)
			f.set(t, task, "kind", "spike")
			return f, task
		}, never},

		"with the user": {withUser, never},
		"with the user, on its parent": {func(t *testing.T) (testCrew, Task) {
			f, task, _ := handedOverOnAParent(t)
			return f, f.enter(t, task, worker.WithUser{})
		}, never},
		"an open question": {withAQuestion, never},
		"a split to choose": {func(t *testing.T) (testCrew, Task) {
			f, task, _ := proposed(t)
			return f, task
		}, never},
		"a base to be given": {asksForABase, never},
		"stopped":            {stopped, never},
		"delivered":          {endedAs(Merged, atStep(worker.Delivered{})), never},
		// Its cleanup, which a tick leaves for later once it starts a driver, needs none.
		"a merge at a step crew can't load": {endedAs(Merged, atAStepCrewCantLoad), never},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := c.task(t)
			isDue := func() bool {
				t.Helper()
				p, err := f.loadProject("p")
				if err != nil {
					t.Fatal(err)
				}
				return f.driverDue(p, f.branches("p"), task)
			}
			got := due{free: isDue()}
			pause(t, f, "p")
			got.paused = isDue()
			unpause(t, f, "p")
			f.holdAtALimit(t)
			got.limited = isDue()
			if got != c.want {
				t.Errorf("a driver is due %+v, want %+v", got, c.want)
			}
		})
	}
}

// For a driven task, a tick starts the driver, and nothing it does for a background
// worker (startsDrivers).
func TestTickOnlyStartsTheDriverOfADrivenTask(t *testing.T) {
	for name, made := range map[string]makesTask{
		"a parent that moved": parentMoved,
		"a call left open in a paused project": func(t *testing.T) (testCrew, Task) {
			f, task := withALeftCall(t)
			pause(t, f, "p")
			return f, task
		},
		"comments the tick reads": func(t *testing.T) (testCrew, Task) {
			f, task := withUser(t)
			f.fakes.gh.Comments = []fakeComment{{ID: 10, Login: "me", Body: "Why?", At: time.Now().Add(-time.Hour)}}
			return f, task
		},
		"its worktree not here": func(t *testing.T) (testCrew, Task) {
			f, task := atStep(worker.Observing{})(t)
			f.movesHere(t, task)
			return f, task
		},
		"no listing of the sessions": func(t *testing.T) (testCrew, Task) {
			f, task := atStep(worker.Observing{})(t)
			brokenListings[0].breaks(f.fakes)
			return f, task
		},
		"a merge, with no listing of the sessions": func(t *testing.T) (testCrew, Task) {
			f, task := atStep(worker.Observing{})(t)
			end(t, task, Merged)
			brokenListings[0].breaks(f.fakes)
			return f, task
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := made(t)
			f.startsADriver(t, task)
		})
	}
}

// A merge while the driver's call runs: the driver that runs ends it all, and the tick
// leaves the worktree to it. Once it's gone, the next tick cleans up, whatever becomes of
// the driver it starts for the last move.
func TestTickLeavesTheWorktreeOfAMergedTaskToItsDriver(t *testing.T) {
	f, task := atStep(worker.Observing{})(t)
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	end(t, task, Merged)

	said := watchTerminal(t)
	f.tick(t)
	if out, want := said(), "001-task: worktree stays: its driver is still running"; !strings.Contains(out, want) || !isDir(f.worktree()) {
		t.Errorf("crew tick says\n%s\nwant %q, and the worktree left", out, want)
	}

	held.Close()
	copies := reviewCopies(task)
	if err := os.MkdirAll(copies, 0o755); err != nil {
		t.Fatal(err)
	}
	f.startsADriver(t, task)
	if isDir(f.worktree()) || isDir(copies) {
		t.Errorf("after the tick, the worktree is here: %v, and its copies for a review: %v; want both gone", isDir(f.worktree()), isDir(copies))
	}
	f.driveTurns(t, task, takingTurns(t))
	if drivers := f.startsDrivers(t); len(drivers) > 0 {
		t.Errorf("after the last move, the tick started the drivers %q, want none", drivers)
	}
}

func TestTickStartsNoDriverBesideAnother(t *testing.T) {
	f, task := atStep(worker.Observing{})(t)
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	if drivers := f.startsDrivers(t); len(drivers) > 0 {
		t.Errorf("the tick started the drivers %q beside another, want none", drivers)
	}
	held.Close()
	f.startsADriver(t, task)
}

// A driver that records that the task's branch is on the base it was given has done all
// there is to do: the next tick starts none.
func TestTickStartsADriverOnceToSettleABase(t *testing.T) {
	f, task := withUser(t)
	f.set(t, task, "base_sha", "")
	f.startsADriver(t, task)
	f.driveTurns(t, task, takingTurns(t))
	if drivers := f.startsDrivers(t); len(drivers) > 0 {
		t.Errorf("the next tick started the drivers %q, want none", drivers)
	}
}
