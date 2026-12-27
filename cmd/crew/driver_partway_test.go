package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A refusal goes on record before the next call, so a driver that stops between
// the two leaves the next driver to make that call: in the refused call's
// session, a side call's too, and told every reason.
func TestDriverMakesTheCallAfterAnotherDriversRefusal(t *testing.T) {
	for _, c := range []struct {
		step worker.Step
		why  string
	}{
		{worker.AddressingObserver{}, noResultDirty},
		{worker.Observing{}, noResult}, // it isn't answerable for the worktree
	} {
		t.Run(c.step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step)
			a := watched(t, agenttest.GivesUp(""), agenttest.Returns(asks))
			left := filepath.Join(task.Worktree(), "left.txt")
			a.starting = func(agent.Spec) error { return os.WriteFile(left, nil, 0o644) }
			// The writes are the first call, its end, then the next call.
			failWrite(t, task.RecordsPath(), 3)
			if err := f.driveWith(task, a); err == nil || len(a.started) != 1 {
				t.Fatalf("the first driver made %d calls and says %v, want it stopped after one", len(a.started), err)
			}
			a.starting = func(agent.Spec) error { return os.Remove(left) }
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callRefused, told(c.step)},
				{"a", callReturned, refusalTold(c.why)},
			})
		})
	}
}

// callEnds are how the task's calls ended, oldest first.
func callEnds(t *testing.T, task Task) []*CallEnded {
	t.Helper()
	var ends []*CallEnded
	for _, r := range recordsAfter(t, task, 0) {
		if e := r.CallEnded(); e != nil {
			ends = append(ends, e)
		}
	}
	return ends
}

// driveUntilDead drives the task with a driver that dies on its way, where the
// test has it call runtime.Goexit. It gives back driveWith's error, or nil when
// the driver died. When the test fails while the driver runs, it stops the test:
// a t.Fatal there ends only the driver.
func (f testCrew) driveUntilDead(task Task, a *watchedAgent) (err error) {
	dead := make(chan struct{})
	go func() {
		defer close(dead)
		err = f.driveWith(task, a)
	}()
	<-dead
	if a.t.Failed() {
		a.t.FailNow()
	}
	return err
}

// leaveACall has a driver make the task's first call and die while it runs,
// after meanwhile. The call's input closes with its driver.
func (f testCrew) leaveACall(t *testing.T, task Task, a *watchedAgent, meanwhile func()) {
	t.Helper()
	a.leavesNextCall(meanwhile)
	f.driveUntilDead(task, a)
	onlyStarted(t, task)
}

// leavesNextCall has the driver of the next call to run die while it does, after
// meanwhile. Drive it with driveUntilDead.
func (a *watchedAgent) leavesNextCall(meanwhile func()) {
	a.during = func() { a.diesNow(meanwhile) }
}

// diesNow has the driver that runs the newest call die, after meanwhile.
func (a *watchedAgent) diesNow(meanwhile func()) {
	a.call.CloseInput()
	meanwhile()
	a.left = true
	runtime.Goexit()
}

// stopAndRelease has the user stop the task at the step it's in, and release it
// there once a driver has ended any call of the step that was left running.
func (f testCrew) stopAndRelease(t *testing.T, task Task, a *watchedAgent) {
	t.Helper()
	_, at, err := stepIn(recordsAfter(t, task, 0))
	step, calls := at.(worker.Caller)
	if err != nil || !calls {
		t.Fatalf("the task is at %+v (%v), want a step with a call to stop", at, err)
	}
	f.moves(t, task, moveStop, worker.Stop(step))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	f.moves(t, task, moveReleased, step)
}

// leaveAReturnedCall is leaveACall with a driver that dies once the call has
// returned and, unless stillWorks, exited.
func (f testCrew) leaveAReturnedCall(t *testing.T, task Task, a *watchedAgent, stillWorks bool) {
	t.Helper()
	f.leaveACall(t, task, a, func() {
		if !stillWorks {
			<-a.exited
			return
		}
		a.waitUntilReturned(t)
	})
}

// waitUntilReturned waits until the agent's first call has returned, whether or not
// it still works.
func (a *watchedAgent) waitUntilReturned(t *testing.T) {
	t.Helper()
	waitUntil(t, "the call returned", func() bool {
		var said callOutput
		said.read(a.Fake, a.started[0], nil)
		return said.last != nil
	})
}

// wantMoves checks the moves on the task's records since it entered its step.
func wantMoves(t *testing.T, task Task, want ...string) {
	t.Helper()
	var got []string
	for _, r := range recordsAfter(t, task, 1) {
		if s := r.Stepped(); s != nil {
			got = append(got, s.Move)
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the task made the moves %q, want %q", got, want)
	}
}

// watchSoon has the driver look at a call it only watches as often as a test
// can wait for, and take it to be over as soon.
func watchSoon(t *testing.T) {
	look, settle := lookEvery, settleFor
	lookEvery, settleFor = 10*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { lookEvery, settleFor = look, settle })
}

