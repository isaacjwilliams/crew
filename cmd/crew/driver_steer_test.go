package main

import (
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const testNote = "Mind the gap."

// said is what a command says of an order: what was done, or why nothing was.
func said(did string, err error) string {
	if err != nil {
		return "refused: " + err.Error()
	}
	return did
}

// steerNow has the task steered, and gives back what the command says.
func (f testCrew) steerNow(task Task, a agent.Agent, do, note string) string {
	return said(f.steer(task, a, order{do, note}))
}

// orders gives the task's running driver an order, and gives back how to wait
// for its reply.
func (f testCrew) orders(t *testing.T, task Task, do, note string) (reply func() string) {
	t.Helper()
	g, err := f.give(task, order{do, note}, time.Now().Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	return func() string { return said(g.reply()) }
}

func wantReply(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("the command says %q, want %q", got, want)
	}
}

// notesOnRecord are the task's notes, and the calls they reached.
func notesOnRecord(t *testing.T, task Task) (notes, reached []string) {
	t.Helper()
	for _, r := range recordsAfter(t, task, 0) {
		if n := r.FollowedUp(); n.waits() {
			notes = append(notes, n.Note)
		} else if n != nil {
			reached = append(reached, n.Call)
		}
	}
	return notes, reached
}

// A stop puts the task in Stopped, interrupts the call, then ends it with all it
// started. Only a release goes on: it starts a driver at once, whose call resumes
// the worker's session, or starts a side call's afresh, with the note on top.
func TestStopHoldsTheTaskUntilARelease(t *testing.T) {
	for _, c := range []struct {
		step    worker.Caller
		session string // the released call's
	}{{worker.AddressingObserver{}, "a"}, {worker.Observing{}, "b"}} {
		t.Run(c.step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			steps := recordSteps(t)
			task := f.taskAt(t, c.step)
			a := watched(t, agenttest.Holds())
			var reply func() string
			var interruptedAt string
			a.cut = func() error {
				records := recordsAfter(t, task, 0)
				interruptedAt = records[len(records)-1].Stepped().Step
				return a.call.Interrupt()
			}
			a.during = func() {
				runInGroup(t, a.started[0].Group) // a child in the background
				reply = f.orders(t, task, doStop, "")
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantReply(t, reply(), task.ID()+" is stopped at "+c.step.Name()+", with no call running")
			wantNoneRunning(t, a)
			if stopped := (worker.Stopped{}).Name(); interruptedAt != stopped {
				t.Errorf("the call was interrupted with the task at %s, want %s", interruptedAt, stopped)
			}

			if err := f.driveWith(task, a); err != nil || len(a.started) != 1 {
				t.Fatalf("a driver of the stopped task says %v, with %d calls made, want none but the first", err, len(a.started))
			}
			wantReply(t, f.steerNow(task, a, doRelease, testNote), "released "+task.ID()+" to "+c.step.Name()+", with the note")
			waitUntil(t, "the release started a driver", func() bool { return slices.Contains(steps(), "drive "+task.ID()) })
			a.Then(agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callStopped, told(c.step)},
				{c.session, callReturned, noteTold(testNote) + "\n\n" + told(c.step, stoppedTold)},
			})
			wantMoves(t, task, moveStop, moveReleased, "Asked")
		})
	}
}

// A call whose turn doesn't end when it's interrupted is ended all the same.
func TestStopEndsACallThatCantBeInterrupted(t *testing.T) {
	wait := interruptedIn
	interruptedIn = 200 * time.Millisecond
	t.Cleanup(func() { interruptedIn = wait })
	for name, err := range map[string]error{"its turn goes on": nil, "the interrupt fails": errors.New("broken pipe")} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, agenttest.Holds())
			a.cut = func() error { return err }
			a.during = func() { waitForGroup(t, a.started[0].Group); f.orders(t, task, doStop, "") }
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(worker.Observing{})}})
		})
	}
}

// A stop that comes while crew does a step's work holds the task at its next
// call. Once the task waits on someone else, there's nothing to stop.
func TestStopWhileCrewDoesAStepsWork(t *testing.T) {
	for name, c := range map[string]struct {
		next  worker.Step
		moves []string
		reply string
	}{
		"a call comes next": {worker.Exhaling{}, []string{"Nothing", moveStop}, " is stopped at exhaling, with no call running"},
		"the user is next":  {worker.WithUser{}, []string{"Nothing"}, "'s runs that a stop could end: it's at with-user"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, agenttest.Returns(foundNone))
			var reply func() string
			swapReading(t, func(worker.Observing) reading {
				return func(json.RawMessage) (returned, error) {
					return returned{next: stepMove{"Nothing", c.next}, work: func(driver) error {
						reply = f.orders(t, task, doStop, "")
						return nil
					}}, nil
				}
			})
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if got := reply(); !strings.HasSuffix(got, task.ID()+c.reply) {
				t.Errorf("the stop says %q, want it to end %q", got, c.reply)
			}
			wantMoves(t, task, c.moves...)
			if len(a.started) != 1 {
				t.Errorf("%d calls started, want the first alone", len(a.started))
			}
		})
	}
}

