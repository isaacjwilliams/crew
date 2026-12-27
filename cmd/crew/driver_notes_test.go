package main

import (
	"errors"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const testNote = "Mind the gap."

// The replies to a note that waits, TASK standing for the task's ID.
const (
	noteWaits        = "the note waits for the next call of TASK's worker"
	noteWaitsForCall = noteWaits + ": the call that runs can't take it in"
)

// wantNotes checks what's on record of the task's notes, oldest first: "waits" for one
// that waits, "sent to 1" for one that crew was about to send into the task's first
// call, and "taken in by 2" for one that its second took in.
func wantNotes(t *testing.T, task Task, want ...string) {
	t.Helper()
	calls := map[string]string{}
	var got []string
	for _, r := range recordsAfter(t, task, 0) {
		if r.Called() != nil {
			calls[r.ID] = strconv.Itoa(len(calls) + 1)
		}
		switch f := r.FollowedUp(); {
		case f == nil:
		case f.Delivers != "":
			got = append(got, "taken in by "+calls[f.Call])
		case f.Call != "":
			got = append(got, "sent to "+calls[f.Call])
		default:
			got = append(got, "waits")
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("the notes on record are %q, want %q", got, want)
	}
}

// onceHeld calls then while the newest call runs, once count notes were sent into it
// and it has taken in taken of them. The driver hasn't read that it did by then.
func (a *watchedAgent) onceHeld(count, taken int, then func()) {
	a.during = func() {
		if a.sent < count {
			a.onceHeld(count, taken, then)
			return
		}
		waitUntil(a.t, "the call had taken in what it was to", func() bool {
			events, _, err := a.Fake.Read(a.started[len(a.started)-1], 0)
			if err != nil {
				a.t.Fatal(err)
			}
			queued, took := 0, 0
			for _, e := range events {
				switch e.(type) {
				case agent.Queued:
					queued++
				case agent.Taken:
					took++
				}
			}
			return queued == count && took == taken
		})
		then()
	}
}

// A note sent into the worker's call is told again only when the call didn't take it in,
// or crew can't know that it did: its driver died before that went on record.
func TestANoteSentIntoACall(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		takesIn, recorded bool // before the driver dies or the call ends
		dies              bool
		next              string // what the next call is told of the note
		takenBy           string
	}{
		"it's taken in":     {takesIn: true, takenBy: "1"},
		"it isn't taken in": {next: noteTold(testNote) + "\n\n", takenBy: "2"},
		"it's taken in and recorded, and the driver dies":   {takesIn: true, recorded: true, dies: true, takenBy: "1"},
		"it's taken in, and the driver dies before it knew": {takesIn: true, dies: true, next: noteToldAgain(testNote) + "\n\n", takenBy: "2"},
		"it isn't taken in, and the driver dies":            {dies: true, next: noteToldAgain(testNote) + "\n\n", takenBy: "2"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, step)
			// A call takes a note in between its turns, so one in the midst of its first doesn't.
			first, taken := agenttest.Holds(), 0
			ended, next := callDied, told(step, cutShortTold)
			if c.takesIn {
				first, taken = agenttest.ReturnsThenAgain(asks, `{"result":{}}`, groupEnds()), 1
				ended, next = callRefused, refusalTold(noResult)
			}
			a := watched(t, first, agenttest.Returns(asks))
			endCall := func() {
				if c.dies {
					a.diesNow(func() {})
				}
				endCallGroup(a.started[0].Group, 0)
			}
			var reply func() string
			a.during = func() {
				if !c.takesIn {
					waitForGroup(t, a.started[0].Group) // of the command that holds its turn
				}
				reply = f.orders(t, task, doNote, testNote)
				a.onceHeld(1, taken, func() {
					if c.recorded {
						a.during = endCall // the driver has read that it's taken in
						return
					}
					endCall()
				})
			}
			f.driveUntilDead(task, a)
			if c.dies {
				endCallGroup(a.started[0].Group, 0)
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
			}
			wantSaid(t, reply(), "sent the note into "+task.ID()+"'s call; if the call ends before it takes the note in, the worker's next one is told it")
			wantMade(t, callsMade(t, task, a), []made{
				{"a", ended, told(step)},
				{"a", callReturned, c.next + next},
			})
			wantNotes(t, task, "sent to 1", "taken in by "+c.takenBy)
		})
	}
}