// A call that returned before its driver died ends as it would have under that
// driver, from the return in its output: it makes its move, or its step's next
// call is made. The call itself doesn't run again.
func TestDriverTakesTheReturnOfACallAnotherLeft(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		calls   []made
		moves   []string
	}{
		"a return crew takes": {agenttest.Returns(foundOne), []made{
			{"a", callReturned, told(step)},
			{"b", callReturned, told(worker.AddressingObserver{})},
		}, []string{"Found", "Asked"}},
		"a return crew refuses": {agenttest.GivesUp(""), []made{
			{"a", callRefused, told(step)},
			{"a", callReturned, refusalTold(noResult)},
		}, []string{"Asked"}},
		"an agent's error": {agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}), []made{
			{"a", callFailed, told(step)},
			{"b", callReturned, told(step)},
		}, []string{"Asked"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, step)
			a := watched(t, c.outcome, agenttest.Returns(asks))
			f.leaveAReturnedCall(t, task, a, false)
			a.readAs = agent.Spec{}
			a.starting = func(agent.Spec) error {
				if len(a.started) == 1 && !bytes.Equal(a.readAs.Schema, a.started[0].Schema) {
					t.Errorf("the call's return was read against the schema %q, not its own", a.readAs.Schema)
				}
				return nil
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), c.calls)
			wantMoves(t, task, c.moves...)
		})
	}
}

// A call's return is read against the schema of the step the call was made in,
// wherever the task has gone since. It has none when crew can't load that step.
func TestDriverReadsACallAgainstTheStepItWasMadeIn(t *testing.T) {
	step := worker.Implementing{}
	for name, c := range map[string]struct {
		made Stepped
		want []byte
	}{
		"a step crew has":        {Stepped{Step: step.Name()}, step.Call().Schema},
		"a step crew can't load": {Stepped{Step: "retired"}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			made := Record{ID: "a", Payload: &c.made}
			call := Record{ID: "b", Payload: &Called{Step: made.ID, Role: agent.Implementer}}
			since := Record{ID: "c", Payload: &Stepped{Step: worker.Observing{}.Name()}}
			d := driver{Crew: f.Crew, task: f.taskAt(t, step)}
			if got := d.specToRead([]Record{made, call, since}, call).Schema; !bytes.Equal(got, c.want) {
				t.Errorf("the call is read against the schema %q, want %q", got, c.want)
			}
		})
	}
}

// An exhale's counts are held to what it committed under the driver that died.
func TestDriverHoldsAnExhaleAnotherLeftToItsCommits(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.Exhaling{})
	f.leaveAReturnedCall(t, task, takingTurns(t, func() string {
		gitRepo{t, task.Worktree()}.commit("simplify")
		return exhaled(1, 1, "Kept the helper.")
	}), false)
	if err := f.driveWith(task, takingTurns(t)); err != nil {
		t.Fatal(err)
	}
	if ends := endsOf(t, task, worker.Exhaling{}); len(ends) != 1 || ends[0].Outcome != callReturned {
		t.Errorf("the exhale's calls ended %+v, want its one return taken", ends)
	}
}

// While something a call started still runs, a driver that picks the call up
// makes its move from the last return, once nothing of the call is left to
// return. No call starts until nothing it started runs: a server it left, which
// never ends by itself, is ended.
func TestDriverEndsWhatAReturnedCallAnotherLeft(t *testing.T) {
	again := make(chan struct{})
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		works   bool // until again is closed
	}{
		"a server it left": {agenttest.Returns(foundOne), false},
		"background work that says nothing for a while": {agenttest.ReturnsThenAgain(foundNone, foundOne, again), true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, c.outcome, agenttest.Returns(asks))
			a.starting = func(agent.Spec) error {
				if len(a.started) > 0 {
					if pids, err := a.started[0].Group.Running(); err != nil || len(pids) > 0 {
						t.Errorf("a call started while processes %v of the last one ran (%v)", pids, err)
					}
				}
				return nil
			}
			f.leaveAReturnedCall(t, task, a, true)
			runInGroup(t, a.started[0].Group)
			// The work ends once the driver has looked at the call, quiet for long
			// enough to be over, and waited all the same.
			running, quietLooks := callGroupRunning, 0
			callGroupRunning = func(g proc.Group) ([]int, error) {
				if c.works && time.Since(lastWrote(a.started[0].Output)) > settleFor {
					if quietLooks++; quietLooks == 2 {
						close(again)
					}
				}
				return running(g)
			}
			t.Cleanup(func() { callGroupRunning = running })
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callReturned, told(worker.Observing{})},
				{"b", callReturned, told(worker.AddressingObserver{})},
			})
			wantMoves(t, task, "Found", "Asked")
			if !callEnds(t, task)[0].Exited {
				t.Error("the call's end doesn't say that it exited by itself")
			}
			log := f.driveLog(t)
			if waits := strings.Count(log, "waiting for a call another driver left"); waits > 1 || (waits == 1) != c.works {
				t.Errorf("drive.log says %d times that the driver waits for the call:\n%s", waits, log)
			}
		})
	}
}

