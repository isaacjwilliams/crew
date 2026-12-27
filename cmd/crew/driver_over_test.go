package main

import (
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// end records that the user merged or abandoned the task.
func end(t *testing.T, task Task, to Status) {
	t.Helper()
	if err := task.SetStatus(to, "test"); err != nil {
		t.Fatal(err)
	}
}

// movesTo is a returned.next that's always next.
func movesTo(next stepMove) func(driver) (stepMove, []Payload, error) {
	return func(driver) (stepMove, []Payload, error) { return next, nil, nil }
}

// dropsReturns gives every step a reading whose work fails the test, for calls
// whose returns are to be dropped.
func dropsReturns(t *testing.T) {
	t.Helper()
	swapReading(t, func(worker.Step) reading {
		return func(json.RawMessage) (returned, error) {
			return returned{next: movesTo(stepMove{"Stop", worker.Stop(worker.Observing{})}), work: func(driver, CallEnded) error {
				t.Error("the driver did the work of a return it should drop")
				return nil
			}}, nil
		}
	})
}

// wantNoneRunning fails the test while anything of a's first call runs.
func wantNoneRunning(t *testing.T, a *watchedAgent) {
	t.Helper()
	if pids, err := a.started[0].Group.Running(); err != nil || len(pids) > 0 {
		t.Errorf("processes %v of the call still run (%v)", pids, err)
	}
}

// Once the user ends a task, its call ends with everything it started, by its
// own driver or by the next one, whether it still runs or has just returned.
// What it returned is dropped, and the task makes its last move.
func TestDriverEndsTheCallOfATaskThatsOver(t *testing.T) {
	const noReplies, noEvidence, noneTaken = `{"result":{"replies":[]}}`, `{"result":{"evidence":[]}}`, `{"result":{"taken":[],"declined":[]}}`
	for name, c := range map[string]struct {
		step    worker.Step
		returns string // what its call has returned, or "" while it runs
		died    bool   // its driver
		to      Status
		move    string
	}{
		// Answering has the machine's Merged move of its own; GatheringEvidence, which
		// also runs before there's a PR, doesn't. An abandoned task's move is the same
		// from every step, so it needs only a call that runs and one a dead driver left.
		"merged as it answers comments":                             {worker.Answering{}, "", false, Merged, "Merged"},
		"merged as it answers comments, its driver dead":            {worker.Answering{}, "", true, Merged, "Merged"},
		"merged once it answered comments":                          {worker.Answering{}, noReplies, false, Merged, "Merged"},
		"merged once it answered comments, its driver dead":         {worker.Answering{}, noReplies, true, Merged, "Merged"},
		"merged once it gathered its evidence":                      {worker.GatheringEvidence{}, noEvidence, false, Merged, "Merged"},
		"abandoned as it addresses the observer":                    {worker.AddressingObserver{}, "", false, Abandoned, "Abandon"},
		"abandoned once it addressed the observer, its driver dead": {worker.AddressingObserver{}, noneTaken, true, Abandoned, "Abandon"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			dropsReturns(t)
			task := f.taskAt(t, c.step)
			outcome := agenttest.Holds()
			if c.returns != "" {
				outcome = agenttest.Returns(c.returns)
			}
			a := watched(t, outcome)
			leaveSomething := func() { runInGroup(t, a.started[0].Group) }
			over := func() { end(t, task, c.to) }
			switch {
			case c.died:
				f.leaveACall(t, task, a, func() {
					leaveSomething()
					if c.returns != "" {
						<-a.exited
					}
				})
				over()
			case c.returns != "":
				a.during = leaveSomething
				a.exit = func(err error) error { over(); return err }
			default:
				a.during = func() { leaveSomething(); over() }
			}

			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(c.step)}})
			why := "the task was " + string(c.to)
			if ended := callEnds(t, task)[0]; ended.Why != why || ended.Result != nil {
				t.Errorf("the call ended %+v, want no result, since %s", ended, why)
			}
			wantNoneRunning(t, a)
			wantMoves(t, task, c.move)
		})
	}
}

// While crew can't end the call of a task that's over, the driver doesn't wait
// for it: it exits with the call's end not on record, and a later one tries again.
func TestDriverLeavesTheCallOfAnOverTaskItCantEnd(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	watchSoon(t)
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Holds())
	a.during = func() { end(t, task, Merged) }
	ends := endCallGroup
	t.Cleanup(func() { endCallGroup = ends; endAll(a.started[0].Group) })
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return nil, errors.New("systemd is gone") }

	if err := f.driveWith(task, a); err == nil || !strings.Contains(err.Error(), "crew couldn't end all it started: systemd is gone") {
		t.Errorf("the driver says %v, want that it couldn't end the call", err)
	}
	if ended := callEnds(t, task); len(ended) > 0 {
		t.Errorf("the call ended %+v while it still ran", ended[0])
	}
	wantMoves(t, task)

	endCallGroup = ends
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(worker.Observing{})}})
	wantNoneRunning(t, a)
	wantMoves(t, task, "Merged")
}