// Of two notes sent into one call, the next call is told only the one it didn't take in.
func TestACallTakesInOneOfTwoNotes(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.ReturnsThenAgain(asks, asks, make(chan struct{})), agenttest.Returns(asks))
	a.during = func() {
		f.orders(t, task, doNote, "Wait here.\n- Run this command in the foreground: while :; do sleep 60; done")
		f.orders(t, task, doNote, testNote)
		a.onceHeld(2, 1, func() { a.started[0].Group.End(0) })
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callDied, told(step)},
		{"a", callReturned, noteTold(testNote) + "\n\n" + told(step, cutShortTold)},
	})
	wantNotes(t, task, "sent to 1", "sent to 1", "taken in by 1", "taken in by 2")
}

// When crew can't record that a call took a note in, the call gets no end on record, so
// the next driver doesn't take the note for one that no call has had.
func TestATakenNoteThatCantGoOnRecord(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.GivesUp(""), agenttest.Returns(asks))
	f.steerNow(task, a, doNote, testNote)
	t.Cleanup(func() { rename = os.Rename })
	rename = func(old, new string) error {
		if written, _ := os.ReadFile(old); strings.Contains(string(written), `"delivers"`) {
			return errors.New("the write didn't land")
		}
		return os.Rename(old, new)
	}
	if err := f.driveWith(task, a); err == nil || !strings.Contains(err.Error(), "crew couldn't record that the call took in a note: ") {
		t.Errorf("the driver says %v, want why it couldn't record the note", err)
	}
	if ends := callEnds(t, task); len(ends) != 0 {
		t.Errorf("the calls ended %+v, want no end on record", ends)
	}
	rename = os.Rename
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callRefused, noteTold(testNote) + "\n\n" + told(step)},
		{"a", callReturned, noteToldAgain(testNote) + "\n\n" + refusalTold(noResult)},
	})
	wantNotes(t, task, "waits", "taken in by 2")
}

// A driver that dies while the call it told a note in its prompt runs leaves no word of
// whether the call took it in. The next call is told it once more, whatever the dead
// call's output shows.
func TestANoteInThePromptOfACallLeftByItsDriver(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		first agenttest.Outcome
		ended CallOutcome
		next  string
	}{
		"its output shows that it did":   {agenttest.GivesUp(""), callRefused, refusalTold(noResult)},
		"its output shows nothing of it": {agenttest.Exits(), callDied, told(step, cutShortTold)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, step)
			a := watched(t, c.first, agenttest.Returns(asks))
			f.steerNow(task, a, doNote, testNote)
			a.leavesNextCall(func() { <-a.exited })
			f.driveUntilDead(task, a)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", c.ended, noteTold(testNote) + "\n\n" + told(step)},
				{"a", callReturned, noteToldAgain(testNote) + "\n\n" + c.next},
			})
			wantNotes(t, task, "waits", "taken in by 2")
		})
	}
}

