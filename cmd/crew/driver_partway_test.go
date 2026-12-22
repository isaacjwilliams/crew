package main

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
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
func TestDriverMakesTheCallAfterARefusalAnotherRecorded(t *testing.T) {
	for _, step := range []worker.Step{worker.AddressingObserver{}, worker.Observing{}} {
		t.Run(step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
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
				{"a", callRefused, told(step)},
				{"a", callReturned, refusalTold(noResultDirty)},
			})
		})
	}
}

// A call that dies runs again under the same driver: a worker call in its
// session, a side call afresh, and either told that the one before was cut
// short. Its end says that it died, and what of it crew could read.
func TestDriverRunsACallThatDiedAgain(t *testing.T) {
	const see = " (its output is in OUTPUT)"
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		why     string
	}{
		"no turn ended":             {agenttest.Exits(), "it exited before a turn ended: the agent exited in the middle of its turn" + see},
		"a bad exit after a result": {agenttest.ReturnsThenDies(foundNone), "it didn't exit of its own accord after a turn ended: "},
	} {
		for step, session := range map[worker.Step]string{worker.AddressingObserver{}: "a", worker.Observing{}: "b"} {
			t.Run(name+", at "+step.Name(), func(t *testing.T) {
				f := newTestCrew(t, "git")
				nothingLeftRunning(t)
				task := f.taskAt(t, step)
				a := watched(t, c.outcome, agenttest.Returns(asks))
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				wantMade(t, callsMade(t, task, a), []made{
					{"a", callCutShort, told(step)},
					{session, callReturned, told(step, cutShortTold)},
				})
				died := *callEnds(t, task)[0]
				why := strings.ReplaceAll(c.why, "OUTPUT", a.started[0].Output)
				if !died.Died || !strings.HasPrefix(died.Why, why) {
					t.Errorf("the call ended %+v, want it to have died, since %s", died, why)
				}
			})
		}
	}
}

// Calls that die count toward the step's limit, so a step whose calls always do
// ends in a question. One crew cut short on purpose doesn't, whatever its why.
func TestDriverAsksWhenEveryCallDies(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.Observing{})
	for range maxTries {
		id := add(t, task, Record{Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: "observer", Session: "s", Fresh: true, Host: f.Host}})
		add(t, task, Record{Payload: &CallEnded{Call: id.ID, Outcome: callCutShort, Why: "it exited before a turn ended"}})
	}
	a := watched(t, agenttest.Exits(), agenttest.Exits(), agenttest.Exits())
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if len(a.started) != maxTries {
		t.Errorf("the driver made %d calls, want %d", len(a.started), maxTries)
	}
	open, err := task.OpenQuestions()
	if err != nil || len(open) != 1 || open[0].Question().Kind != QuestionRetryLimit {
		t.Fatalf("the open questions are %+v, %v, want the retry limit's", open, err)
	}
	ends := callEnds(t, task)
	if text := open[0].Question().Text; !strings.Contains(text, ends[len(ends)-1].Why) {
		t.Errorf("the question is %q, without how the last call died: %s", text, ends[len(ends)-1].Why)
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

// driveUntilDead drives the task with a driver that dies while its first call
// runs, after meanwhile. The call's input closes with its driver.
func (f testCrew) driveUntilDead(t *testing.T, task Task, a *watchedAgent, meanwhile func()) {
	t.Helper()
	a.during = func() {
		a.call.CloseInput()
		meanwhile()
		runtime.Goexit()
	}
	dead := make(chan struct{})
	go func() {
		defer close(dead)
		f.driveWith(task, a)
	}()
	<-dead
	onlyStarted(t, task)
}

// moves are the moves on the task's records since it entered its step.
func moves(t *testing.T, task Task) []string {
	t.Helper()
	var names []string
	for _, r := range recordsAfter(t, task, 1) {
		if s := r.Stepped(); s != nil {
			names = append(names, s.Move)
		}
	}
	return names
}

func wantMoves(t *testing.T, task Task, want ...string) {
	t.Helper()
	if got := moves(t, task); !slices.Equal(got, want) {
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

// A call that returned before its driver died makes its move from the return in
// its output, and doesn't run again.
func TestDriverTakesTheReturnOfACallAnotherLeft(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundOne), agenttest.Returns(asks))
	f.driveUntilDead(t, task, a, func() { <-a.exited })
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callReturned, told(worker.Observing{})},
		{"b", callReturned, told(worker.AddressingObserver{})},
	})
	wantMoves(t, task, "Found", "Asked")
}

// While something a call started still runs, a driver that picks the call up
// makes its move from the last return, once nothing of the call is left to
// return. No call starts until nothing it started runs: a server it left, which
// never ends by itself, is ended.
func TestDriverEndsWhatAReturnedCallAnotherLeft(t *testing.T) {
	again := make(chan struct{})
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		waiting func() // the first time the driver finds something running
	}{
		"a server it left":             {agenttest.Returns(foundOne), func() {}},
		"background work that returns": {agenttest.ReturnsThenAgain(foundNone, foundOne, again), func() { close(again) }},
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
			f.driveUntilDead(t, task, a, func() {
				runInGroup(t, a.started[0].Group)
				waitUntil(t, "the call returned", func() bool {
					events, _, _ := a.Fake.Read(a.started[0], 0)
					return slices.ContainsFunc(events, func(e agent.Event) bool { _, is := e.(agent.TurnEnded); return is })
				})
			})
			running, waiting := callGroupRunning, sync.OnceFunc(c.waiting)
			callGroupRunning = func(g proc.Group) ([]int, error) {
				waiting()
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
		})
	}
}