// A task the user ends where no call runs makes its last move at the next
// driver, with no call, whatever would hold its calls back. The move names the
// branch's head, or none once crew cleanup has removed the worktree: never the
// head of a branch of that name in the repo the driver was started in.
func TestDriverMakesTheLastMoveOfATaskWithNoCallRunning(t *testing.T) {
	at := func(step worker.Step) func(*testing.T, testCrew) Task {
		return func(t *testing.T, f testCrew) Task { return f.taskAt(t, step) }
	}
	keptReturn := func(t *testing.T, f testCrew) Task {
		task := f.taskAt(t, worker.OpeningPR{})
		openingPRDoes(t, listsPRs)
		f.fakes.gh.Down = true
		if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err != nil {
			t.Fatal(err)
		}
		return task
	}
	leftCall := func(t *testing.T, f testCrew) Task {
		task := f.taskAt(t, worker.Observing{})
		f.leaveAReturnedCall(t, task, watched(t, agenttest.Returns(foundOne)), false)
		return f.enter(t, task, worker.Stop(worker.Observing{}))
	}
	paused := func(t *testing.T, f testCrew, task Task) { pause(t, f, task.Project()) }
	atALimit := func(t *testing.T, f testCrew, _ Task) {
		limited(t, f, f.taskIn(t, "p", "002-second", worker.Observing{}), agent.UsageLimit{Until: time.Now().Add(time.Hour)})
	}
	cleanedUp := func(t *testing.T, f testCrew, _ Task) {
		if out, stays := f.cleanupWith(t, testTask); stays {
			t.Fatalf("cleanup left the worktree: %s", out)
		}
	}
	stopped, blocked := worker.Stop(worker.Observing{}), worker.Asked(worker.Observing{}, "aaaaaaaa")
	for name, c := range map[string]struct {
		place func(*testing.T, testCrew) Task
		to    Status
		then  func(*testing.T, testCrew, Task) // once the task is over
		moves []string                         // expected, not counting those that set up its place
	}{
		"waiting on a question":         {at(blocked), Merged, nil, []string{"Merged"}},
		"with a kept return":            {keptReturn, Merged, nil, []string{"Merged"}},
		"before its next call":          {at(worker.Observing{}), Abandoned, nil, []string{"Abandon"}},
		"stopped":                       {at(stopped), Abandoned, nil, []string{"Abandon"}},
		"its project paused":            {at(worker.Observing{}), Merged, paused, []string{"Merged"}},
		"its project at a usage limit":  {at(worker.Observing{}), Merged, atALimit, []string{"Merged"}},
		"merged and cleaned up":         {at(worker.Observing{}), Merged, cleanedUp, []string{"Merged"}},
		"abandoned and cleaned up":      {at(worker.Observing{}), Abandoned, cleanedUp, []string{"Abandon"}},
		"cleaned up with its call left": {leftCall, Merged, cleanedUp, []string{"dispatch", "Merged"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			elsewhere := gitRepo{t, t.TempDir()}
			elsewhere.git("init", "-q")
			elsewhere.commit("another repo's")
			elsewhere.git("branch", testBranch)
			t.Chdir(elsewhere.repo)
			task := c.place(t, f)
			head := gitRepo{t, task.Worktree()}.commit("the task's", "a.txt", "a")
			end(t, task, c.to)
			if c.then != nil {
				c.then(t, f, task)
			}
			if task.Worktree() == "" {
				head = ""
			}

			a := watched(t)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if len(a.started) > 0 {
				t.Error("the driver made a call")
			}
			wantMoves(t, task, c.moves...)
			records := recordsAfter(t, task, 0)
			if last := records[len(records)-1].Stepped(); last == nil || last.Head != head {
				t.Errorf("the last move is %+v, want it made at %q", last, head)
			}
		})
	}
}