// A note that a call took in is told again only to another session that has the same step
// to do: crew hasn't taken a return that shows the note was acted on. One in a prompt
// that no call has taken in goes in the next prompt too.
func TestWhichCallsAreToldANote(t *testing.T) {
	step := worker.AddressingObserver{}
	note := noteTold(testNote) + "\n\n"
	answered := answerTold("Keep the old flag?\nI'd drop it.", "Drop it.")
	for name, c := range map[string]struct {
		tries   []try
		answers []string
		want    []made
		notes   []string
	}{
		"the call fails before it takes its prompt in": {[]try{tryFails, tryLimited, tryNotStarted, tryAsks}, nil, []made{
			{"a", callFailed, note + told(step)},
			{"a", callUsageLimited, note + told(step)},
			{"a", callFailed, ""},
			{"a", callReturned, note + told(step)},
		}, []string{"waits", "taken in by 4"}},
		"the call asks, and its session is told the answer": {[]try{tryAsks, tryAsks}, []string{"Drop it."}, []made{
			{"a", callReturned, note + told(step)},
			{"a", callReturned, answered},
		}, []string{"waits", "taken in by 1"}},
		"the call asks, and another session is told the answer": {[]try{tryAsks, tryCannotResume, tryAsks}, []string{"Drop it."}, []made{
			{"a", callReturned, note + told(step)},
			{"a", callCannotResume, answered},
			{"b", callReturned, note + told(step, answered)},
		}, []string{"waits", "taken in by 1", "taken in by 3"}},
		"crew refuses the return, and another session runs the step": {[]try{tryRefused, tryCannotResume, tryAsks}, nil, []made{
			{"a", callRefused, note + told(step)},
			{"a", callCannotResume, refusalTold(noResult)},
			{"b", callReturned, note + told(step, refusalTold(noResult))},
		}, []string{"waits", "taken in by 1", "taken in by 3"}},
		"the call dies after its turn, and another session runs the step": {[]try{tryDies, tryCannotResume, tryAsks}, nil, []made{
			{"a", callDied, note + told(step)},
			{"a", callCannotResume, told(step, cutShortTold)},
			{"b", callReturned, note + told(step, cutShortTold)},
		}, []string{"waits", "taken in by 1", "taken in by 3"}},
		"crew takes the return, and another session runs the next step": {[]try{tryAddressed, tryCannotResume, tryAsks}, nil, []made{
			{"a", callReturned, note + told(step)},
			{"a", callCannotResume, told(worker.GatheringEvidence{})},
			{"b", callReturned, told(worker.GatheringEvidence{})},
		}, []string{"waits", "taken in by 1"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			f.steerNow(task, watched(t), doNote, testNote)
			wantMade(t, f.driveTries(t, task, c.tries, c.answers...), c.want)
			wantNotes(t, task, c.notes...)
		})
	}
}

// A release into the session that took the note in tells it nothing again. One into
// another session does.
func TestAReleaseAfterACallThatTookANoteIn(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, forgets := range map[string]bool{"the session goes on": false, "another session runs the step": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			recordSteps(t)
			task := f.taskAt(t, step)
			a := watched(t, agenttest.ReturnsThenAgain(asks, asks, groupEnds()))
			a.during = func() {
				runInGroup(t, a.started[0].Group)
				f.orders(t, task, doNote, testNote)
				a.onceHeld(1, 1, func() { f.orders(t, task, doStop) })
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			want := []made{{"a", callStopped, told(step)}, {"a", callReturned, told(step, stoppedTold)}}
			notes := []string{"sent to 1", "taken in by 1"}
			if forgets {
				a.Fake = agenttest.New()
				want[1].ended = callCannotResume
				want = append(want, made{"b", callReturned, noteTold(testNote) + "\n\n" + told(step, stoppedTold)})
				notes = append(notes, "taken in by 3")
			}
			a.Then(agenttest.Returns(asks))
			wantSaid(t, f.steerNow(task, a, doRelease), task.ID()+" is released, and goes on at "+step.Name())
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), want)
			wantNotes(t, task, notes...)
		})
	}
}

// A note that comes once the worker's call is done waits for the worker's next one, past
// any side call. One for now does too: it has no call to stop.
func TestANoteThatComesAsTheCallReturns(t *testing.T) {
	step, reviewing := worker.AddressingObserver{}, worker.SecurityReviewing{}
	note := noteTold(testNote) + "\n\n"
	refused := []made{{"a", callRefused, told(step)}, {"a", callReturned, note + refusalTold(noResult)}}
	sideCall := []made{{"a", callReturned, told(step)}, {"b", callReturned, told(reviewing)}, {"a", callReturned, note + told(worker.AddressingSecurity{})}}
	for name, c := range map[string]struct {
		do      string
		returns agenttest.Outcome
		reply   string
		want    []made
	}{
		"crew refuses the return":          {doNote, agenttest.GivesUp(""), noteWaitsForCall, refused},
		"crew refuses the return, for now": {doNow, agenttest.GivesUp(""), noteWaits, refused},
		"a side call comes next":           {doNote, agenttest.Returns(addressed), noteWaitsForCall, sideCall},
		"a side call comes next, for now":  {doNow, agenttest.Returns(addressed), noteWaits + ": it's at security-reviewing, whose call isn't the worker's", sideCall},
		"a question comes next, for now":   {doNow, agenttest.Returns(asks), noteWaits, []made{{"a", callReturned, told(step)}}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, step, "risk: high") // so security-reviewing makes its call
			a := watched(t, c.returns)
			if len(c.want) > 2 {
				a.Then(agenttest.Returns(foundOne))
			}
			a.Then(agenttest.Returns(asks))
			var reply func() string
			a.exit = func(err error) error {
				a.exit = nil
				reply = f.orders(t, task, c.do, testNote)
				// The driver hears this before it knows that the call has exited.
				read := a.reads.Load()
				waitUntil(t, "the driver had read twice more", func() bool { return a.reads.Load() >= read+2 })
				return err
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantSaid(t, reply(), strings.ReplaceAll(c.reply, "TASK", task.ID()))
			wantMade(t, callsMade(t, task, a), c.want)
			notes := []string{"waits"}
			if n := len(c.want); n > 1 {
				notes = append(notes, "taken in by "+strconv.Itoa(n))
			}
			wantNotes(t, task, notes...)
		})
	}
}