// A call that hadn't returned when its driver died is ended, whether or not it
// still runs, then runs again: a worker call in its session, a side call afresh.
func TestDriverRunsACallAgainWhoseDriverDied(t *testing.T) {
	for name, c := range map[string]struct {
		step    worker.Step
		outcome agenttest.Outcome
		runs    bool
		session string // the next call's
		told    string // what the next call is told
	}{
		"a side call which exited":       {worker.Observing{}, agenttest.Exits(), false, "b", told(worker.Observing{})},
		"a worker call which still runs": {worker.AddressingObserver{}, agenttest.Holds(), true, "a", told(worker.AddressingObserver{}, cutShortTold)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step)
			a := watched(t, c.outcome, agenttest.Returns(asks))
			untilLeft := func() { <-a.exited }
			if c.runs {
				allowGroups(t)
				untilLeft = func() {
					endAtCleanup(t, a)
					waitForGroup(t, a.started[0].Group)
				}
			} else {
				nothingLeftRunning(t)
			}
			f.leaveACall(t, task, a, untilLeft)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callDied, told(c.step)},
				{c.session, callReturned, c.told},
			})
			if died := callEnds(t, task)[0]; !strings.HasPrefix(died.Why, "it hadn't returned when the next driver picked it up") {
				t.Errorf("the call ended %+v, want it to have died", died)
			}
			next := agenttest.Spent(len(c.told), len(asks))
			want := []map[string]agent.Spend{{}, {a.started[1].Model: next}}
			if spent := spentByCall(t, task); !sameSpends(spent, want) {
				t.Errorf("the calls' ends hold %+v, want nothing of the one that never returned: %+v", spent, want)
			}
		})
	}
}

// A call that died while it still worked runs again, even if it had returned
// once: that return wasn't its last, so it makes no move. What the call had
// spent by then is on record.
func TestDriverRunsACallAgainThatDiedAfterAReturn(t *testing.T) {
	step := worker.Observing{}
	done := make(chan struct{})
	close(done)
	// The fake writes its first turn's end, then that its work ended, that a turn
	// began, that the turn was told of the work, and that turn's end.
	for name, left := range map[string]func(lines []string) []string{ // of its output
		"in a later turn":        func(lines []string) []string { return lines[:len(lines)-1] },
		"during background work": func(lines []string) []string { return lines[:len(lines)-4] },
		// As Claude Code's output ends then: told of the work, with no turn after.
		"as its group was ended during background work": func(lines []string) []string {
			n := len(lines)
			workEnded, told := lines[n-4], lines[n-2]
			return append(lines[:n-4:n-4], told, workEnded)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, step)
			a := watched(t, agenttest.ReturnsThenAgain(foundNone, foundOne, done), agenttest.Returns(asks))
			f.leaveAReturnedCall(t, task, a, false)
			rewriteOutput(t, a.started[0].Output, left)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callDied, told(step)},
				{"b", callReturned, told(step)},
			})
			wantMoves(t, task, "Asked")
			died := callEnds(t, task)[0]
			if !strings.Contains(died.Why, errStillWorking.Error()) || died.Exited {
				t.Errorf("the call ended %+v, want it to have died while it worked", died)
			}
			want := []map[string]agent.Spend{{agent.Light: agenttest.Spent(len(testPrompt(step.Name())), len(foundNone))}}
			if spent := spentByCall(t, task)[:1]; !sameSpends(spent, want) {
				t.Errorf("the call that died spent %+v on record, want %+v", spent, want)
			}
		})
	}
}

// rewriteOutput leaves in a call's output what left makes of its lines, each an
// event, as if the call had died having written only that.
func rewriteOutput(t *testing.T, path string, left func(lines []string) []string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := left(slices.Collect(strings.Lines(string(b))))
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A driver may die between a call's record and its start. A worker call's
// session was never made, so the call that would resume it does nothing, and the
// one after it starts afresh. Only the call that never started counts as a try.
func TestDriverMakesACallThatNeverStarted(t *testing.T) {
	for step, want := range map[worker.Step][]made{
		worker.AddressingObserver{}: {
			{"a", callDied, ""},
			{"a", callCannotResume, told(worker.AddressingObserver{}, cutShortTold)},
			{"b", callReturned, told(worker.AddressingObserver{}, cutShortTold)},
		},
		worker.Observing{}: {
			{"a", callDied, ""},
			{"b", callReturned, told(worker.Observing{})},
		},
	} {
		t.Run(step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, step)
			a := watched(t, agenttest.Returns(asks))
			a.starting = func(agent.Spec) error { runtime.Goexit(); return nil }
			f.driveUntilDead(task, a)
			onlyStarted(t, task)
			a.starting = nil
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), want)
			records := recordsAfter(t, task, 0)
			if tried := triesAt(records, records[0], reviewRange{}); tried.count != 1 {
				t.Errorf("the calls count as %d tries, want 1", tried.count)
			}
		})
	}
}

