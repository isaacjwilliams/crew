package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// call runs the call of step, the one the task is in at p, and makes the move
// its return leads to, as read decodes it. The call runs in the session
// sessionFor chooses, and has no deadline: a step runs for as long as its work
// does.
//
// A step that has had its tries gets no call: crew asks what to do instead.
func (d driver) call(p taskPlace, step worker.Caller, read reading) error {
	asks := step.Call()
	tried := triesAt(p.records, p.entry, d.reads)
	if tried.count >= maxTries {
		return d.askAtLimit(step, tried)
	}
	head, err := branchHead(d.task)
	if err != nil {
		return fail("no call started for %s's step %s, since crew couldn't read its branch's head: %v", d.task.ID(), step.Name(), err)
	}
	called := &Called{
		Step:        p.entry.ID,
		Role:        asks.Role,
		Worker:      callsWorker(step),
		Model:       cmp.Or(asks.Model, d.task.Model()),
		Effort:      d.task.Effort(),
		Fingerprint: d.agent.Fingerprint(asks.Role),
		Host:        d.Host,
		Head:        head,
		Range:       d.reads,
	}
	// The session is chosen by the call's other fields, set above.
	called.Session, called.Fresh = d.sessionFor(p.records, *called)
	called.Notes = notesFor(p.records, *called)
	prompt, err := d.callPrompt(p.records, step, *called, tried)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.runsDir(d.task), 0o755); err != nil {
		return err
	}
	var call Record
	err = d.write("call for "+step.Name(), func(add func(Payload) Record) error {
		if err := d.mayCall(); err != nil {
			return err
		}
		call = add(called)
		return nil
	})
	if w, waits := errors.AsType[wait](err); waits {
		return w
	}
	if err != nil {
		return fail("no call started for %s's step %s: %v", d.task.ID(), step.Name(), err)
	}
	d.printf("%s: call %s for %s\n", d.task.ID(), call.ID, step.Name())

	spec := d.spec(call)
	spec.Prompt, spec.Schema = prompt, asks.Schema
	d.react(p)
	ended, got, err := d.run(call, spec, read)
	if err != nil {
		return d.noEnd(step, call, err)
	}
	return d.finish(p, call, ended, got)
}

// mayCall fails once the task is over (refuseIfOver), and with a wait while its
// project is paused or at a usage limit, or a restack of it is open, so no call
// goes on record. Ask it with the ledger lock held, which crew writes all of
// those under, so none comes between the answer and the record. A call on record
// counts as started: what comes later doesn't keep it from starting.
func (d driver) mayCall() error {
	if err := d.refuseIfOver(); err != nil {
		return err
	}
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	if err := pauseWait(p); err != nil {
		return err
	}
	// advance settles one that was open before the call was prepared.
	if d.task.restacking() {
		return wait{"the restack", fmt.Sprintf("crew is restacking %s, or was stopped while it did, so no call started", d.task.ID())}
	}
	return d.heldByLimit(p.Name)
}

// runsDir holds the output of t's calls, its drive.log, and most often the socket
// its driver listens on (driverSocket).
func (c *Crew) runsDir(t Task) string { return c.path("runs", t.Project(), t.ID()) }

// spec is what the call on record runs as, but for its prompt and its schema. It
// comes from the call's record and the task, so a driver that didn't start the
// call can find its output and its processes too.
func (d driver) spec(call Record) agent.Spec {
	called := call.Called()
	dir, dirs := d.task.Worktree(), []string{d.Home}
	switch called.Role {
	case agent.Reviewer:
		// A reviewer works in its copy, where its brief says to read. Codex's is no
		// agent call, so this one is Claude's.
		dir = reviewCopy(d.task, reviewerClaude)
	case agent.Observer:
		// Home holds the brief, which the observer isn't to read.
		dir, dirs = observersCopy(d.task), nil
	}
	return agent.Spec{
		Role:    called.Role,
		Session: called.Session,
		Resume:  !called.Fresh,
		Model:   called.Model,
		Effort:  called.Effort,
		Dirs:    dirs,
		Output:  filepath.Join(d.runsDir(d.task), call.ID+".jsonl"),
		Group:   proc.Group{Name: "crew-call-" + d.task.ID() + "-" + call.ID, Dir: dir},
	}
}

// worksInCopy says whether the call works in a copy of the branch made for it,
// and not in the task's worktree. The copy goes once the call ends.
func worksInCopy(called Called) bool {
	return called.Role == agent.Observer || called.Role == agent.Reviewer
}

