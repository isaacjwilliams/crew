package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// startsDrivers runs crew tick, and gives back the drivers it started. It fails the
// test when the tick did a background worker's part for a task on the machine.
func (f testCrew) startsDrivers(t *testing.T) []string {
	t.Helper()
	drivers := recordSteps(t)
	f.fakes.steps = nil
	said := watchTerminal(t)
	f.tick(t)
	started := strings.Count(said(), ": its driver started\n")
	waitUntil(t, "each driver ran", func() bool { return len(drivers()) >= started })
	for _, step := range f.fakes.steps {
		if command, _, _ := strings.Cut(step, " "); slices.Contains([]string{"followup", "nudge", "restack"}, command) {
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

// firstDone drives the task, and gives back what its driver recorded first: a move, or a
// call's start or its end. It's "" when the driver did none of them.
func (f testCrew) firstDone(t *testing.T, task Task, a *watchedAgent) string {
	t.Helper()
	before := len(recordsAfter(t, task, 0))
	f.driveTurns(t, task, a)
	for _, r := range recordsAfter(t, task, before) {
		switch {
		case r.Stepped() != nil:
			return r.Stepped().Move
		case r.Called() != nil:
			return "a call"
		case r.CallEnded() != nil:
			return "a call's end"
		}
	}
	return ""
}

// makesTask makes a task for a tick to find, in a crew home of its own.
type makesTask func(t *testing.T) (testCrew, Task)

// withUser is a task that's with the user, with nothing for crew to do.
func withUser(t *testing.T) (testCrew, Task) {
	f, task, _ := withUserTask(t)
	f.set(t, task, "base_sha", f.tipOf(t, "main"))
	return f, task
}

// withARound is a task that's with the user, with a round to work on.
func withARound(round Round) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f, task := withUser(t)
		round.Number = 1
		recordRounds(t, task, testRound{"2026-12-20 16:00", round})
		return f, task
	}
}

// aCallEnded is a task whose last call ended, with no move after it.
func aCallEnded(end CallEnded) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f := newTestCrew(t, "git")
		task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
		step, _ := lastDriverRecord(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
		end.Call = add(t, task, Record{Payload: &Called{Step: step.ID, Role: agent.Observer, Session: "s", Host: f.Host}}).ID
		add(t, task, Record{Payload: &end})
		return f, task
	}
}

// atStep is a task that has just entered step.
func atStep(step worker.Step) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f := newTestCrew(t, "git")
		return f, f.enter(t, implemented(t, f.task(t)), step)
	}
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

// changedAfter is a task from made that change was made to afterwards.
func changedAfter(made makesTask, change func(t *testing.T, f testCrew, task Task)) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f, task := made(t)
		change(t, f, task)
		return f, task
	}
}

// endedAs is a task from made that was merged or abandoned since.
func endedAs(to Status, made makesTask) makesTask {
	return changedAfter(made, func(t *testing.T, _ testCrew, task Task) { end(t, task, to) })
}

// paused is a task from made whose project was paused since.
func paused(made makesTask) makesTask {
	return changedAfter(made, func(t *testing.T, f testCrew, _ Task) { pause(t, f, "p") })
}

// underALimit is a task from made whose project a usage limit holds.
func underALimit(made makesTask) makesTask {
	return changedAfter(made, func(t *testing.T, f testCrew, _ Task) { f.holdAtALimit(t) })
}

// holdAtALimit has the project's calls wait at a usage limit that the last call of
// another task, abandoned since, met. The function it returns lifts it.
func (f testCrew) holdAtALimit(t *testing.T) (lift func()) {
	t.Helper()
	other := f.enter(t, reportTask(t, f.Crew, "p", "003-limited", false), worker.Observing{})
	limit := limited(t, f, other, agent.UsageLimit{})
	end(t, other, Abandoned)
	f.moves(t, other, "Abandon", worker.Abandoned{})
	return func() { add(t, other, Record{Payload: &LimitLifted{Limit: limit.ID}}) }
}