// A call crew couldn't end, or whose processes it couldn't list, stays with no
// end on record. The first driver that can do both picks it up.
func TestDriverPicksUpACallOnceItCanEndIt(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		cant    func()
		why     string
		calls   []made
	}{
		"a call that won't end": {agenttest.Exits(), func() {
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil }
		}, "crew couldn't end all it started: processes [42] still run", []made{
			{"a", callDied, told(step)},
			{"b", callReturned, told(step)},
		}},
		"a returned call whose processes can't be listed": {agenttest.Returns(asks), func() {
			callGroupRunning = func(proc.Group) ([]int, error) { return nil, errors.New("systemd is gone") }
		}, "crew couldn't end all it started: systemd is gone", []made{
			{"a", callReturned, told(step)},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, step)
			a := watched(t, c.outcome, agenttest.Returns(asks))
			f.leaveACall(t, task, a, func() { <-a.exited })
			c.cant()
			err := f.driveWith(task, a)
			if want := "with no end on record for its call " + onlyStarted(t, task) + ", since " + c.why; err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("the driver says %v, want it to end %s", err, want)
			}
			nothingLeftRunning(t)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), c.calls)
		})
	}
}

// A driver stopped again while it picks a call up, wherever it was, leaves the
// next one to end in the same place: one end on record for the call, and one
// move. Only the step's own work may be done twice.
func TestDriverPicksUpACallAnotherWasPickingUp(t *testing.T) {
	step := worker.OpeningPR{}
	returned := []made{{"a", callReturned, told(step)}}
	reran := []made{{"a", callDied, told(step)}, {"a", callReturned, told(step, cutShortTold)}}
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		stop    string // what the second driver does last
		calls   []made
	}{
		"a returned call, before it's ended":     {agenttest.Returns(prText), "look", returned},
		"a returned call, once it's ended":       {agenttest.Returns(prText), "end", returned},
		"a returned call, after its step's work": {agenttest.Returns(prText), "work", returned},
		"a call that died, before it's ended":    {agenttest.Exits(), "look", reran},
		"a call that died, once it's ended":      {agenttest.Exits(), "end", reran},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			last := "" // what the driver to stop does last
			stopAfter := func(did string) {
				if did == last {
					last = ""
					runtime.Goexit()
				}
			}
			callGroupRunning = func(proc.Group) ([]int, error) { stopAfter("look"); return nil, nil }
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { stopAfter("end"); return nil, nil }
			openingPRDoes(t, func(driver) error { stopAfter("work"); return nil })
			task := f.taskAt(t, step)
			a := watched(t, c.outcome, agenttest.Returns(prText))
			f.leaveACall(t, task, a, func() { <-a.exited })

			last = c.stop
			f.driveUntilDead(task, a)
			onlyStarted(t, task)
			if last != "" {
				t.Fatalf("the second driver never got to its %s", last)
			}

			if err := f.driveWith(task, a); err == nil || err.Error() != cantRunReviewing {
				t.Errorf("the third driver says %v, want %s", err, cantRunReviewing)
			}
			wantMade(t, callsMade(t, task, a), c.calls)
			if ends := callEnds(t, task); len(ends) != len(c.calls) {
				t.Errorf("%d ends are on record for %d calls", len(ends), len(c.calls))
			}
			wantMoves(t, task, "Opened")
		})
	}
}