// specToRead is the call's spec with the schema its return is read against:
// that of the step it was made in. It has none when crew can't load that step.
func (d driver) specToRead(records []Record, call Record) agent.Spec {
	spec := d.spec(call)
	step, _ := stepOf(records, call).Load() // nil when crew can't load it
	if caller, calls := step.(worker.Caller); calls {
		spec.Schema = caller.Call().Schema
	}
	return spec
}

// stepOf is the step the call was made in.
func stepOf(records []Record, call Record) *Stepped {
	return recordOf(records, call.Called().Step).Stepped()
}

// finish checks what a call that has ended did, and makes the move its return
// leads to. When crew takes nothing from the call, the task stays at its step
// (stay), or waits on the lead about what the call left (askAboutEdits). Once the
// task is over, the call counts as cut short however it ended, and what it
// returned is dropped: its step's work, a push say, could bring back a branch
// GitHub deleted. A call that died or failed counts as cut short too when the user
// abandoned the task while it ran, even once they've taken that back.
//
// A call that didn't return has its end on record only once nothing it started
// runs, so no other call starts beside what it left. What a call that returned
// leaves running, a dev server say, is left for the next call, even when crew
// refused the return. The observer's is ended all the same, since its copy of the
// branch goes with its call. So is whatever a call left when a stop came while it ran,
// since a stop ends all of what runs.
func (d driver) finish(p taskPlace, call Record, ended CallEnded, got returned) error {
	// Read again, since the user may have decided or undone something while the call ran.
	var err error
	if p.records, err = d.task.Records(); err != nil {
		return d.noEnd(p.step, call, err)
	}
	ended.Call, ended.Usage = call.ID, spentAlone(p.records, call.Called().Session, ended.Usage)
	over := endOfTask(p.records)
	// A call crew ends for an abandon looks as if it died or failed. By now the user
	// may have taken the abandon back, and the driver that ended the call may be gone.
	// So any abandon since the call began cuts it short.
	if over == nil && (ended.Outcome == callDied || ended.Outcome == callFailed) {
		over = endSince(p.records, call)
	}
	if over != nil {
		ended.Outcome, ended.Why = callCutShort, over.why
		ended.Result, ended.Until = nil, time.Time{}
	}
	if s, ok := p.step.(worker.Reviewing); ok {
		return d.finishReviewer(p, s, call, ended, got)
	}
	inCopy := worksInCopy(*call.Called())
	if inCopy || !ended.gaveReturn() || d.inbox.holdsEnd(call.Called().Worker) {
		if err := endAll(d.spec(call).Group); err != nil {
			return d.noEnd(p.step, call, err)
		}
	}
	if inCopy {
		if err := d.dropReviewCopies(); err != nil {
			return d.noEnd(p.step, call, err)
		}
	}
	if ended.gaveReturn() {
		if ended, err = d.check(p, call, ended, got); err != nil {
			return d.noEnd(p.step, call, err)
		}
	} else {
		// Read only now, since what the call left could commit until it ended.
		ended.Head, _ = branchHead(d.task)
	}
	if ended.Outcome == callReturned {
		return d.take(p.step.(worker.Caller), ended, got) // only a step with a call has a return
	}
	// Edits left by a call that returned were left for good. One that didn't
	// return may have been partway through, so the next call carries on from them.
	if step, ok := p.step.(worker.ChangesNoCode); ok && ended.Outcome == callRefused {
		if asked, err := d.askAboutEdits(step, ended, got); asked {
			return err
		}
	}
	return d.stay(p.step, ended)
}

// noEnd fails with why crew can't say that a call has ended, as a wait when why is one.
func (d driver) noEnd(step worker.Step, call Record, why error) error {
	stays := fmt.Sprintf("%s stays at %s, with no end on record for its call %s, since %v", d.task.ID(), step.Name(), call.ID, why)
	if w, waits := onlyWaits(why); waits {
		return wait{w.on, stays}
	}
	return fail("%s", stays)
}

// endAll ends everything a call started (endCallGroup), and fails when something
// still runs or it can't tell.
func endAll(g proc.Group) error {
	left, err := endCallGroup(g, stopGrace)
	if err == nil && len(left) > 0 {
		err = fmt.Errorf("processes %v still run", left)
	}
	if err != nil {
		return cantEndAll(err)
	}
	return nil
}

// cantEndAll says that crew couldn't end everything a call started, since err.
func cantEndAll(err error) error {
	return fmt.Errorf("crew couldn't end all it started: %w", err)
}