// While a side call runs, no note reaches it, nor stops it: it returns as it would have.
// No side call after it is told the note either, and the worker's next call is, once.
func TestANoteWhileASideCallRuns(t *testing.T) {
	// Each gives a task at a side call's step, and what its calls return up to the worker's.
	sideCalls := map[string]func(t *testing.T) (f testCrew, task Task, at string, returns []string){
		"a reviewer's": func(t *testing.T) (testCrew, Task, string, []string) {
			f, task := taskToReview(t, "no")
			return f, task, "reviewing", []string{claudeReports(claudeFound)}
		},
		"one that settles a restack's conflict, then its judge's": func(t *testing.T) (testCrew, Task, string, []string) {
			// The driver doesn't read either call's return yet.
			swapReading(t, func(s worker.ResolvingRestack) reading {
				return readAs(func(r worker.Resolved) stepMove {
					return stepMove{"ResolvedAfterReview", s.ResolvedAfterReview(r)}
				})
			})
			swapReading(t, func(s worker.JudgingResolution) reading {
				return readAs(func(r worker.ResolutionJudged) stepMove { return stepMove{moveNeedsReview, s.NeedsReview(r)} })
			})
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := f.taskAt(t, worker.ResolvingRestack{})
			head := worker.Commit(gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD"))
			judged := worker.ResolutionJudged{Conflicts: "a.go", Settled: "ours", NeedsReview: true, Why: "it changes a test"}
			return f, task, "resolving-restack", []string{returning(worker.Resolved{Head: head}), returning(judged)}
		},
	}
	for name, ready := range sideCalls {
		for _, do := range []string{doNote, doNow} {
			t.Run(name+", "+do, func(t *testing.T) {
				f, task, at, returns := ready(t)
				answered := make(chan struct{})
				// The first works on until the sender has its reply.
				a := watched(t, agenttest.ReturnsThenAgain(returns[0], returns[0], answered))
				for _, next := range returns[1:] {
					a.Then(agenttest.Returns(next))
				}
				a.Then(agenttest.EndsWith(limitOver))
				a.during = func() {
					reply := f.orders(t, task, do, testNote)
					go func() {
						defer close(answered)
						wantSaid(t, reply(), "the note waits for the next call of "+task.ID()+"'s worker: it's at "+at+", whose call isn't the worker's")
					}()
				}
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				if len(a.started) != len(returns)+1 {
					t.Fatalf("%d calls started, want the worker's after %d side calls", len(a.started), len(returns))
				}
				for i, call := range callsMade(t, task, a) {
					side := i < len(returns)
					if side && call.ended != callReturned {
						t.Errorf("side call %d ended %s, want it to return", i+1, call.ended)
					}
					if held := strings.Count(call.prompt, testNote); (held == 0) != side || held > 1 {
						t.Errorf("call %d's prompt holds the note %d times:\n%s", i+1, held, call.prompt)
					}
				}
				wantNotes(t, task, "waits")
			})
		}
	}
}

// Where the worker's call can't take a note in, the sender hears at once that it waits,
// and the next call is told it as one that no call has had.
func TestANoteTheRunningCallCantTake(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct {
		left   bool // the call's driver died
		driven bool // a driver runs when the note comes
		reply  string
		sent   string // on record
	}{
		"its driver died, and another waits for it": {true, true, noteWaitsForCall, "waits"},
		"its driver died, and no other runs":        {true, false, noteWaitsForCall, "waits"},
		"its input is closed":                       {false, true, noteWaits + ": crew couldn't send it into the call that runs (the call's input is closed)", "sent to 1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			task := f.taskAt(t, step)
			// A driver waits for a call another left only once that has returned.
			works := make(chan struct{})
			a := watched(t, agenttest.ReturnsThenAgain(asks, `{"result":{}}`, works), agenttest.Returns(asks))
			finish := func() {
				close(works)
				a.started[0].Group.End(0)
			}
			if c.left {
				f.leaveAReturnedCall(t, task, a, true)
				runInGroup(t, a.started[0].Group)
			}
			said := make(chan string, 1)
			if c.driven {
				a.during = func() {
					if !c.left {
						runInGroup(t, a.started[0].Group)
						a.call.CloseInput()
					}
					reply := f.orders(t, task, doNote, testNote)
					go func() {
						said <- reply() // while the call runs
						finish()
					}()
				}
			} else {
				said <- f.steerNow(task, a, doNote, testNote)
				finish()
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantSaid(t, <-said, strings.ReplaceAll(c.reply, "TASK", task.ID()))
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callRefused, told(step)},
				{"a", callReturned, noteTold(testNote) + "\n\n" + refusalTold(noResult)},
			})
			wantNotes(t, task, c.sent, "taken in by 2")
		})
	}
}

