package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A note for a task is for its worker. It goes on record as it comes, and waits
// there until a call of the worker's takes it in: the one that runs, when crew can
// send it into that, or else the next, in its prompt. A side call is never told one.
//
// The driver records that a call took a note in as soon as the call's output shows
// it. A driver that dies before then leaves the note waiting, so the next call is
// told it once more, and that an earlier one may have had it.

// noteTold tells a call a note, in its prompt or in a message sent into it.
func noteTold(note string) string { return "A note for you, sent through crew:\n" + note }

// noteToldAgain tells a call a note that a call before it may have taken in.
func noteToldAgain(note string) string {
	return "A note for you, sent through crew. An earlier call may have had it already:\n" + note
}

// notesFor are the IDs of the notes that next, the step's next call, has to be told,
// oldest first. Each is one that no call has taken in, or one that only another
// session was told since the task came to the step: crew hasn't taken the step's
// return yet, and next's session knows nothing of the note.
func notesFor(records []Record, next Called) []string {
	if !next.Worker {
		return nil
	}
	since := sinceItCame(records)
	madeAtThisStep := callsOn(records, func(c *Called) bool {
		return slices.ContainsFunc(since, func(r Record) bool { return r.ID == c.Step })
	})
	madeInThisSession := callsOn(records, func(c *Called) bool { return c.Session == next.Session })
	var ids []string
	for _, r := range inOrder(records) {
		if !r.FollowedUp().holdsNote() {
			continue
		}
		took := callsThatTook(records, r.ID)
		takenAtThisStep := slices.ContainsFunc(took, func(call string) bool { return madeAtThisStep[call] })
		takenInThisSession := slices.ContainsFunc(took, func(call string) bool { return madeInThisSession[call] })
		if len(took) == 0 || takenAtThisStep && !takenInThisSession {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// waitingNotes are the IDs of the notes no call has taken in, oldest first.
func waitingNotes(records []Record) []string {
	var ids []string
	for _, r := range inOrder(records) {
		if r.FollowedUp().holdsNote() && len(callsThatTook(records, r.ID)) == 0 {
			ids = append(ids, r.ID)
		}
	}
	return ids
}

// callsThatTook are the IDs of the calls on record as having taken in the note with
// the ID note.
func callsThatTook(records []Record, note string) []string {
	var calls []string
	for _, r := range records {
		if f := r.FollowedUp(); f != nil && f.Delivers == note {
			calls = append(calls, f.Call)
		}
	}
	return calls
}

// notesTold tells a call the notes with the IDs given.
func notesTold(records []Record, ids []string) []string {
	var told []string
	for _, id := range ids {
		note := recordOf(records, id)
		tell := noteTold
		if mayHaveReached(records, note) {
			tell = noteToldAgain
		}
		told = append(told, tell(note.FollowedUp().Note))
	}
	return told
}

// mayHaveReached says whether a call may have taken the note in with no record of
// it: one that was given the note, and whose driver died before the call ended.
func mayHaveReached(records []Record, note Record) bool {
	took := callsThatTook(records, note.ID)
	return slices.ContainsFunc(records, func(r Record) bool {
		called := r.Called()
		given := called != nil && (r.ID == note.FollowedUp().Call || slices.Contains(called.Notes, note.ID))
		if !given || slices.Contains(took, r.ID) {
			return false
		}
		ended, ok := endOf(records, r.ID)
		return ok && ended.CallEnded().leftByItsDriver()
	})
}

// A workersCall is a call of the worker's that runs now, and the notes it was given
// that it hasn't taken in yet, as far as crew has recorded.
type workersCall struct {
	id string
	// input is where a note can be sent into the call. It's nil when another driver
	// started it, since the call's input closed with that driver.
	input agent.Call
	given []givenNote
}

// A givenNote is a note in a call's prompt, or in a message sent into it.
type givenNote struct {
	id      string
	message string // the message's ID, or "" for one in the prompt
}

// newWorkersCall is the call on record as call, which runs with input, or nil when
// it's a side call.
func newWorkersCall(call Record, input agent.Call) *workersCall {
	called := call.Called()
	if !called.Worker {
		return nil
	}
	running := &workersCall{id: call.ID, input: input}
	for _, id := range called.Notes {
		running.given = append(running.given, givenNote{id: id})
	}
	return running
}

// sendNote sends a note into the worker's call that runs, and says that it did. The
// note goes on record first, and waits there until the call takes it in.
func (d driver) sendNote(note string) (did string, err error) {
	sent, err := d.recordNote(&FollowedUp{Note: note, Call: d.workersCall.id})
	if err != nil {
		return "", notSent(note, err)
	}
	message, err := d.workersCall.input.Send(noteTold(note))
	if err != nil {
		return d.noteWaits(fmt.Sprintf("crew couldn't send it into the call that runs (%v)", err)), nil
	}
	d.workersCall.given = append(d.workersCall.given, givenNote{sent.ID, message})
	return fmt.Sprintf("sent the note into %s's call; if the call ends before it takes the note in, the worker's next one is told it", d.task.ID()), nil
}

// keepNote puts a note on record to wait for the worker's next call, and says why it
// waits. One for a task that's handed over doesn't: the driver calls the worker now. It
// starts a round for the note (answerCommentsAndNotes), unless a call to fix red CI, say,
// comes first and takes the note in.
func (d driver) keepNote(note string) (did string, err error) {
	p, err := d.current()
	if err != nil {
		return "", notSent(note, err)
	}
	if err := d.refuseEnded(p); err != nil {
		return "", notSent(note, err)
	}
	if _, err := d.recordNote(&FollowedUp{Note: note}); err != nil {
		return "", notSent(note, err)
	}
	caller, calls := p.step.(worker.Caller)
	_, stopped := p.step.(worker.Stopped)
	switch {
	case p.withUser():
		return fmt.Sprintf("the note goes to %s's worker now", d.task.ID()), nil
	case stopped:
		return d.noteWaits("the task is stopped"), nil
	case calls && !callsWorker(caller):
		return d.noteWaits(fmt.Sprintf("it's at %s, whose call isn't the worker's", p.step.Name())), nil
	case p.open != nil:
		return d.noteWaits("the call that runs can't take it in"), nil
	}
	return d.noteWaits(""), nil
}

// noteNow releases the task with the note, once no call of the worker's runs. It ends
// one that a dead driver left. One that this driver runs or waits for, heedOrders has
// stopped, and note is "" then: it went on record with the stop. Where there's nothing
// to release or to stop, the note waits.
func (d driver) noteNow(note string) (did string, err error) {
	p, err := d.current()
	if err != nil {
		return "", noteNowFailed(note, err)
	}
	if _, stopped := p.step.(worker.Stopped); !stopped {
		// A call that's done has a return for the next driver to take first.
		if p.open == nil || !p.open.Called().Worker || d.pickUpBeforeStop(p) {
			return d.keepNote(note)
		}
		if _, err := d.hold(p, waitingNote(note)...); err != nil {
			return "", notSent(note, err)
		}
		note = ""
	}
	did, err = d.release(note)
	return did, noteNowFailed(note, err)
}

// noteNowFailed adds to err, which refuses a note now, where that leaves the note: not
// sent, or on record already, and then note is "".
func noteNowFailed(note string, err error) error {
	if err == nil || note != "" {
		return notSent(note, err)
	}
	return fail("%s. The note is on record, and waits for the worker's next call", strings.TrimSuffix(err.Error(), "."))
}

// notSent adds to err, which refuses an order with a note, that the note is nowhere on
// record. An order without one is refused with err as it is.
func notSent(note string, err error) error {
	if err == nil || note == "" {
		return err
	}
	return fail("%s. The note wasn't sent", strings.TrimSuffix(err.Error(), "."))
}

// recordNote records a note for the worker, in a commit of its own.
func (d driver) recordNote(note *FollowedUp) (recorded Record, err error) {
	err = d.write("a note for the worker", func(add func(Payload) Record) error {
		recorded = add(note)
		return nil
	})
	if err != nil {
		return Record{}, fail("crew couldn't record the note: %v", err)
	}
	return recorded, nil
}

// waitingNote is what puts a note on record with a move, to wait for the worker's
// next call: nothing when note is "".
func waitingNote(note string) []Payload {
	if note == "" {
		return nil
	}
	return []Payload{&FollowedUp{Note: note}}
}

// noteWaits says that a note waits, and why unless that's "".
func (d driver) noteWaits(why string) string {
	said := fmt.Sprintf("the note waits for the next call of %s's worker", d.task.ID())
	if why != "" {
		said += ": " + why
	}
	return said
}

// notesAtRelease is what a release says, with the task at p, of the notes that wait.
// It leaves out any that the call is told again: the user knows that a call had those.
func notesAtRelease(p taskPlace) string {
	count := len(waitingNotes(p.records))
	if count == 0 {
		return ""
	}
	notes := "the note"
	if count > 1 {
		notes = plural(count, "note")
	}
	if caller, calls := p.step.(worker.Caller); calls && callsWorker(caller) {
		return ", with " + notes
	}
	return ", with " + notes + " left for the worker's next call"
}

// callsWorker says whether step's call is the worker's own, not a side call.
func callsWorker(step worker.Caller) bool { return step.Call().Session == worker.WorkerSession }

// recordTaken records each note the running call has taken in, by what crew has read
// of its output, that isn't on record as taken in yet.
func (d driver) recordTaken(said callOutput) error {
	if d.workersCall == nil {
		return nil
	}
	taken := func(n givenNote) bool {
		if n.message == "" {
			return said.tookPrompt
		}
		return slices.Contains(said.taken, n.message)
	}
	if !slices.ContainsFunc(d.workersCall.given, taken) {
		return nil
	}
	err := d.write("a note reached call "+d.workersCall.id, func(add func(Payload) Record) error {
		for _, n := range d.workersCall.given {
			if taken(n) {
				add(&FollowedUp{Delivers: n.id, Call: d.workersCall.id})
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("crew couldn't record that the call took in a note: %w", err)
	}
	d.workersCall.given = slices.DeleteFunc(d.workersCall.given, taken)
	return nil
}

// tookPromptIn says whether e shows that the agent has taken the call's prompt in: it
// used a tool, or ended a turn that ran on the prompt, as one does that was interrupted
// or gave no result crew can use. A turn that failed otherwise, at a usage limit say,
// may have failed before that.
func tookPromptIn(e agent.Event) bool {
	switch e := e.(type) {
	case agent.ToolCall:
		return true
	case agent.TurnEnded:
		err := e.Return.Err
		return err == nil || errors.Is(err, agent.ErrInterrupted) || errors.Is(err, agent.ErrNoResult)
	}
	return false
}