// endCallGroup ends every process in a call's group, as proc.Group.End does.
// Tests swap it to choose what End reports: nothing left running, a process
// that won't end (which no test can start), or an error.
var endCallGroup = proc.Group.End

// run starts the call on record as called, which spec describes, waits until it exits,
// and says how it ended (reading.end), with what crew takes from its return. It records
// each note the call takes in (recordTaken). Once the task is over, it ends the call
// without waiting for it to return (endIfOver). Once the user stops the task, it
// interrupts the call and ends it (heedOrders), and what the call returned is dropped. A
// pause and an order to quit end it the same way, and a pause has it wrap up first. A
// call that can't start has ended too: it failed. run fails only when crew can't read
// what the call did, can't record a note it took in, or can't end it: the next driver
// then picks the call up.
func (d driver) run(called Record, spec agent.Spec, read reading) (CallEnded, returned, error) {
	call, err := d.start(spec)
	if err != nil {
		return CallEnded{Outcome: callFailed, Why: "it didn't start: " + err.Error()}, returned{}, nil
	}
	d.workersCall = newWorkersCall(called)
	d.running = &runningCall{Call: call, id: called.ID}
	var cut *CallEnded            // once crew has a reason to end the call
	var interrupted *interruption // the interrupt of the call, once cut has had crew send it
	var endErr error
	said, crash, err := lastReturn(d.agent, call, spec, nil, func(said *callOutput) error {
		if endErr = d.endIfOver(spec.Group); endErr != nil {
			return endErr
		}
		d.recordTaken(*said) // when it can't, it tries again at the next look
		if cut == nil {
			if cut = d.heedOrders(func() bool { return d.isDone(spec, said) }); cut != nil {
				interrupted = interrupt(call, said)
			}
		}
		if interrupted != nil {
			endErr = interrupted.endCall(spec.Group, said)
		}
		return endErr
	})
	takenErr := d.recordTaken(said)
	if endErr != nil {
		return CallEnded{}, returned{}, endErr
	}
	if err != nil {
		return CallEnded{}, returned{}, cantRead(spec, err)
	}
	if takenErr != nil {
		return CallEnded{}, returned{}, takenErr
	}
	ended, got := read.end(said.last, crash, spec)
	if cut == nil && d.running.wrapsUp(said) && ended.gaveReturn() {
		cut = pausedCall() // what it returned is where it stopped, not the step's work
	}
	if cut != nil {
		cut.Turns, cut.Usage, cut.Exited = ended.Turns, ended.Usage, ended.Exited
		return *cut, returned{}, nil
	}
	return ended, got, nil
}

// A runningCall is a call that this driver runs now.
type runningCall struct {
	agent.Call
	id      string   // its called record's
	wrapUps []string // the IDs of the messages that told it to wrap up: each pause sends one
}

// wrapsUp says whether the call has taken in that it's to wrap up. said is what crew has
// read of its output.
func (r *runningCall) wrapsUp(said callOutput) bool {
	return slices.ContainsFunc(r.wrapUps, func(id string) bool { return slices.Contains(said.taken, id) })
}

// wrapUpTold tells a call to end its turn before a pause ends it.
const wrapUpTold = "crew is pausing the project. Stop at the next safe point, start nothing new, and end your turn now. " +
	"Leave uncommitted work as it is: it's kept. crew doesn't use what you return now, and runs this step again after the pause."

// tellToWrapUp sends the call that runs what tells it to wrap up. That it does goes on
// record first, for the driver that picks the call up if this one dies. It checks the pause
// under the ledger's lock, so the project can't be resumed between the two.
func (d driver) tellToWrapUp() (did string, err error) {
	err = d.write("call "+d.running.id+" is told to wrap up", func(add func(Payload) Record) error {
		if err := d.requirePause(); err != nil {
			return err
		}
		add(&ToldToWrapUp{Call: d.running.id})
		return nil
	})
	if err != nil {
		return "", err
	}
	id, err := d.running.Send(wrapUpTold)
	if err != nil {
		return "", fail("crew couldn't tell %s's call to wrap up: %v", d.task.ID(), err)
	}
	d.running.wrapUps = append(d.running.wrapUps, id)
	return d.task.ID() + "'s call was told to wrap up", nil
}