// With no driver running, a command does what it asks itself.
func TestSteeringATaskNoDriverRuns(t *testing.T) {
	step := worker.Observing{}
	for name, c := range map[string]struct {
		at       worker.Step
		do, note string
		reply    string // after the task's ID
		moves    []string
	}{
		"a stop before a call":        {step, doStop, "", " is stopped at observing, with no call running", []string{moveStop}},
		"a stop of a stopped task":    {worker.Stop(step), doStop, "", " is stopped at observing, with no call running", nil},
		"a release of one that isn't": {step, doRelease, testNote, " isn't stopped: it's at observing", nil},
		"a note, now":                 {step, doNow, testNote, "'s next call", nil},
		"a note, now, to a stopped":   {worker.Stop(step), doNow, testNote, " to observing, with the note", []string{moveReleased}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			recordSteps(t)
			task := f.taskAt(t, c.at)
			if got := f.steerNow(task, watched(t), c.do, c.note); !strings.HasSuffix(got, task.ID()+c.reply) {
				t.Errorf("the command says %q, want it to end %q", got, c.reply)
			}
			wantMoves(t, task, c.moves...)
			if notes, _ := notesOnRecord(t, task); len(notes) > 0 != (c.do == doNow) {
				t.Errorf("the notes on record are %q", notes)
			}
		})
	}
}

// A stop ends the call that a dead driver left, whether or not another driver
// has picked it up. That one's input is closed, so a note waits.
func TestSteeringACallAnotherDriverLeft(t *testing.T) {
	step := worker.Observing{}
	for name, pickedUp := range map[string]bool{"no driver runs": false, "a driver waits for it": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, step)
			working := make(chan struct{})
			t.Cleanup(func() { close(working) })
			a := watched(t, agenttest.ReturnsThenAgain(foundNone, foundNone, working))
			f.leaveAReturnedCall(t, task, a, true)
			runInGroup(t, a.started[0].Group)
			var note, stop string
			if pickedUp {
				var noteReply, stopReply func() string
				a.during = func() {
					noteReply = f.orders(t, task, doNote, testNote)
					stopReply = f.orders(t, task, doStop, "")
				}
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				note, stop = noteReply(), stopReply()
			} else {
				note, stop = f.steerNow(task, a, doNote, testNote), f.steerNow(task, a, doStop, "")
			}
			wantReply(t, note, "the note waits for "+task.ID()+"'s next call")
			wantReply(t, stop, task.ID()+" is stopped at observing, with no call running")
			wantNoneRunning(t, a)
			wantMade(t, callsMade(t, task, a), []made{{"a", callStopped, told(step)}})
			wantMoves(t, task, moveStop)
		})
	}
}

// A note goes into the call that runs, and has reached it only once the call
// takes it in. Until then it waits for the step's next call, which gets it once.
func TestANoteReachesOneCall(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct{ takenIn, driverDies bool }{
		"taken in":                          {true, false},
		"taken in, and the driver dies":     {true, true},
		"not taken in":                      {false, false},
		"not taken in, and the driver dies": {false, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, step)
			working := make(chan struct{})
			a := watched(t, agenttest.Holds())
			if c.takenIn {
				a = watched(t, agenttest.ReturnsThenAgain(addressed, "{}", working))
			}
			endCall := func() { close(working); a.started[0].Group.End(0) } // it returned nothing that crew takes
			var reply func() string
			a.during = func() {
				runInGroup(t, a.started[0].Group)
				reply = f.orders(t, task, doNote, testNote)
				a.during = func() { // the driver has sent the note
					awaitNote(t, a, c.takenIn)
					if c.driverDies {
						a.call.CloseInput()
						runtime.Goexit()
					}
					endCall()
				}
			}
			a.Then(agenttest.Returns(asks))
			if c.driverDies {
				f.driveUntilDead(task, a)
				a.left = true
				endCall()
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantReply(t, reply(), "sent the note into "+task.ID()+"'s call; if the call ends before it takes the note in, the next one gets it")

			calls := callsMade(t, task, a)
			if again := strings.Count(calls[1].prompt, testNote); again > 0 == c.takenIn || again > 1 {
				t.Errorf("the next call's prompt holds the note %d times:\n%s", again, calls[1].prompt)
			}
			call := map[bool]int{true: 0, false: 1}[c.takenIn]
			want := strings.TrimSuffix(filepath.Base(a.started[call].Output), ".jsonl")
			if notes, reached := notesOnRecord(t, task); len(notes) != 1 || !slices.Equal(reached, []string{want}) {
				t.Errorf("the notes on record are %q, which reached the calls %q, want one that reached %s", notes, reached, want)
			}
		})
	}
}

// awaitNote waits until a's newest call has the note crew sent, and has taken it
// in, if it takes it in.
func awaitNote(t *testing.T, a *watchedAgent, takesIn bool) {
	t.Helper()
	waitUntil(t, "the call had the note", func() bool {
		events, _, err := a.Fake.Read(a.started[len(a.started)-1], 0)
		return err == nil && slices.ContainsFunc(events, func(e agent.Event) bool {
			_, queued := e.(agent.Queued)
			_, taken := e.(agent.Taken)
			return taken || queued && !takesIn
		})
	})
}