// Codex takes no note while it reviews on its own, once the Claude reviewer has
// reported. Its review goes on.
func TestANoteWhileOnlyCodexRuns(t *testing.T) {
	f, task := taskToReview(t, "yes")
	f.fakes.codex = codexReports()
	answered := make(chan struct{})
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" {
			<-answered
		}
	}
	onceRecorded(t, "call_ended", func() {
		reply := f.orders(t, task, doNote, testNote)
		go func() {
			defer close(answered)
			wantSaid(t, reply(), "the note waits for the next call of "+task.ID()+"'s worker: it's at reviewing, whose call isn't the worker's")
		}()
	})
	a := watched(t, agenttest.Returns(claudeReports(claudeFound)), agenttest.Returns(asks))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	calls := callsMade(t, task, a)
	if len(calls) != 2 || strings.Count(calls[1].prompt, testNote) != 1 || codexEnds(t, task) != 1 {
		t.Errorf("the calls made are\n%q\nafter %d runs of Codex, want one, and the note in the worker's next call", calls, codexEnds(t, task))
	}
	wantNotes(t, task, "waits", "taken in by 2")
}

// A note for now that comes once the worker's call has returned stops nothing, even when
// the call's driver died: crew takes the return, and the note waits.
func TestANoteNowKeepsTheReturnADeadDriverLeft(t *testing.T) {
	step := worker.AddressingObserver{}
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	recordSteps(t)
	task := f.taskAt(t, step)
	a := watched(t, agenttest.GivesUp(""), agenttest.Returns(asks))
	f.leaveAReturnedCall(t, task, a, false)
	wantSaid(t, f.steerNow(task, a, doNow, testNote), strings.ReplaceAll(noteWaitsForCall, "TASK", task.ID()))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callRefused, told(step)},
		{"a", callReturned, noteTold(testNote) + "\n\n" + refusalTold(noResult)},
	})
	wantNotes(t, task, "waits", "taken in by 2")
}

// A note for now stops the worker's call, with all it started, and the next call starts
// at once with the note, whether or not the call's own driver still runs.
func TestANoteNowStopsTheWorkersCall(t *testing.T) {
	step := worker.AddressingObserver{}
	for name, c := range map[string]struct{ left, driven bool }{
		"its driver runs": {false, true},
		"its driver died, and another waits for it": {true, true},
		"its driver died, and no other runs":        {true, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchSoon(t)
			steps := recordSteps(t)
			task := f.taskAt(t, step)
			// A driver waits for a call another left only once that has returned.
			a := watched(t, agenttest.ReturnsThenAgain(asks, asks, groupEnds()), agenttest.Returns(asks))
			if c.left {
				f.leaveAReturnedCall(t, task, a, true)
				runInGroup(t, a.started[0].Group)
			}
			a.starting = func(agent.Spec) error {
				if len(a.started) == 1 {
					wantNoneRunning(t, a)
				}
				return nil
			}
			reply := task.ID() + " is released, and goes on at " + step.Name() + ", with the note"
			if c.driven {
				var replied func() string
				a.during = func() {
					if !c.left {
						runInGroup(t, a.started[0].Group)
					}
					replied = f.orders(t, task, doNow, testNote)
				}
				defer func() { wantSaid(t, replied(), reply) }()
			} else {
				wantSaid(t, f.steerNow(task, a, doNow, testNote), reply)
				waitUntil(t, "the command started a driver", func() bool { return slices.Contains(steps(), "drive "+task.ID()) })
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callStopped, told(step)},
				{"a", callReturned, noteTold(testNote) + "\n\n" + told(step, stoppedTold)},
			})
			wantNotes(t, task, "waits", "taken in by 2")
		})
	}
}