// A task the user ends once the driver has looked where it is, but before its
// call is on record, makes its last move instead of the call.
func TestDriverStartsNoCallForATaskThatsJustOver(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t)
	err := f.drive(task, a, func(*Project, Task, worker.Caller) (string, error) {
		end(t, task, Abandoned)
		return testPrompt("observing"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls := callsMade(t, task, a); len(calls) > 0 {
		t.Errorf("the driver made the calls %q", calls)
	}
	wantMoves(t, task, "Abandon")
}

// A task the user ends while crew takes its call's return, however crew gets on
// with it, drops the return and makes its last move, and no other. Its call
// counts as cut short, and ends with everything it started.
func TestDriverMakesNoOtherMoveForATaskThatsJustOver(t *testing.T) {
	observed := stepMove{"Nothing", worker.Exhaling{}}
	for name, c := range map[string]struct {
		step   worker.Step
		result string
		take   func(end func()) returned // what crew takes from the return, calling end on the way
	}{
		"crew refuses it": {worker.Observing{}, foundNone, func(end func()) returned {
			return returned{next: movesTo(observed), stepCheck: func(driver, []Record) error { end(); return errors.New("refused") }}
		}},
		"its work fails": {worker.Observing{}, foundNone, func(end func()) returned {
			return returned{next: movesTo(observed), work: func(driver, CallEnded) error { end(); return errors.New("GitHub is down") }}
		}},
		"its work is done": {worker.Observing{}, foundNone, func(end func()) returned {
			return returned{next: movesTo(observed), work: func(driver, CallEnded) error { end(); return nil }}
		}},
		"its work is done, and a spike has concluded": {worker.Trying{}, `{"result":{"conclusion":"yes"}}`, func(end func()) returned {
			return returned{next: movesTo(stepMove{"Concluded", worker.Delivered{}}), work: func(driver, CallEnded) error { end(); return nil }}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, c.step)
			a := watched(t, agenttest.Returns(c.result))
			a.during = func() { runInGroup(t, a.started[0].Group) }
			swapReading(t, func(worker.Step) reading {
				return func(json.RawMessage) (returned, error) {
					return c.take(func() { end(t, task, Abandoned) }), nil
				}
			})

			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{{"a", callCutShort, told(c.step)}})
			wantNoneRunning(t, a)
			wantMoves(t, task, "Abandon")
		})
	}
}

// Once a task has made its last move, a driver has nothing left to do for it.
func TestDriverDoesNothingAfterTheLastMove(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	end(t, task, Merged)
	a := watched(t)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, "Merged")
	before := ledgerFiles(t, task)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("a driver after the last move changed the task's files to\n%s\nfrom\n%s", after, before)
	}
}

// Once a task is over, no driver brings back the branch GitHub deleted from
// origin, whatever work the branch here holds, and however far the driver had
// come when the task ended. What the evidence clone holds still reaches origin.
func TestDriverPushesNoBranchOnceItsTaskIsOver(t *testing.T) {
	for name, c := range map[string]struct {
		step  worker.Step
		agent *watchedAgent
		merge func(t *testing.T, a *watchedAgent, merge func()) // has merge run at its time
	}{
		"with no call": {worker.Observing{}, watched(t),
			func(_ *testing.T, _ *watchedAgent, merge func()) { merge() }},
		"while its call ran": {worker.Observing{}, watched(t, agenttest.Returns(foundOne)),
			func(_ *testing.T, a *watchedAgent, merge func()) { a.during = merge }},
		"while crew did its return's work": {worker.OpeningPR{}, watched(t, agenttest.Returns(prText)),
			func(t *testing.T, _ *watchedAgent, merge func()) {
				openingPRDoes(t, func(d driver) error { merge(); return d.branchOnOrigin() })
			}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			remote, clone := f.evidenceRepo(t)
			task := f.taskAt(t, c.step)
			var published string
			c.merge(t, c.agent, func() {
				gitRepo{t, task.Worktree()}.commit("unpushed", "a.txt", "a")
				published = clone.commit(testTask+": shot.png", "shot.png", "PNG")
				runIn(t, f.origin, "git", "branch", "-q", "-D", testBranch)
				end(t, task, Merged)
			})

			if err := f.driveWith(task, c.agent); err != nil {
				t.Fatal(err)
			}
			wantMoves(t, task, "Merged")
			if at := f.originsBranch(t); at != "" {
				t.Errorf("origin has the branch again, at %s", at)
			}
			if log := f.driveLog(t); strings.Contains(log, "the branch isn't level with origin") {
				t.Errorf("the driver still tried to bring the branch level with origin's:\n%s", log)
			}
			if at := gitOut(t, remote, "rev-parse", "main"); at != published {
				t.Errorf("the evidence repo's main is at %s, want the clone's commit %s", at, published)
			}
		})
	}
}

// A call left open on another host is cut short once its task is over too, but
// the branch here stays where it is, whatever the call pushed.
func TestDriverMovesNoBranchForAnOverTasksCallFromAnotherHost(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task, wt, started := f.leftElsewhere(t, worker.AddressingObserver{})
	f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
	end(t, task, Merged)

	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	if ended := callEnds(t, task)[0]; ended.Outcome != callCutShort || ended.Head != "" {
		t.Errorf("the call ended %+v, want it %s, with no head", ended, callCutShort)
	}
	if here := wt.git("rev-parse", "HEAD"); here != started {
		t.Errorf("the branch here is at %s, want it left at %s", here, started)
	}
	wantMoves(t, task, "Merged")
}