// A driver may find a call left open that isn't to run again for now: its
// project is paused or its task is over, even while the driver waits for the
// call, or the user had stopped the task. It ends the call, and starts none. Only
// what a call that was done returned still makes its move, and only on a pause.
func TestDriverEndsACallItStartsNoneAfter(t *testing.T) {
	observing := worker.Observing{}
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	stop := func(t *testing.T, f testCrew, task Task) { f.enter(t, task, worker.Stop(observing)) }
	paused := func(t *testing.T, f testCrew, task Task) { pause(t, f, task.Project()) }
	pausedSoon := func(t *testing.T, f testCrew, task Task) {
		callGroupRunning = func(proc.Group) ([]int, error) { paused(t, f, task); return []int{42}, nil }
	}
	merged := func(t *testing.T, _ testCrew, task Task) { end(t, task, Merged) }
	mergedSoon := func(t *testing.T, f testCrew, task Task) {
		callGroupRunning = func(proc.Group) ([]int, error) { merged(t, f, task); return []int{42}, nil }
	}
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		works   bool                             // the call has returned, but works on
		then    func(*testing.T, testCrew, Task) // before the next driver starts
		want    CallEnded                        // but its call and what it cost
		moves   []string
	}{
		"its project paused": {agenttest.Exits(), false, paused,
			CallEnded{Outcome: callCutShort, Why: "the project is paused"}, nil},
		"its project paused after it returned": {agenttest.Returns(foundOne), false, paused,
			CallEnded{Outcome: callReturned, Exited: true, Result: []byte(foundOne)}, []string{"Found"}},
		"its project paused while it works on": {agenttest.ReturnsThenAgain(foundOne, foundNone, never), true, paused,
			CallEnded{Outcome: callCutShort, Why: "the project is paused"}, nil},
		"its project paused while the driver waits for it to work": {agenttest.ReturnsThenAgain(foundOne, foundNone, never), true, pausedSoon,
			CallEnded{Outcome: callCutShort, Why: "the project is paused"}, nil},
		"its project paused while the driver waits for its last words": {agenttest.Returns(foundOne), false, pausedSoon,
			CallEnded{Outcome: callReturned, Exited: true, Result: []byte(foundOne)}, []string{"Found"}},
		"its task stopped": {agenttest.Exits(), false, stop,
			CallEnded{Outcome: callStopped, Why: "the user stopped the task"}, []string{"dispatch"}},
		"its task stopped after it returned": {agenttest.Returns(foundOne), false, stop,
			CallEnded{Outcome: callStopped, Why: "the user stopped the task", Exited: true}, []string{"dispatch"}},
		"its task merged while the driver waits for it to work": {agenttest.ReturnsThenAgain(foundOne, foundNone, never), true, mergedSoon,
			CallEnded{Outcome: callCutShort, Why: "the task was merged"}, []string{"Merged"}},
		"its task stopped, then merged": {agenttest.Returns(foundOne), false,
			func(t *testing.T, f testCrew, task Task) { stop(t, f, task); merged(t, f, task) },
			CallEnded{Outcome: callCutShort, Why: "the task was merged", Exited: true}, []string{"dispatch", "Merged"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			watchSoon(t)
			if c.works {
				callGroupRunning = func(proc.Group) ([]int, error) { return []int{42}, nil }
			}
			task := f.taskAt(t, observing)
			a := watched(t, c.outcome)
			f.leaveAReturnedCall(t, task, a, c.works)
			c.then(t, f, task)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if len(a.started) != 1 {
				t.Errorf("the drivers made %d calls, want the first alone", len(a.started))
			}
			ends := callEnds(t, task)
			if len(ends) != 1 {
				t.Fatalf("the call has %d ends on record, want 1", len(ends))
			}
			c.want.Call, c.want.Turns, c.want.Usage, c.want.LastActive = ends[0].Call, ends[0].Turns, ends[0].Usage, ends[0].LastActive
			c.want.Head = gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
			if !reflect.DeepEqual(*ends[0], c.want) {
				t.Errorf("the call ended %+v, want %+v", *ends[0], c.want)
			}
			wantMoves(t, task, c.moves...)
		})
	}
}

// A call whose return is to be dropped is ended even when crew can't read what
// it wrote, so nothing goes on working for a task that's over or stopped.
func TestDriverEndsACallItCantReadWhenItsReturnIsDropped(t *testing.T) {
	observing := worker.Observing{}
	for name, c := range map[string]struct {
		then  func(testCrew, Task) // before the next driver starts
		want  CallOutcome
		moves []string
	}{
		"its task merged":  {func(_ testCrew, task Task) { end(t, task, Merged) }, callCutShort, []string{"Merged"}},
		"its task stopped": {func(f testCrew, task Task) { f.enter(t, task, worker.Stop(observing)) }, callStopped, []string{"dispatch"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			running := []int{42}
			callGroupRunning = func(proc.Group) ([]int, error) { return running, nil }
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { running = nil; return nil, nil }
			task := f.taskAt(t, observing)
			a := watched(t, agenttest.Returns(foundOne))
			f.leaveAReturnedCall(t, task, a, false)
			c.then(f, task)
			a.readErr = errors.New("permission denied")
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if running != nil {
				t.Error("the call still runs")
			}
			if ends := callEnds(t, task); len(ends) != 1 || ends[0].Outcome != c.want {
				t.Errorf("the call's ends are %+v, want one, %s", ends, c.want)
			}
			wantMoves(t, task, c.moves...)
		})
	}
}

// While a project is paused, a call crew can't read may have returned something
// that still makes its move, so it stays open until a driver can read it.
func TestDriverKeepsAPausedProjectsCallItCantRead(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundOne))
	f.leaveAReturnedCall(t, task, a, false)
	pause(t, f, task.Project())
	a.readErr = errors.New("permission denied")
	if err := f.driveWith(task, a); err == nil {
		t.Error("the driver that can't read the call exits without failing")
	}
	onlyStarted(t, task)

	a.readErr = nil
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, "Found")
}

