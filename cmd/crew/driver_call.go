package main

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// call runs the call of step, which the task entered at the record at, and
// makes the move its return leads to, as read decodes it. The call runs in the
// session sessionFor chooses, and has no deadline: a step runs for as long as
// its work does.
//
// A step that has had its tries gets no call: crew asks what to do instead.
//
// A call that didn't return has its end on record only once nothing it started
// runs, so no other call starts beside what it left. What a call that returned
// leaves running, a dev server say, is left for the next call, even when crew
// refused the return.
func (d driver) call(at Record, step worker.Caller, read reading) error {
	asks := step.Call()
	records, err := d.task.Records()
	if err != nil {
		return fail("%v", err)
	}
	tried := triesAt(records, at)
	if tried.count >= maxTries {
		return d.askAtLimit(step, tried)
	}
	called := &Called{
		Step:        at.ID,
		Role:        asks.Role,
		Worker:      asks.Session == worker.WorkerSession,
		Model:       cmp.Or(asks.Model, d.task.Model()),
		Effort:      d.task.Effort(),
		Fingerprint: d.agent.Fingerprint(asks.Role),
		Host:        d.Host,
	}
	// The session is chosen by the call's other fields, set above.
	called.Session, called.Fresh = d.sessionFor(records, *called)
	prompt, err := d.callPrompt(records, step, called.Session, tried)
	if err != nil {
		return fail("%s stays at %s: %v", d.task.ID(), step.Name(), err)
	}
	runs := d.path("runs", d.task.Project(), d.task.ID())
	if err := os.MkdirAll(runs, 0o755); err != nil {
		return err
	}
	var id string
	err = d.write("call for "+step.Name(), func(add func(Payload) Record) error {
		id = add(called).ID
		return nil
	})
	if err != nil {
		return fail("no call started for %s's step %s, since crew couldn't record it: %v", d.task.ID(), step.Name(), err)
	}
	d.printf("%s: call %s for %s\n", d.task.ID(), id, step.Name())

	spec := agent.Spec{
		Role:    called.Role,
		Session: called.Session,
		Prompt:  prompt,
		Schema:  asks.Schema,
		Resume:  !called.Fresh,
		Model:   called.Model,
		Effort:  called.Effort,
		Dirs:    []string{d.Home},
		Output:  filepath.Join(runs, id+".jsonl"),
		Group:   proc.Group{Name: "crew-call-" + d.task.ID() + "-" + id, Dir: d.task.Worktree()},
	}
	ended, got, err := d.run(spec, read)
	if err != nil {
		return fail("%s stays at %s, with no end on record for its call %s: %v", d.task.ID(), step.Name(), id, err)
	}
	ended.Call, ended.Usage = id, spentAlone(records, called.Session, ended.Usage)
	ended = d.check(ended, got)
	switch ended.Outcome {
	case callReturned:
		return d.take(step, ended, got)
	case callRefused:
		// A refused return is a return all the same: what its call left
		// running runs on beside the step's next call, which may still use it.
	default:
		left, err := endCallGroup(spec.Group, stopGrace)
		if err == nil && len(left) > 0 {
			err = fmt.Errorf("processes %v still run", left)
		}
		if err != nil {
			return fail("%s stays at %s, with no end on record for its call %s, since crew couldn't end all it started: %v", d.task.ID(), step.Name(), id, err)
		}
	}
	return d.stay(step, ended)
}

// endCallGroup ends every process in a call's group, as proc.Group.End does.
// Tests swap it to choose what End reports: nothing left running, a process
// that won't end (which no test can start), or an error.
var endCallGroup = proc.Group.End