// A tick starts a driver for each task with a move to make, and that driver makes it.
func TestTickStartsADriverForATaskWithAMoveToMake(t *testing.T) {
	comments := withARound(Round{Comments: []UserComment{convo("5", "Rename it.")}})
	stopped := atStep(worker.Stop(worker.Observing{}))
	for name, c := range map[string]struct {
		task makesTask
		does string // what the driver does first
	}{
		"a round of comments":  {comments, "Comments"},
		"a round for red CI":   {withARound(Round{RedCI: RedCI{Head: "abc1234", Checks: []string{"lint"}}}), "CIRed"},
		"a round for conflict": {withARound(Round{Conflict: BaseConflict{Base: "main", At: "abc1234"}}), "Conflict"},
		"a review asked for":   {withARound(Round{ReviewRequests: []string{"crew review"}}), moveReviewAsked},
		"the lead's note": {func(t *testing.T) (testCrew, Task) {
			f, task := withUser(t)
			recordSteps(t) // the driver the note starts
			f.noteTo(t, task, false, "Use a set.")
			return f, task
		}, "Comments"},
		"a parent that moved": {parentMoved, "ParentMoved"},
		"another base": {func(t *testing.T) (testCrew, Task) {
			f, task, _ := handedOverOnAParent(t)
			f.enter(t, task, worker.WithUser{})
			f.giveBase(t, task, "main")
			return f, task
		}, "ParentMoved"},
		"an answered question": {withAnAnswer, moveAnswered},
		"a choice about a split": {func(t *testing.T) (testCrew, Task) {
			f, task, q := proposed(t)
			answerSplit(t, f, q, "--review")
			f.unlock()
			return f, task
		}, moveReviewAnyway},
		"a base for one that asked": {func(t *testing.T) (testCrew, Task) {
			f, task := asksForABase(t)
			f.giveBase(t, task, "main")
			answerOpen(t, task, "It's on main now.")
			return f, task
		}, moveAnswered},
		"a call cut short":            {aCallEnded(CallEnded{Outcome: callCutShort, Why: "the project is paused"}), "a call"},
		"a call that died":            {aCallEnded(CallEnded{Outcome: callDied, Why: "it was killed"}), "a call"},
		"a call that failed":          {aCallEnded(CallEnded{Outcome: callFailed, Why: "it broke"}), "a call"},
		"a call crew refused":         {aCallEnded(CallEnded{Outcome: callRefused, Why: "no result"}), "a call"},
		"a call at a lifted limit":    {aCallEnded(CallEnded{Outcome: callUsageLimited, Until: limitOver.Until}), "a call"},
		"a return with no move":       {aCallEnded(CallEnded{Outcome: callReturned, Result: []byte(foundOne)}), "Found"},
		"a step with no call yet":     {atStep(worker.Observing{}), "a call"},
		"a merge":                     {endedAs(Merged, atStep(worker.WithUser{})), "Merged"},
		"an abandon":                  {endedAs(Abandoned, atStep(worker.Observing{})), "Abandon"},
		"a merge, paused":             {paused(endedAs(Merged, atStep(worker.WithUser{}))), "Merged"},
		"an abandon, paused":          {paused(endedAs(Abandoned, atStep(worker.Observing{}))), "Abandon"},
		"a merge, at a usage limit":   {underALimit(endedAs(Merged, atStep(worker.WithUser{}))), "Merged"},
		"an abandon, at a limit":      {underALimit(endedAs(Abandoned, atStep(worker.Observing{}))), "Abandon"},
		"a merge once stopped":        {endedAs(Merged, stopped), "Merged"},
		"an abandon once stopped":     {endedAs(Abandoned, stopped), "Abandon"},
		"a return, at a usage limit":  {underALimit(aCallEnded(CallEnded{Outcome: callReturned, Result: []byte(foundOne)})), "Found"},
		"crew's own step, at a limit": {underALimit(atStep(worker.Restacking{})), "Clean"},
		"its worktree not here": {func(t *testing.T) (testCrew, Task) {
			f, task := atStep(worker.Observing{})(t)
			f.movesHere(t, task)
			return f, task
		}, "a call"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := c.task(t)
			f.startsADriver(t, task)
			if did := f.firstDone(t, task, takingTurns(t)); did != c.does {
				t.Errorf("the driver first did %q, want %q; drive.log holds\n%s", did, c.does, f.driveLog(t))
			}
		})
	}
}

// A tick starts no driver for a task that only waits, and one would have nothing to do.
func TestTickStartsNoDriverForATaskThatWaits(t *testing.T) {
	onItsParent := func(t *testing.T) (testCrew, Task) {
		f, task, _ := handedOverOnAParent(t)
		return f, f.enter(t, task, worker.WithUser{})
	}
	splitToChoose := func(t *testing.T) (testCrew, Task) {
		f, task, _ := proposed(t)
		return f, task
	}
	for name, made := range map[string]makesTask{
		"with the user":           withUser,
		"with the user, stacked":  onItsParent,
		"an open question":        withAQuestion,
		"a split to choose":       splitToChoose,
		"a base to be given":      asksForABase,
		"a split that was chosen": atStep(worker.SplitChosen{}),
		"with its reader":         atStep(worker.WithReader{}),
		"stopped":                 atStep(worker.Stop(worker.Observing{})),
		"delivered":               endedAs(Merged, atStep(worker.Delivered{})),
		"abandoned":               endedAs(Abandoned, atStep(worker.Abandoned{})),
	} {
		t.Run(name, func(t *testing.T) {
			f, task := made(t)
			if drivers := f.startsDrivers(t); len(drivers) > 0 {
				t.Errorf("the tick started the drivers %q, want none", drivers)
			}
			a := takingTurns(t)
			if did := f.firstDone(t, task, a); len(a.started) > 0 || did != "" {
				t.Errorf("a driver would have made %d calls, and first done %q; want nothing", len(a.started), did)
			}
		})
	}
}