// What a session's calls record as spent adds up to what it did spend, when
// crew picked one of them up. That call had exited by itself, so the session's
// later totals count it. When it returned only as crew went to end it, crew
// can't tell that it did, whatever still ran, so it leaves what it spent to the
// next call.
func TestDriverRecordsWhatAPickedUpCallSpent(t *testing.T) {
	step := worker.AddressingObserver{}
	first := agenttest.Spent(len(testPrompt(step.Name())), len(foundOne)) // whose result crew refuses
	second := agenttest.Spent(len(refusalTold(noResult)), len(asks))
	own := []map[string]agent.Spend{{"opus": first}, {"opus": second}}
	left := []map[string]agent.Spend{{}, {"opus": first.Plus(second)}}
	for name, c := range map[string]struct {
		late bool // it returns as crew goes to end it
		runs []int
		want []map[string]agent.Spend
	}{
		"a call that returned":                {false, nil, own},
		"a call that returns as crew ends it": {true, nil, left},
		"one that left a server too":          {true, []int{42}, left},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			callGroupRunning = func(proc.Group) ([]int, error) { return c.runs, nil }
			task := f.taskAt(t, step, "model: opus")
			a := watched(t, agenttest.Returns(foundOne), agenttest.Returns(asks))
			f.leaveAReturnedCall(t, task, a, false)
			if c.late {
				output := a.started[0].Output
				whole, _ := os.ReadFile(output)
				rewriteOutput(t, output, func(lines []string) []string { return lines[:len(lines)-1] })
				endCallGroup = func(proc.Group, time.Duration) ([]int, error) {
					return nil, os.WriteFile(output, whole, 0o644)
				}
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if spent := spentByCall(t, task); !sameSpends(spent, c.want) || !a.started[1].Resume {
				t.Errorf("the calls' ends hold %+v, want %+v in one session", spent, c.want)
			}
		})
	}
}

// A call that was ended while it worked, by crew or not, is on record with what
// it had spent by its last return, and its session's next call with its own.
func TestDriverRecordsWhatACallEndedAtWorkSpent(t *testing.T) {
	const server = "sleep 600"
	step := worker.AddressingObserver{}
	for name, outcome := range map[string]CallOutcome{"crew ended it": callCutShort, "it died": callDied} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, step, "model: opus")
			a := watched(t)
			a.Roles = t.TempDir()
			instructions := "- Run this command in the background, and go on without waiting for it: " + server + "\n- Return this result: " + addressed
			if err := os.WriteFile(filepath.Join(a.Roles, string(step.Call().Role)), []byte(instructions), 0o644); err != nil {
				t.Fatal(err)
			}
			f.leaveAReturnedCall(t, task, a, true)
			if outcome == callCutShort {
				pause(t, f, task.Project())
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				unpause(t, f, task.Project())
			} else if err := endAll(a.started[0].Group); err != nil {
				t.Fatal(err)
			}
			<-a.exited
			a.Then(agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", outcome, told(step)},
				{"a", callReturned, told(step, cutShortTold)},
			})
			want := []map[string]agent.Spend{
				{"opus": agenttest.Spent(len(testPrompt(step.Name())), len(server+addressed+step.Name()))},
				{"opus": agenttest.Spent(len(told(step, cutShortTold)), len(asks))},
			}
			if spent := spentByCall(t, task); !sameSpends(spent, want) {
				t.Errorf("the calls' ends hold %+v, want %+v", spent, want)
			}
		})
	}
}

// A picked-up call's session has been idle since the call last wrote, however
// late the driver finds it. A call that wrote nothing counts from its start.
func TestDriverTellsAPickedUpCallsSessionGoneCold(t *testing.T) {
	const worked, never = "the-worker-session", time.Duration(-1)
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		wrote   time.Duration // how long ago
		resumes bool
	}{
		"it wrote minutes ago": {5 * time.Minute, true},
		"it wrote hours ago":   {3 * time.Hour, false},
		"it wrote nothing":     {never, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, step)
			started := time.Now().Add(-5 * time.Hour)
			called := Called{Step: recordsAfter(t, task, 0)[0].ID, Role: agent.Implementer, Session: worked, Fresh: true, Worker: true,
				Fingerprint: string(agent.Implementer), Host: "here"}
			before := add(t, task, Record{At: started, Payload: &called})
			add(t, task, Record{At: started, Payload: &CallEnded{Call: before.ID, Outcome: callDied, Why: "it crashed", Usage: agent.Usage{Context: 150_000}}})
			resumed := called
			resumed.Fresh = false
			left := add(t, task, Record{At: started, Payload: &resumed})
			if c.wrote != never {
				output, at := f.path("runs", task.Project(), task.ID(), left.ID+".jsonl"), time.Now().Add(-c.wrote)
				if err := errors.Join(os.MkdirAll(filepath.Dir(output), 0o755), os.WriteFile(output, nil, 0o644), os.Chtimes(output, at, at)); err != nil {
					t.Fatal(err)
				}
			}

			a := watched(t)
			hold(t, a.Fake, worked)
			a.Then(agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if spec := a.started[0]; spec.Resume != c.resumes || (spec.Session == worked) != c.resumes {
				t.Errorf("the next call started in session %s with Resume %v, want it to resume %s: %v", spec.Session, spec.Resume, worked, c.resumes)
			}
		})
	}
}

// A call made on another host is out of this one's reach: crew records its end
// without looking for what it started, and calls afresh.
func TestDriverCutsShortACallFromAnotherHost(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	task := f.taskAt(t, step)
	left := add(t, task, Record{At: time.Now().Add(-3 * time.Hour), Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: agent.Implementer, Worker: true, Session: "theirs", Fresh: true, Host: "elsewhere"}})
	a := watched(t, agenttest.Returns(asks))
	nothingLeftRunning(t)
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { t.Error("it ends a group here"); return nil, nil }
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callCutShort, ""}, // whose prompt isn't on record
		{"b", callReturned, told(step, cutShortTold)},
	})
	if end := callEnds(t, task)[0]; end.Why != "the task moved here from elsewhere" || !end.LastActive.Equal(left.At) {
		t.Errorf("the call ended %+v, want it cut short by the move, and last active when it started, at %s", end, left.At)
	}
}