// run starts the call spec describes, waits until it exits, and says how it
// ended (reading.end), with what crew takes from its return. A call that can't
// start has ended too: it failed. run fails only when crew can't read what the
// call did, since then it can't say how the call ended.
func (d driver) run(spec agent.Spec, read reading) (CallEnded, returned, error) {
	call, err := d.agent.Start(spec)
	if err != nil {
		return CallEnded{Outcome: callFailed, Why: "it didn't start: " + err.Error()}, returned{}, nil
	}
	last, crash, err := lastReturn(d.agent, call, spec, nil)
	if err != nil {
		return CallEnded{}, returned{}, fmt.Errorf("crew can't read what it did: %w (its output is in %s)", err, spec.Output)
	}
	ended, got := read.end(last, crash, spec)
	return ended, got, nil
}

// stay records the end of step's call, which makes no move. When the call was
// refused, failed, was cut short or couldn't resume its session, stay returns
// nil, so drive's loop makes the step's next call; otherwise it fails with how
// the call ended.
func (d driver) stay(step worker.Caller, ended CallEnded) error {
	err := d.write(step.Name()+"'s call "+string(ended.Outcome), func(add func(Payload) Record) error {
		add(&ended)
		return nil
	})
	how := howItEnded(ended)
	if err != nil {
		return fail("%s stays at %s, since %s (and crew couldn't record that: %v)", d.task.ID(), step.Name(), how, err)
	}
	stays := fail("%s stays at %s, since %s", d.task.ID(), step.Name(), how)
	switch ended.Outcome {
	case callRefused, callFailed, callCutShort, callCannotResume:
		d.printf("%v\n", stays)
		return nil
	}
	return stays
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
	case callCutShort:
		return "its call was cut short: " + ended.Why
	}
	return "its call ended " + string(ended.Outcome)
}

// take does the work of step's call's return, which passed crew's checks, then
// makes its move. When the work fails, a wait above all, it makes no move: it
// keeps the call's end on record, on its own, for the next driver to retake.
func (d driver) take(step worker.Caller, ended CallEnded, got returned) error {
	if why := got.do(d); why != nil {
		return d.keep(step, ended, why)
	}
	return d.move(step, ended, got, false)
}

// keep records the end of step's call, which returned but whose work failed
// with why, and fails with why.
func (d driver) keep(step worker.Caller, ended CallEnded, why error) error {
	err := d.write(step.Name()+"'s call returned; its work waits", func(add func(Payload) Record) error {
		add(&ended)
		return nil
	})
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
	if why := got.do(d); why != nil {
		return why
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
	var question *Question
	if got.question != "" {
		q := workersQuestion(d.task)
		q.Text = got.question
		question = &q
	}
	if err := d.leave(step, end, question, got.next); err != nil {
		return fail("%s goes no further: its call %s returned, but crew couldn't record the move from %s: %v", d.task.ID(), ended.Call, step.Name(), err)
	}
	return nil
}

// leave records how the task leaves step, in one commit: the end of the step's
// call, if there's one to record, and next's move. A question replaces next: it's
// recorded with the move to waiting on it. leave lists the question after that
// commit, under the same ledger lock, so no answer can settle the question
// before its item is written.
func (d driver) leave(step worker.Caller, end *CallEnded, question *Question, next stepMove) error {
	defer d.unlock()
	var asked Record
	err := d.lock()
	if err == nil {
		err = d.record("from "+step.Name(), func(add func(Payload) Record) error {
			if end != nil {
				add(end)
			}
			if question != nil {
				asked = add(question)
				// A question makes the same move from every step. It names the
				// question's record, so it can't be made any sooner.
				next = stepMove{"Asked", worker.Asked(step, asked.ID)}
			}
			stepped, err := d.stepped(next)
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
	d.printf("%s: %s, now %s\n", d.task.ID(), next.name, next.to.Name())
	return nil
}

// stepped is the record of next's move, made at the worktree's head.
func (d driver) stepped(next stepMove) (*Stepped, error) {
	head, err := git(d.task.Worktree(), "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}
	data, err := worker.Data(next.to)
	if err != nil {
		return nil, err
	}
	return &Stepped{Step: next.to.Name(), Move: next.name, Head: head, Data: data}, nil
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