// A call that hadn't returned when its driver died is ended, whether or not it
// still runs, then runs again: a worker call in its session, a side call afresh.
func TestDriverRunsACallAgainWhoseDriverDied(t *testing.T) {
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		runs    bool
	}{
		"which exited":     {agenttest.Exits(), false},
		"which still runs": {agenttest.Holds(), true},
	} {
		for step, session := range map[worker.Step]string{worker.AddressingObserver{}: "a", worker.Observing{}: "b"} {
			t.Run(name+", at "+step.Name(), func(t *testing.T) {
				f := newTestCrew(t, "git")
				task := f.taskAt(t, step)
				a := watched(t, c.outcome, agenttest.Returns(asks))
				if c.runs {
					allowGroups(t)
				} else {
					nothingLeftRunning(t)
				}
				f.driveUntilDead(t, task, a, func() {
					if c.runs {
						waitForGroup(t, a.started[0].Group)
					} else {
						<-a.exited
					}
				})
				a.starting = func(agent.Spec) error { <-a.exited; return nil }
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				wantMade(t, callsMade(t, task, a), []made{
					{"a", callCutShort, told(step)},
					{session, callReturned, told(step, cutShortTold)},
				})
				if died := callEnds(t, task)[0]; !died.Died || !strings.HasPrefix(died.Why, "its driver stopped before it returned") {
					t.Errorf("the call ended %+v, want it to have died with its driver", died)
				}
			})
		}
	}
}

// A driver may find a call left open that isn't to run again for now: its
// project is paused, or the user stopped the task. It ends the call, and starts
// none. What a call returned before a pause still makes its move.
func TestDriverEndsACallItStartsNoneAfter(t *testing.T) {
	observing := worker.Observing{}
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		then    func(*testing.T, testCrew, Task) // before the next driver starts
		want    CallEnded                        // but its call and what it cost
		moves   []string
	}{
		"its project paused": {agenttest.Exits(), pause,
			CallEnded{Outcome: callCutShort, Why: "the project is paused"}, nil},
		"its project paused after it returned": {agenttest.Returns(foundOne), pause,
			CallEnded{Outcome: callReturned, Exited: true, Result: []byte(foundOne)}, []string{"Found"}},
		"its task stopped": {agenttest.Returns(foundOne), func(t *testing.T, f testCrew, task Task) { f.enter(t, task, worker.Stop(observing)) },
			CallEnded{Outcome: callStopped, Why: "the user stopped the task"}, []string{"dispatch"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, observing)
			a := watched(t, c.outcome)
			f.driveUntilDead(t, task, a, func() { <-a.exited })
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
			c.want.Call, c.want.Turns, c.want.Usage = ends[0].Call, ends[0].Turns, ends[0].Usage
			if !reflect.DeepEqual(*ends[0], c.want) {
				t.Errorf("the call ended %+v, want %+v", *ends[0], c.want)
			}
			wantMoves(t, task, c.moves...)
		})
	}
}

// pause pauses the task's project, as crew pause would.
func pause(t *testing.T, f testCrew, task Task) {
	t.Helper()
	p, err := f.ledgerProject(task.Project())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.pauseMark().Path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// A call made on another host is out of this one's reach: crew records its end
// without looking for what it started, and calls afresh.
func TestDriverCutsShortACallFromAnotherHost(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	task := f.taskAt(t, step)
	add(t, task, Record{Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: agent.Implementer, Worker: true, Session: "theirs", Fresh: true, Host: "elsewhere"}})
	a := watched(t, agenttest.Returns(asks))
	ends := endCallGroup
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { t.Error("it ends a group here"); return nil, nil }
	t.Cleanup(func() { endCallGroup = ends })
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callCutShort, ""}, // whose prompt isn't on record
		{"b", callReturned, told(step, cutShortTold)},
	})
	if end := callEnds(t, task)[0]; end.Died || end.Why != "the task moved here from elsewhere" {
		t.Errorf("the call ended %+v, want it cut short by the move", end)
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

// A call is done once a turn has ended, with nothing left that would start
// another. A subagent that works on says nothing of the call's own turns.
func TestACallsOutputSaysWhenItIsDone(t *testing.T) {
	ended := agent.TurnEnded{Return: agent.Return{Result: []byte(foundNone)}}
	running, ran := agent.Background{Running: []string{"look into it"}}, agent.Background{}
	for name, c := range map[string]struct {
		events []agent.Event
		done   bool
	}{
		"nothing written":               {nil, false},
		"a turn that goes on":           {[]agent.Event{agent.Said{Text: "Looking."}}, false},
		"a turn that ended":             {[]agent.Event{agent.Said{Text: "Done."}, ended}, true},
		"background work that runs":     {[]agent.Event{running, ended}, false},
		"background work that ended":    {[]agent.Event{running, ended, agent.Said{Agent: "1", Text: "Done."}, ran}, true},
		"a later turn that goes on":     {[]agent.Event{running, ended, ran, agent.ToolCall{ID: "2", Tool: "Bash"}}, false},
		"a message that starts another": {[]agent.Event{ended, agent.Taken{ID: "3"}}, false},
		"a later turn that ended":       {[]agent.Event{ended, agent.Taken{ID: "3"}, ended}, true},
	} {
		var said callOutput
		if err := said.read(eventsOf{events: c.events}, agent.Spec{}, nil); err != nil {
			t.Fatal(err)
		}
		if said.done() != c.done {
			t.Errorf("%s: the call is done: %v, want %v", name, said.done(), c.done)
		}
	}
}

// eventsOf is an agent whose calls' output holds these events.
type eventsOf struct {
	agent.Agent
	events []agent.Event
}

func (e eventsOf) Read(agent.Spec, int64) ([]agent.Event, int64, error) { return e.events, 0, nil }