// A note to a task that's stopped, or that waits on a question, starts no call. The
// worker's next call is told it, once the user releases the task or answers. A side call
// that the release starts isn't.
func TestANoteToATaskThatWaits(t *testing.T) {
	workers, side := worker.AddressingObserver{}, worker.Observing{}
	note := noteTold(testNote) + "\n\n"
	stopped := noteWaits + ": the task is stopped"
	released := func(step worker.Step) string { return "TASK is released, and goes on at " + step.Name() }
	workersCalls := []made{{"a", callReturned, note + told(workers)}}
	sideCalls := []made{{"a", callReturned, told(side)}, {"b", callReturned, note + told(workers)}}
	asked := []made{{"a", callReturned, told(workers)},
		{"a", callReturned, note + answerTold("Keep the old flag?\nI'd drop it.", "Drop it.")}}
	type given struct{ do, note, reply string }
	for name, c := range map[string]struct {
		at     worker.Caller
		asks   bool  // it waits on a question, rather than stopped
		waits  given // an order that has it wait on, if any
		goesOn given // the order that has it go on, unless an answer does
		want   []made
	}{
		"stopped, then released": {at: workers, waits: given{doNote, testNote, stopped},
			goesOn: given{doRelease, "", released(workers) + ", with the note"}, want: workersCalls},
		"released with it":      {at: workers, goesOn: given{doRelease, testNote, released(workers) + ", with the note"}, want: workersCalls},
		"stopped, and told now": {at: workers, goesOn: given{doNow, testNote, released(workers) + ", with the note"}, want: workersCalls},
		"stopped, then released with another": {at: workers, waits: given{doNote, "Look left.", stopped},
			goesOn: given{doRelease, testNote, released(workers) + ", with 2 notes"},
			want:   []made{{"a", callReturned, noteTold("Look left.") + "\n\n" + note + told(workers)}}},
		"stopped at a side call's step, then released": {at: side, waits: given{doNote, testNote, stopped},
			goesOn: given{doRelease, "", released(side) + ", with the note left for the worker's next call"}, want: sideCalls},
		"released with it at a side call's step": {at: side,
			goesOn: given{doRelease, testNote, released(side) + ", with the note left for the worker's next call"}, want: sideCalls},
		"waiting on a question":               {at: workers, asks: true, waits: given{doNote, testNote, noteWaits}, want: asked},
		"waiting on a question, and told now": {at: workers, asks: true, waits: given{doNow, testNote, noteWaits}, want: asked},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			recordSteps(t)
			task, a := f.taskAt(t, c.at), watched(t)
			drive := func(returns string) {
				a.Then(agenttest.Returns(returns))
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
			}
			steer := func(o given) {
				wantSaid(t, f.steerNow(task, a, o.do, o.note), strings.ReplaceAll(o.reply, "TASK", task.ID()))
			}
			if c.asks {
				drive(asks)
			} else {
				f.steerNow(task, a, doStop)
			}
			if c.waits.do != "" {
				steer(c.waits)
				f.wantStaysStopped(t, task)
			}
			if c.asks {
				answerOpen(t, task, "Drop it.")
			} else {
				steer(c.goesOn)
			}
			if c.at == side {
				a.Then(agenttest.Returns(foundOne))
			}
			drive(asks)
			wantMade(t, callsMade(t, task, a), c.want)
		})
	}
}

// A note that no call has taken in by the hand-over still waits after it.
func TestANoteStillWaitsAfterTheHandOver(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.enter(t, task, worker.HandingOver{})
	wantSaid(t, f.steerNow(task, watched(t), doNote, testNote), strings.ReplaceAll(noteWaits, "TASK", task.ID()))
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s: %s; want %s", moved.Move, moved.Why, moveHandedOver)
	}
	wantNotes(t, task, "waits")
}