// leftElsewhere puts the task in step, with a call open that another host
// started on the branch's head, which origin has.
func (f testCrew) leftElsewhere(t *testing.T, step worker.Step) (task Task, wt gitRepo, started string) {
	t.Helper()
	task = f.taskAt(t, step)
	wt = gitRepo{t, task.Worktree()}
	started = wt.commit("before the call", "a.txt", "a")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	add(t, task, Record{Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: agent.Implementer, Worker: true, Session: "theirs", Fresh: true, Host: "elsewhere", Head: started}})
	return task, wt, started
}

// calledHeads are the heads the task's calls started on, oldest first.
func calledHeads(t *testing.T, task Task) (heads []string) {
	t.Helper()
	for _, r := range recordsAfter(t, task, 0) {
		if c := r.Called(); c != nil {
			heads = append(heads, c.Head)
		}
	}
	return heads
}

// Of a call made on another host, only what it pushed can be reached here. Each
// case says what became of the branch, here and on origin, since it started.
func TestDriverPicksUpACallFromAnotherHostByOriginsBranch(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		since func(t *testing.T, f testCrew, wt gitRepo)
		// named is whether the call's end names the head origin had, and diverged
		// whether the two branches went different ways, so neither moves.
		named, diverged bool
		// emptied is whether the branch is left with no work of the task's.
		emptied bool
	}{
		"it pushed commits": {since: func(t *testing.T, f testCrew, _ gitRepo) {
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
		}, named: true},
		"it pushed nothing": {since: func(*testing.T, testCrew, gitRepo) {}, named: true},
		"a commit here that origin lacks": {since: func(t *testing.T, _ testCrew, wt gitRepo) {
			wt.commit("ours", "ours.txt", "ours")
		}, named: true},
		"the commit it started on never reached origin": {since: func(t *testing.T, f testCrew, wt gitRepo) {
			gitRepo{t, f.origin}.git("update-ref", "refs/heads/"+testBranch, testBranch+"~")
			wt.git("reset", "-q", "--hard", "HEAD~")
		}, emptied: true},
		"commits here and on origin": {since: func(t *testing.T, f testCrew, wt gitRepo) {
			wt.commit("ours", "ours.txt", "ours")
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
		}, diverged: true},
		"an amended commit pushed over the one it started on": {since: func(t *testing.T, f testCrew, _ gitRepo) {
			origin := gitRepo{t, f.origin}
			amended := origin.git("commit-tree", "-p", testBranch+"~", "-m", "amended", testBranch+"^{tree}")
			origin.git("update-ref", "refs/heads/"+testBranch, amended)
		}, diverged: true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task, wt, _ := f.leftElsewhere(t, step)
			c.since(t, f, wt)
			here, origins := wt.git("rev-parse", "HEAD"), f.originsBranch(t)
			head := ""
			if c.named {
				head = origins
			}
			if !c.diverged {
				// Both end at whichever of the two holds the other.
				if holds(wt.repo, here, origins) {
					origins = here
				}
				here = origins
			}
			a := watched(t, agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			prompt := told(step, cutShortTold)
			if !c.emptied {
				prompt = pickUpTaskTold(task) + "\n\n" + prompt
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callCutShort, ""},
				{"b", callReturned, prompt},
			})
			if h, o := wt.git("rev-parse", "HEAD"), f.originsBranch(t); h != here || o != origins {
				t.Errorf("the branch is at %s here and %s on origin, want %s and %s", h, o, here, origins)
			}
			if named := callEnds(t, task)[0].Head; named != head {
				t.Errorf("the call's end names the head %q, want %q", named, head)
			}
			if next := calledHeads(t, task)[1]; next != here {
				t.Errorf("the next call started on %s, want %s", next, here)
			}
			if said := strings.Contains(f.driveLog(t), "someone else pushed it"); said != c.diverged {
				t.Errorf("drive.log holds\n%s\nwant it to say someone else pushed: %v", f.driveLog(t), c.diverged)
			}
		})
	}
}

