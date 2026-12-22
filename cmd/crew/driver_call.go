package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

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
func (d driver) call(p taskPlace, step worker.Caller, read reading) error {
	asks := step.Call()
	tried := triesAt(p.records, p.at)
	if tried.count >= maxTries {
		return d.askAtLimit(step, tried)
	}
	called := &Called{
		Step:        p.at.ID,
		Role:        asks.Role,
		Worker:      asks.Session == worker.WorkerSession,
		Model:       cmp.Or(asks.Model, d.task.Model()),
		Effort:      d.task.Effort(),
		Fingerprint: d.agent.Fingerprint(asks.Role),
		Host:        d.Host,
	}
	// The session is chosen by the call's other fields, set above.
	called.Session, called.Fresh = d.sessionFor(p.records, *called)
	prompt, err := d.callPrompt(p.records, step, called.Session, tried)
	if err != nil {
		return fail("%s stays at %s: %v", d.task.ID(), step.Name(), err)
	}
	if err := os.MkdirAll(d.runs(), 0o755); err != nil {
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
	if errors.Is(err, errTaskOver) {
		return nil // drive looks again, and ends the task
	}
	if held, is := errors.AsType[heldBack](err); is {
		return held
	}
	if err != nil {
		return fail("no call started for %s's step %s: %v", d.task.ID(), step.Name(), err)
	}
	d.printf("%s: call %s for %s\n", d.task.ID(), call.ID, step.Name())

	spec := d.spec(call)
	spec.Prompt, spec.Schema = prompt, asks.Schema
	ended, got, err := d.run(spec, read)
	if err != nil {
		return d.noEnd(step, call, err)
	}
	if over := d.overNow(); over != nil {
		ended, got = over.end.of(ended.Turns, ended.Usage), returned{}
	}
	// A refused return is a return all the same: what its call left running
	// runs on beside the step's next call, which may still use it.
	if ended.Outcome != callReturned && ended.Outcome != callRefused {
		if err := endAll(spec.Group); err != nil {
			return d.noEnd(step, call, err)
		}
	}
	return d.finish(p, call, ended, got)
}

// runs is where the output of the task's calls goes.
func (d driver) runs() string { return d.path("runs", d.task.Project(), d.task.ID()) }

// spec is what the call on record runs as, but for its prompt and its schema.
// It's the same for the driver that makes the call and one that picks it up.
func (d driver) spec(call Record) agent.Spec {
	called := call.Called()
	return agent.Spec{
		Role:    called.Role,
		Session: called.Session,
		Resume:  !called.Fresh,
		Model:   called.Model,
		Effort:  called.Effort,
		Dirs:    []string{d.Home},
		Output:  filepath.Join(d.runs(), call.ID+".jsonl"),
		Group:   proc.Group{Name: "crew-call-" + d.task.ID() + "-" + call.ID, Dir: d.task.Worktree()},
	}
}

// finish checks what a call that has ended did, and makes the move its return
// leads to, or records that it makes none.
func (d driver) finish(p taskPlace, call Record, ended CallEnded, got returned) error {
	ended.Call, ended.Usage = call.ID, spentAlone(p.records, call.Called().Session, ended.Usage)
	ended = d.check(ended, got)
	if ended.Outcome == callReturned {
		return d.take(p.step.(worker.Caller), ended, got) // only a step with a call has a return
	}
	return d.stay(p.step, ended)
}

// noEnd fails with why crew can't say that a call has ended.
func (d driver) noEnd(step worker.Step, call Record, why error) error {
	return fail("%s stays at %s, with no end on record for its call %s, since %v", d.task.ID(), step.Name(), call.ID, why)
}

// endAll ends everything a call started, and fails when something still runs or
// it can't tell.
func endAll(g proc.Group) error {
	left, err := endCallGroup(g, stopGrace)
	if err == nil && len(left) > 0 {
		err = fmt.Errorf("processes %v still run", left)
	}
	if err != nil {
		return fmt.Errorf("crew couldn't end all it started: %w", err)
	}
	return nil
}

// heldBack is why no call may start for now. It's nobody's failure: the next
// driver tries again.
type heldBack struct{ why string }

func (h heldBack) Error() string { return h.why }

// errTaskOver is why no call may start for a task the user has just ended.
var errTaskOver = errors.New("the task is over")

// mayCall says whether a call may start now. Ask it with the ledger lock held,
// so nothing changes between the answer and the call's record.
func (d driver) mayCall() error {
	now, err := d.current()
	if err != nil {
		return err
	}
	if now.over != nil {
		return errTaskOver
	}
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return err
	}
	if err := refuseIfPaused(p); err != nil {
		return heldBack{err.Error()}
	}
	return d.heldByLimit(p.Name)
}