// A fresh call that picks up review rounds is told the note after the words that
// agents/implementer.md matches (TestTheRoundsTextOpensWithTheWordsTheProfileMatches).
func TestAFreshCallIsToldOfTheRoundsBeforeTheNote(t *testing.T) {
	f, task, _ := withUserTask(t)
	commented(t, task, 1, convo("5", "Rename it."))
	answering := worker.Answering{}
	add(t, task, Record{Payload: &Stepped{Step: answering.Name(), Move: "Comments", Round: 1}})
	f.steerNow(task, watched(t), doNote, testNote)
	want := pickUpRoundsTold(task, []ReviewRound{{Round: Round{Number: 1}}}) + "\n\n" + noteTold(testNote) + "\n\n" + told(answering)
	if got := f.freshCallsPrompt(t, task, answering, tries{}); got != want {
		t.Errorf("the rounds' first call is told\n%s\nwant\n%s", got, want)
	}
}

// A note crew refuses is nowhere on record, and the sender is told so. Only one whose
// stop held may be on record by the time its release is refused, or one that crew can
// neither commit nor take back off.
func TestANoteThatsRefused(t *testing.T) {
	step := worker.AddressingObserver{}
	const cantRecord = "crew couldn't record the note: the write didn't land. The note wasn't sent"
	const leftThere = "WHY\ncrew couldn't put RECORDS back as it was: the write didn't land. So the note is still there, and the worker may be told it"
	for name, c := range map[string]struct {
		at        worker.Step
		open      bool // a dead driver left the worker's call running
		do, note  string
		failWrite int // which write of the task's records fails, if any
		noCommit  bool
		refused   string
		onRecord  []string
	}{
		"with no text": {at: step, do: doNote, refused: "a note needs its text"},
		"for a task that has ended": {at: worker.Delivered{}, do: doNote, note: testNote,
			refused: "TASK has ended: it's at delivered. The note wasn't sent"},
		"with a release of a task that isn't stopped": {at: step, do: doRelease, note: testNote,
			refused: "TASK isn't stopped: it's at " + step.Name() + ". The note wasn't sent"},
		"that can't go on record": {at: step, do: doNote, note: testNote, failWrite: 1, refused: cantRecord},
		"for now, that can't go on record with the stop": {at: step, open: true, do: doNow, note: testNote, failWrite: 1,
			refused: "TASK isn't held: it goes on from " + step.Name() + ", since crew couldn't record the stop: the write didn't land. The note wasn't sent"},
		"for now, once the stop holds": {at: step, open: true, do: doNow, note: testNote, failWrite: 3,
			refused: "TASK goes no further: crew couldn't record its move from stopped: the write didn't land. The note is on record, and waits for the worker's next call", onRecord: []string{"waits"}},
		"that crew can't take back off": {at: step, do: doNote, note: testNote, noCommit: true, failWrite: 2,
			refused: "crew couldn't record the note: " + leftThere, onRecord: []string{"waits"}},
		"for now, that crew can't take back off": {at: step, open: true, do: doNow, note: testNote, noCommit: true, failWrite: 2,
			refused: "TASK isn't held: it goes on from " + step.Name() + ", since crew couldn't record the stop: " + leftThere, onRecord: []string{"waits"}},
		"with a release, that crew can't take back off": {at: worker.Stop(step), do: doRelease, note: testNote, noCommit: true, failWrite: 2,
			refused: "TASK goes no further: crew couldn't record its move from stopped: " + leftThere, onRecord: []string{"waits"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			recordSteps(t)
			task := f.taskAt(t, c.at)
			a := watched(t)
			if c.open {
				a.Then(agenttest.ReturnsThenAgain(asks, asks, groupEnds()))
				f.leaveAReturnedCall(t, task, a, true)
				runInGroup(t, a.started[0].Group)
			}
			if c.failWrite > 0 {
				failWrite(t, task.RecordsPath(), c.failWrite)
			}
			refuses := uncommittable["git refuses the commit"]
			if c.noCommit {
				refuses.breaks(t, f)
			}
			refused := strings.NewReplacer("TASK", task.ID(), "WHY", refuses.why, "RECORDS", task.RecordsPath()).Replace(c.refused)
			wantSaid(t, f.steerNow(task, a, c.do, c.note), "refused: "+refused)
			wantNotes(t, task, c.onRecord...)
		})
	}
}