// With origin out of reach, what a call on another host pushed can't be known,
// so the next call starts from the branch as it is here. A later driver that
// reaches origin brings the two together, unless that next call committed.
func TestDriverPicksUpACallFromAnotherHostWithOriginOutOfReach(t *testing.T) {
	for name, commits := range map[string]bool{"the next call commits nothing": false, "the next call commits": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task, wt, started := f.leftElsewhere(t, worker.AddressingObserver{})
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			theirs := f.originsBranch(t)
			cutOff(wt)
			a := watched(t, agenttest.Returns(asks))
			a.starting = func(agent.Spec) error {
				if commits {
					wt.commit("ours", "ours.txt", "ours")
				}
				return nil
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if head := callEnds(t, task)[0].Head; head != "" {
				t.Errorf("the call's end names the head %q, want none", head)
			}
			if next := calledHeads(t, task)[1]; next != started {
				t.Errorf("the next call started on %s, want the branch as it was here, %s", next, started)
			}
			if !strings.Contains(f.driveLog(t), "the branch isn't level with origin: ") {
				t.Errorf("drive.log holds\n%s\nwant it to say the branch isn't level", f.driveLog(t))
			}

			here := wt.git("rev-parse", "HEAD")
			f.reconnect(wt)
			if err := f.driveWith(task, watched(t)); err != nil {
				t.Fatal(err)
			}
			origins := theirs
			if !commits {
				here = theirs
			}
			if h, o := wt.git("rev-parse", "HEAD"), f.originsBranch(t); h != here || o != origins {
				t.Errorf("the branch is at %s here and %s on origin, want %s and %s", h, o, here, origins)
			}
			if said := strings.Contains(f.driveLog(t), "someone else pushed it"); said != commits {
				t.Errorf("drive.log holds\n%s\nwant it to say someone else pushed: %v", f.driveLog(t), commits)
			}
		})
	}
}

// An exhale's counts are held to what it committed, a call on another host's
// commits too. Commits this host held are none of that call's.
func TestDriverHoldsAnExhaleToWhatACallOnAnotherHostPushed(t *testing.T) {
	for name, c := range map[string]struct {
		since func(t *testing.T, f testCrew, wt gitRepo)
		want  CallOutcome
	}{
		"it pushed commits": {func(t *testing.T, f testCrew, _ gitRepo) {
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
		}, callReturned},
		"it pushed nothing": {func(*testing.T, testCrew, gitRepo) {}, callRefused},
		"it pushed commits, and a commit here on top": {func(t *testing.T, f testCrew, wt gitRepo) {
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			wt.git("pull", "-q", "origin", testBranch)
			wt.commit("ours", "ours.txt", "ours")
		}, callReturned},
		"a commit here that origin lacks": {func(t *testing.T, _ testCrew, wt gitRepo) {
			wt.commit("ours", "ours.txt", "ours")
		}, callRefused},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task, wt, _ := f.leftElsewhere(t, worker.Exhaling{})
			c.since(t, f, wt)
			if err := f.driveWith(task, takingTurns(t, func() string { return exhaled(1, 1, "Kept the helper.") })); err != nil {
				t.Fatal(err)
			}
			if end := endsOf(t, task, worker.Exhaling{})[1]; end.Outcome != c.want {
				t.Errorf("the exhale's return ended %+v, want it %s", end, c.want)
			}
		})
	}
}

// Picking up a call pushes nothing before its end is on record, so a pick-up
// that couldn't record it leaves the next one the same origin to judge the call
// by.
func TestDriverPushesNothingOfThisHostsBeforeAMovedCallsEndIsRecorded(t *testing.T) {
	f := newTestCrew(t, "git")
	task, wt, started := f.leftElsewhere(t, worker.Exhaling{})
	wt.commit("ours", "ours.txt", "ours")
	gitHook(t, f.Home, "pre-commit", "exit 1")
	if err := f.driveWith(task, watched(t)); err == nil {
		t.Fatal("the driver says nothing, want it to say it couldn't record the call's end")
	}
	if o := f.originsBranch(t); o != started {
		t.Errorf("origin's branch is at %s, want it still at %s", o, started)
	}

	os.Remove(f.path(".git", "hooks", "pre-commit"))
	f.driveTurns(t, task, takingTurns(t, func() string { return exhaled(1, 1, "Kept the helper.") }))
	if end := endsOf(t, task, worker.Exhaling{})[1]; end.Outcome != callRefused {
		t.Errorf("the exhale's return ended %+v, want it %s", end, callRefused)
	}
}

// runInGroup runs a command in the group that never ends by itself.
func runInGroup(t *testing.T, g proc.Group) {
	t.Helper()
	cmd := g.Command(sleepPath, "600")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go cmd.Wait()
	t.Cleanup(func() { g.End(0) })
	waitForGroup(t, g)
}

// endAtCleanup ends the agent's newest call once t ends, unless it has exited.
// It ends the call's group again and again, since the call may join it late.
func endAtCleanup(t *testing.T, a *watchedAgent) {
	g, exited := a.started[len(a.started)-1].Group, a.exited
	t.Cleanup(func() {
		waitUntil(t, "the call exited", func() bool {
			select {
			case <-exited:
				return true
			default:
				g.End(0)
				return false
			}
		})
	})
}

// waitForGroup waits until something runs in the group.
func waitForGroup(t *testing.T, g proc.Group) {
	t.Helper()
	waitUntil(t, "something ran in the call's group", func() bool { pids, _ := g.Running(); return len(pids) > 0 })
}

func waitUntil(t *testing.T, what string, is func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !is(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("it took too long until %s", what)
		}
	}
}