// takeBack has crew set take the task's abandon back to status. It leaves the
// ledger unlocked, as crew does when it exits.
func takeBack(t *testing.T, c *Crew, status Status) {
	t.Helper()
	defer c.unlock()
	if err := cmdSet(c, []string{testTask, "status", string(status)}); err != nil {
		t.Error(err)
	}
}

// An abandon the user takes back while the driver waits for the ledger lock, to
// make the last move, holds: the task stays at its step.
func TestDriverMakesNoLastMoveOnceTheAbandonIsTakenBack(t *testing.T) {
	f := newTestCrew(t, "git")
	stopped := worker.Stop(worker.Observing{})
	task := f.taskAt(t, stopped)
	end(t, task, Abandoned)
	user := f.another()
	if err := user.lock(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	f.fakes.onSleep = func(time.Duration) {
		once.Do(func() { takeBack(t, user, NeedsInput) })
	}

	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task)
	if got := task.Status(); got != NeedsInput {
		t.Errorf("the task is %s, want needs-input", got)
	}
}

// A step whose work crew gave up for an abandon is carried on with by the same
// driver, when the user has taken the abandon back by the time it gave up.
func TestDriverCarriesOnWithAStepAbandonedAndTakenBack(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.Observing{})
	var once sync.Once
	swapReading(t, func(worker.Step) reading {
		return func(json.RawMessage) (returned, error) {
			return returned{next: movesTo(stepMove{"Stop", worker.Stop(worker.Observing{})}), work: func(d driver, _ CallEnded) (err error) {
				once.Do(func() {
					end(t, task, Abandoned)
					err = d.refuseIfOver()
					takeBack(t, f.another(), Working)
				})
				return err
			}}, nil
		}
	})

	if err := f.driveWith(task, watched(t, agenttest.Returns(foundNone))); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, "Stop")
}

// What a call returned is taken, though the user abandoned the task and took that
// back before a driver came to it.
func TestDriverTakesAReturnOnceTheAbandonIsTakenBack(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.Observing{})
	swapReading(t, func(worker.Step) reading {
		return func(json.RawMessage) (returned, error) {
			return returned{next: movesTo(stepMove{"Stop", worker.Stop(worker.Observing{})})}, nil
		}
	})
	a := watched(t, agenttest.Returns(foundNone))
	f.leaveAReturnedCall(t, task, a, false)
	end(t, task, Abandoned)
	takeBack(t, f.another(), Working)

	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if ended := callEnds(t, task); len(ended) != 1 || ended[0].Outcome != callReturned {
		t.Errorf("%d calls ended, the first %s, want one, returned", len(ended), ended[0].Outcome)
	}
	wantMoves(t, task, "Stop")
}

// A call crew ends for an abandon counts as cut short, not as a try of its step,
// though the user takes the abandon back while it ends. The step's next call then
// runs, by the same driver or by the next when that one died as it ended the call.
func TestDriverCutsACallShortForAnAbandonTakenBackAsItEnds(t *testing.T) {
	for name, dies := range map[string]bool{"by its own driver": false, "its driver dead": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, agenttest.Holds(), agenttest.Returns(foundNone))
			swapReading(t, func(worker.Step) reading {
				return func(json.RawMessage) (returned, error) {
					return returned{next: movesTo(stepMove{"Stop", worker.Stop(worker.Observing{})})}, nil
				}
			})
			a.during = func() {
				runInGroup(t, a.started[0].Group)
				end(t, task, Abandoned)
				a.during = nil
			}
			ends := endCallGroup
			t.Cleanup(func() { endCallGroup = ends })
			endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
				endCallGroup = ends
				left, err := ends(g, grace)
				takeBack(t, f.another(), Working)
				if dies {
					a.left = true
					runtime.Goexit()
				}
				return left, err
			}

			if err := f.driveUntilDead(task, a); err != nil {
				t.Fatal(err)
			}
			if dies {
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
			}
			ended := callEnds(t, task)
			if len(ended) != 2 || ended[0].Outcome != callCutShort || ended[0].Why != "the task was abandoned" || ended[1].Outcome != callReturned {
				for _, e := range ended {
					t.Errorf("a call ended %s: %s", e.Outcome, e.Why)
				}
				t.Error("want one cut short since the task was abandoned, then one returned")
			}
			wantNoneRunning(t, a)
			wantMoves(t, task, "Stop")
		})
	}
}