// A pause or a usage limit holds back the driver of a task whose next move leads to a
// call, or changes its branch or PR, until it lifts.
func TestTickHoldsADriverBack(t *testing.T) {
	made := map[string]makesTask{
		"a round":        withARound(Round{Comments: []UserComment{convo("5", "Rename it.")}}),
		"a moved parent": parentMoved,
		"an answer":      withAnAnswer,
		"a call to make": atStep(worker.Observing{}),
	}
	for name, ready := range made {
		t.Run(name+", in a paused project", func(t *testing.T) {
			f, task := ready(t)
			pause(t, f, "p")
			if drivers := f.startsDrivers(t); len(drivers) > 0 {
				t.Fatalf("the tick started the drivers %q, want none", drivers)
			}
			unpause(t, f, "p")
			f.startsADriver(t, task)
		})
		if name == "a moved parent" {
			continue // crew's own restack makes no call, so a limit doesn't hold it
		}
		t.Run(name+", at a usage limit", func(t *testing.T) {
			f, task := ready(t)
			lift := f.holdAtALimit(t)
			if drivers := f.startsDrivers(t); len(drivers) > 0 {
				t.Fatalf("the tick started the drivers %q, want none", drivers)
			}
			lift()
			f.startsADriver(t, task)
		})
	}
}

// An open call whose driver died gets a driver whatever holds the task's next call: the
// driver ends the call, or takes its return, and makes no other.
func TestTickStartsADriverForACallWhoseDriverDied(t *testing.T) {
	for name, holds := range map[string]func(t *testing.T, f testCrew, task Task){
		"paused":           func(t *testing.T, f testCrew, _ Task) { pause(t, f, "p") },
		"at a usage limit": func(t *testing.T, f testCrew, _ Task) { f.holdAtALimit(t) },
		"stopped":          func(t *testing.T, f testCrew, task Task) { f.enter(t, task, worker.Stop(worker.Observing{})) },
	} {
		for outcome, call := range map[string]agenttest.Outcome{"a call that ended": agenttest.Exits(), "a call that returned": agenttest.Returns(foundNone)} {
			t.Run(name+", "+outcome, func(t *testing.T) {
				nothingLeftRunning(t)
				f := newTestCrew(t, "git")
				task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
				a := watched(t, call)
				f.leaveAReturnedCall(t, task, a, false)
				holds(t, f, task)
				f.startsADriver(t, task)

				if did := f.firstDone(t, task, a); did != "a call's end" || len(a.started) != 1 {
					t.Errorf("the driver first did %q, and the drivers made %d calls; want the call's end, and that call alone", did, len(a.started))
				}
				if drivers := f.startsDrivers(t); len(drivers) > 0 {
					t.Errorf("the next tick started the drivers %q, want none", drivers)
				}
			})
		}
	}
}

// A merge while the driver's call runs: the driver that runs ends it all, and the tick
// leaves the worktree to it. Once it's gone, a later tick cleans up.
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
	f.startsADriver(t, task)
	f.driveTurns(t, task, takingTurns(t))
	said = watchTerminal(t)
	f.tick(t)
	if out, want := said(), "001-task: merged; worktree cleaned up"; !strings.Contains(out, want) || isDir(f.worktree()) {
		t.Errorf("crew tick says\n%s\nwant %q, and the worktree gone", out, want)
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

// The background sessions have no say in a driven task's driver.
func TestTickStartsADriverWhenItCantListTheSessions(t *testing.T) {
	f, task := atStep(worker.Observing{})(t)
	brokenListings[0].breaks(f.fakes)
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

// Comments a tick finds on the PR have a driver by the end of that tick.
func TestTickStartsADriverForTheCommentsItReads(t *testing.T) {
	f, task := withUser(t)
	f.fakes.gh.Login = "me"
	f.fakes.gh.Comments = []fakeComment{{ID: 10, Login: "me", Body: "Why?", At: time.Now().Add(-time.Hour)}}
	f.startsADriver(t, task)
}

// A task crew can't read gets a driver, whose drive.log then says why.
func TestTickStartsADriverForATaskItCantRead(t *testing.T) {
	f, task := atStep(worker.WithUser{})(t)
	addUnchecked(t, task, Stepped{Step: "waiting", Move: "Implemented"})
	f.startsADriver(t, task)
}