// A note to a task that's stopped, or waits on a question, starts no call. The
// call that a release or the answer brings gets it, once.
func TestANoteToATaskThatWaits(t *testing.T) {
	for _, stopped := range []bool{true, false} {
		t.Run(map[bool]string{true: "stopped", false: "asked"}[stopped], func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			steps := recordSteps(t)
			task, a := f.taskAt(t, worker.AddressingObserver{}), watched(t, agenttest.Returns(asks))
			drive := func() {
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
			}
			if stopped {
				f.steerNow(task, a, doStop, "")
			} else {
				drive()
			}
			before := len(a.started)
			wantReply(t, f.steerNow(task, a, doNote, testNote), "the note waits for "+task.ID()+"'s next call")
			drive()
			if len(a.started) != before || len(steps()) > 0 {
				t.Errorf("the note started %d calls, and the steps %q", len(a.started)-before, steps())
			}
			if stopped {
				f.steerNow(task, a, doRelease, "")
			} else {
				answerOpen(t, task, "Yes.")
				a.Then(agenttest.Returns(asks))
			}
			drive()
			prompt := a.started[before].Prompt
			if !strings.HasPrefix(prompt, noteTold(testNote)+"\n\n") || strings.Count(prompt, testNote) != 1 {
				t.Errorf("the next call's prompt is\n%s\nwant the note on top, once", prompt)
			}
		})
	}
}

// A call that failed before it took its prompt in leaves the note in it to wait,
// so the next call is told it too.
func TestANoteWaitsUntilAPromptIsTakenIn(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.AddressingObserver{})
	a := watched(t, agenttest.EndsWith(errors.New("overloaded")), agenttest.Returns(asks))
	f.steerNow(task, a, doNote, testNote)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	calls := callsMade(t, task, a)
	if len(calls) != 2 || strings.Count(calls[0].prompt, testNote) != 1 || strings.Count(calls[1].prompt, testNote) != 1 {
		t.Errorf("the calls are %+v, want two, each with the note once", calls)
	}
	want := strings.TrimSuffix(filepath.Base(a.started[1].Output), ".jsonl")
	if _, reached := notesOnRecord(t, task); !slices.Equal(reached, []string{want}) {
		t.Errorf("the note reached the calls %q, want only the second, %s", reached, want)
	}
}

// A note that's wanted now ends the call that runs, and the same driver resumes
// the session with it.
func TestANoteNowEndsTheCallAndResumesIt(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.Holds(), agenttest.Returns(asks))
	var reply func() string
	a.during = func() {
		runInGroup(t, a.started[0].Group)
		reply = f.orders(t, task, doNow, testNote)
	}
	a.starting = func(agent.Spec) error {
		if len(a.started) == 1 {
			wantNoneRunning(t, a)
		}
		return nil
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantReply(t, reply(), "released "+task.ID()+" to "+step.Name()+", with the note")
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callStopped, told(step)},
		{"a", callReturned, noteTold(testNote) + "\n\n" + told(step, stoppedTold)},
	})
}

// A command does nothing behind a driver that holds the task and doesn't answer.
// Nor does that driver, should it wake up, do what the command gave up on.
func TestSteeringATaskWhoseDriverIsStuck(t *testing.T) {
	hears := driverHearsIn
	driverHearsIn = 300 * time.Millisecond
	t.Cleanup(func() { driverHearsIn = hears })
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := os.MkdirAll(filepath.Dir(f.driverSocket(task)), 0o755); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", f.driverSocket(task))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	before := ledgerFiles(t, task)
	wantReply(t, f.steerNow(task, watched(t), doStop, ""),
		"refused: a driver runs "+task.ID()+" but doesn't answer, so nothing was done: it's stuck, or only just starting")
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("the stop changed the task's files to\n%s\nfrom\n%s", after, before)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	in := &inbox{} // the driver's, once it wakes up
	in.receive(conn)
	if h, ok := in.next(); ok {
		t.Errorf("the driver took the order %+v, which its command gave up on", h.order)
	}
}

// An order that comes as the driver exits is left alone, so its command finds no
// driver running and does it itself.
func TestADriverTakesNoOrderOnceItExits(t *testing.T) {
	in := &inbox{closed: true}
	command, conn := net.Pipe()
	defer command.Close()
	go in.receive(conn)
	if err := json.NewEncoder(command).Encode(order{Do: doStop}); err != nil {
		t.Fatal(err)
	}
	if err := json.NewDecoder(command).Decode(&orderReply{}); err == nil {
		t.Error("the driver says it has the order")
	}
}

// A home whose path is too long for a socket's still gets one.
func TestDriverSocketFitsALongHome(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	one := (&Crew{Home: "/" + strings.Repeat("h", 200)}).driverSocket(task)
	other := (&Crew{Home: "/" + strings.Repeat("i", 200)}).driverSocket(task)
	if len(one) > maxSocketPath || one == other || filepath.Dir(one) != filepath.Clean(os.TempDir()) {
		t.Errorf("two homes' sockets are %s and %s, want a short path each in the temporary directory", one, other)
	}
}