// start starts the call spec describes, with the task's temp folder. The observer's
// starts in a fresh copy of the branch.
func (d driver) start(spec agent.Spec) (agent.Call, error) {
	var err error
	if spec.Temp, err = makeTempDir(d.task); err != nil {
		return nil, err
	}
	if spec.Role == agent.Observer {
		if err := d.freshObserversCopy(); err != nil {
			return nil, err
		}
	}
	return d.agent.Start(spec)
}

// cantRead is why crew can't say how the call spec started ended: err, which
// reading its output gave.
func cantRead(spec agent.Spec, err error) error {
	return fmt.Errorf("crew can't read what it did: %w%s", err, seeOutput(spec))
}

// seeOutput ends a reason with where the output of the call spec started is.
func seeOutput(spec agent.Spec) string { return " (its output is in " + spec.Output + ")" }

// stay records the end of step's call, which makes no move. When the call
// reached a usage limit, stay fails with a wait, so the driver exits. It exits
// even when the time the agent gave is already past, or it could run into the
// limit again and again. Otherwise stay returns nil, so drive's loop carries on.
func (d driver) stay(step worker.Step, ended CallEnded) error {
	err := d.recordEnd(step.Name()+"'s call "+string(ended.Outcome), ended)
	how := howItEnded(ended)
	if err != nil {
		return fail("%s stays at %s, since %s (and crew couldn't record that: %v)", d.task.ID(), step.Name(), how, err)
	}
	stays := fmt.Sprintf("%s stays at %s, since %s", d.task.ID(), step.Name(), how)
	if ended.Outcome == callUsageLimited {
		return wait{"the usage limit", stays}
	}
	d.printf("%s\n", stays)
	return nil
}

// recordEnd records the end of a call that makes no move, in a commit that says
// what. Once the task is over, a call only ends cut short, with nothing it
// started left running: any other end is refused, and pickUp ends the call.
func (d driver) recordEnd(what string, ended CallEnded) error {
	return d.writeEnd(what, func(add func(Payload) Record) error {
		if ended.Outcome != callCutShort {
			if err := d.refuseIfOver(); err != nil {
				return err
			}
		}
		add(&ended)
		return nil
	})
}

// howItEnded says how a call that made no move ended.
func howItEnded(ended CallEnded) string {
	switch ended.Outcome {
	case callRefused:
		return "crew refused its call's return: " + ended.Why
	case callUsageLimited:
		if ended.Until.IsZero() {
			return "its call reached a usage limit"
		}
		return "its call reached a usage limit, which lifts at " + ended.Until.Local().Format(logTime)
	case callFailed:
		return "its call failed: " + ended.Why
	case callCannotResume:
		return "its call did nothing: " + ended.Why
	case callDied:
		return "its call died: " + ended.Why
	case callCutShort:
		return "its call was cut short: " + ended.Why
	case callStopped:
		return "its call was stopped: " + ended.Why
	}
	return "its call ended " + string(ended.Outcome)
}

// take does the work of step's call's return, which passed crew's checks, then
// makes its move. When the work needs a question answered first, the move is the one
// that asks it. When the work fails, a wait above all, it makes no move: it
// keeps the call's end on record, on its own, for the next driver to retake.
func (d driver) take(step worker.Caller, ended CallEnded, got returned) error {
	got, why := got.do(d, step, ended)
	if why != nil {
		return d.keep(step, ended, why)
	}
	return d.move(step, ended, got, false)
}

// keep records the end of step's call, which returned but whose work failed
// with why, and fails with why.
func (d driver) keep(step worker.Caller, ended CallEnded, why error) error {
	err := d.recordEnd(step.Name()+"'s call returned; its work waits", ended)
	if err != nil {
		return fail("%s goes no further: its call %s returned, but crew couldn't do its work (%v), nor record its end: %v", d.task.ID(), ended.Call, why, err)
	}
	return why
}

// retake does the work of step's call, and makes its move, from the return a
// driver before this one kept (take), with no new call. When the work fails
// again, it makes no move, and the end stays on record as it is.
func (d driver) retake(step worker.Caller, ended CallEnded, read reading) error {
	got, err := read(ended.Result)
	if err != nil {
		return fail("%s stays at %s: crew can't read the return of its call %s again: %v", d.task.ID(), step.Name(), ended.Call, err)
	}
	got, err = got.do(d, step, ended)
	if err != nil {
		return err
	}
	return d.move(step, ended, got, true)
}