// endCallGroup ends every process in a call's group, as proc.Group.End does.
// Tests swap it to choose what End reports: nothing left running, a process
// that won't end (which no test can start), or an error.
var endCallGroup = proc.Group.End

// run starts the call spec describes, waits until it exits, and says how it
// ended (reading.end), with what crew takes from its return. A call that can't
// start has ended too: it failed. If the user merges or abandons the task
// meanwhile, run ends the call. run fails only when crew can't read what the
// call did, since then it can't say how the call ended.
func (d driver) run(spec agent.Spec, read reading) (CallEnded, returned, error) {
	call, err := d.agent.Start(spec)
	if err != nil {
		return CallEnded{Outcome: callFailed, Why: "it didn't start: " + err.Error()}, returned{}, nil
	}
	stopWatching := d.endOnceOver(spec.Group)
	last, crash, err := lastReturn(d.agent, call, spec, nil)
	stopWatching()
	if err != nil {
		return CallEnded{}, returned{}, cantRead(spec, err)
	}
	ended, got := read.end(last, crash, spec)
	return ended, got, nil
}

// endOnceOver ends everything a call started once the user has merged or
// abandoned its task, until the function it gives back is called. When it can't
// look, or something won't end, it tries again at its next look.
func (d driver) endOnceOver(g proc.Group) (stop func()) {
	exited, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-exited:
				return
			case <-time.After(lookEvery):
			}
			if d.overNow() != nil {
				endAll(g)
			}
		}
	}()
	return func() { close(exited); <-stopped }
}

// overNow is how the user has ended the task since the driver last looked, or
// nil when they haven't, or crew can't tell.
func (d driver) overNow() *taskEnd {
	now, err := d.current()
	if err != nil {
		return nil
	}
	return now.over
}

func cantRead(spec agent.Spec, err error) error {
	return fmt.Errorf("crew can't read what it did: %w%s", err, seeOutput(spec))
}

func seeOutput(spec agent.Spec) string { return " (its output is in " + spec.Output + ")" }

// stay records the end of step's call, which makes no move. It returns nil, so
// drive's loop makes the step's next call. After a usage limit that call waits
// for another driver, even if the agent gave a time that's already past: this
// one would run into the limit again and again.
func (d driver) stay(step worker.Step, ended CallEnded) error {
	err := d.write(step.Name()+"'s call "+string(ended.Outcome), func(add func(Payload) Record) error {
		add(&ended)
		return nil
	})
	how := howItEnded(ended)
	if err != nil {
		return fail("%s stays at %s, since %s (and crew couldn't record that: %v)", d.task.ID(), step.Name(), how, err)
	}
	if ended.Outcome == callUsageLimited {
		return heldBack{how}
	}
	d.printf("%s stays at %s, since %s\n", d.task.ID(), step.Name(), how)
	return nil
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
	case callStopped:
		return "its call was stopped: " + ended.Why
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

// stepped is the record of next's move, made at the worktree's head. A move
// that ends the task needs no worktree: crew cleanup may have removed it.
func (d driver) stepped(next stepMove) (*Stepped, error) {
	head, err := git(d.task.Worktree(), "rev-parse", "HEAD")
	if _, ongoing := next.to.(worker.Ongoing); err != nil && ongoing {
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