// move makes the move the return of step's call leads to, with the call's end
// unless that's on record already (kept).
func (d driver) move(step worker.Caller, ended CallEnded, got returned, kept bool) error {
	end := &ended
	if kept {
		end = nil
	}
	cantRecord := func(err error) error {
		return fail("%s goes no further: its call %s returned, but crew couldn't record the move from %s: %v", d.task.ID(), ended.Call, step.Name(), err)
	}
	var question *Question
	var out wayOut
	switch {
	case got.question != "":
		q := workersQuestion(d.task)
		q.Text = got.question
		question, out = &q, blockedOn(step)
	case got.asks != nil:
		q, err := got.asks.make(d)
		if err != nil {
			return cantRecord(err)
		}
		question, out = &q, got.leaves(d)
	default:
		out = got.leaves(d)
	}
	if err := d.leave(step, end, question, out); err != nil {
		return cantRecord(err)
	}
	return nil
}

// A wayOut is how the task leaves a step: its move, and what the step's result
// puts on record with it. question is the ID of the record of the question the
// task leaves to wait on, if there's one.
type wayOut func(question string) (stepMove, []Payload, error)

// asking is the way out of a step whose question move waits on. It puts nothing
// else on record.
func asking(move func(question string) stepMove) wayOut {
	return func(question string) (stepMove, []Payload, error) { return move(question), nil, nil }
}

// blockedOn is the way out of step that has it wait on its own question.
func blockedOn(step worker.Caller) wayOut { return asking(askedAt(step)) }

// askedAt is the move that has step wait on a question.
func askedAt(step worker.Caller) func(question string) stepMove {
	return func(question string) stepMove { return stepMove{"Asked", worker.Asked(step, question)} }
}

// leave records how the task leaves step, in one commit: the end of the step's
// call and the question it leaves to wait on, each if there's one to record, and
// what out gives. It asks for out under the ledger lock, so what out goes by can't
// change before the move is on record. leave lists the question after that commit,
// under the same lock, so no answer can settle the question before its item is
// written.
func (d driver) leave(step worker.Step, end *CallEnded, question *Question, out wayOut) error {
	defer d.unlock()
	var asked Record
	var made stepMove
	err := d.lock()
	if err == nil {
		err = d.record("from "+step.Name(), func(add func(Payload) Record) error {
			if end != nil {
				add(end)
			}
			if question != nil {
				asked = add(question)
			}
			// Read before out decides: a commit made after this is new to the next step,
			// whether or not out saw it.
			head, err := branchHead(d.task)
			if err != nil {
				return err
			}
			next, results, err := out(asked.ID)
			if err != nil {
				return err
			}
			made = next
			for _, result := range results {
				add(result)
			}
			stepped, err := d.stepped(head, step, made)
			if err != nil {
				return err
			}
			add(stepped)
			return nil
		})
	}
	if err != nil {
		return err
	}
	if question != nil {
		d.list(asked)
	}
	d.printf("%s: %s, now %s\n", d.task.ID(), made.name, made.to.Name())
	return nil
}

// stepped is the record of next's move out of step, made at head, the branch's.
// A move from the user names the last round pending for the step it enters, with
// those recorded alongside the move. One back into that step after a question names
// none: it keeps the rounds it had.
// Once the task is over, its last move is the only one left to make. Call it with
// the ledger lock held, as mayCall.
func (d driver) stepped(head string, step worker.Step, next stepMove, alongside ...Record) (*Stepped, error) {
	over, err := d.overNow()
	if err != nil {
		return nil, err
	}
	if over != nil && next.name != over.next.name {
		return nil, errors.New(over.why)
	}
	made, err := newStepped(step, next, head)
	if err != nil {
		return nil, err
	}
	_, made.OriginHead, _ = tips(d.task.Worktree(), d.task.Branch()) // none is no reason to hold up the move
	if _, withUser := step.(worker.WithUser); withUser {
		records, err := d.task.Records()
		if err != nil {
			return nil, err
		}
		made.Round = lastPending(append(records, alongside...), next.to)
	}
	return made, nil
}

// list writes a question the driver has recorded under Open questions, and in
// the Log, and commits them. Call it with the ledger lock held. They're for
// people: crew show lists an open question from its record when its item is
// missing, so list only warns when it can't.
func (d driver) list(asked Record) {
	err := d.task.listQuestions(asked)
	if err == nil {
		err = d.task.Log(asked.askedLine())
	}
	if err == nil {
		err = d.commitWrite("list question " + asked.ID)
	}
	if err != nil {
		d.warn("crew couldn't list question %s in %s: %v", asked.ID, d.task.Path, err)
	}
}
