package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// call runs the call of step, which the task entered at the record at, and
// makes the move its return leads to, as read decodes it. Every call starts a
// fresh session, and has no deadline: a step runs for as long as its work does.
//
// A call that gives no return to read gets no end on record, so no other call
// starts beside what it may have left running (current).
func (d driver) call(at Record, step worker.Caller, read reading) error {
	asks := step.Call()
	called := &Called{
		Step:        at.ID,
		Role:        asks.Role,
		Session:     agent.NewUUID(),
		Fresh:       true,
		Worker:      asks.Session == worker.WorkerSession,
		Model:       cmp.Or(asks.Model, d.task.Model()),
		Effort:      d.task.Effort(),
		Fingerprint: d.agent.Fingerprint(asks.Role),
		Host:        d.Host,
	}
	runs := d.path("runs", d.task.Project(), d.task.ID())
	if err := os.MkdirAll(runs, 0o755); err != nil {
		return err
	}
	var id string
	err := d.write("call for "+step.Name(), func(add func(Payload) Record) error {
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
		Prompt:  d.prompt(step),
		Schema:  asks.Schema,
		Model:   called.Model,
		Effort:  called.Effort,
		Dirs:    []string{d.Home},
		Output:  filepath.Join(runs, id+".jsonl"),
		Group:   proc.Group{Name: "crew-call-" + d.task.ID() + "-" + id, Dir: d.task.Worktree()},
	}
	ret, err := d.run(spec)
	if err != nil {
		if output, statErr := os.Stat(spec.Output); statErr == nil && output.Size() > 0 {
			err = fmt.Errorf("%w (its output is in %s)", err, spec.Output)
		}
		return fail("%s stays at %s, with no end on record for its call %s: %v", d.task.ID(), step.Name(), id, err)
	}

	ended := CallEnded{Call: id, Turns: ret.Turns, Usage: ret.Usage, Exited: true}
	got, err := read.take(ret)
	if err != nil {
		ended.Outcome, ended.Why = callRefused, err.Error()
		return d.refuse(step, ended)
	}
	ended.Outcome, ended.Result = callReturned, ret.Result
	return d.move(step, ended, got)
}

// run starts the call spec describes, waits until it exits, and gives its last
// return. It fails when the call gave none: it didn't start, its turn never
// ended, or ended with the agent's own error, or crew can't read what it did.
// It fails too when the call didn't exit of its own accord, which may have cut
// off a later turn, whose return would replace the last one here.
func (d driver) run(spec agent.Spec) (agent.Return, error) {
	call, err := d.agent.Start(spec)
	if err != nil {
		return agent.Return{}, fmt.Errorf("it didn't start: %w", err)
	}
	last, crash, err := lastReturn(d.agent, call, spec)
	switch {
	case err != nil:
		err = fmt.Errorf("crew can't read what it did: %w", err)
	case last == nil:
		err = errors.New("it exited before a turn ended")
	case last.Err != nil && !errors.Is(last.Err, agent.ErrNoResult):
		err = fmt.Errorf("its last turn ended in an error: %w", last.Err)
	}
	if crash != nil {
		err = errors.Join(err, fmt.Errorf("it didn't exit of its own accord: %w", crash))
	}
	if err != nil {
		return agent.Return{}, err
	}
	return *last, nil
}

// refuse records the end of step's call, whose return crew refused, and fails
// with the reason.
func (d driver) refuse(step worker.Caller, ended CallEnded) error {
	err := d.write("refused "+step.Name()+"'s return", func(add func(Payload) Record) error {
		add(&ended)
		return nil
	})
	why := ended.Why
	if err != nil {
		why += fmt.Sprintf(" (and crew couldn't record that: %v)", err)
	}
	return fail("%s stays at %s, since crew refused its call's return: %s", d.task.ID(), step.Name(), why)
}

// move records the end of step's call, its question if it asked one, and the
// step the task enters, in one commit. It lists the question after that commit,
// under the same ledger lock, so no answer can settle the question before its
// item is written.
func (d driver) move(step worker.Caller, ended CallEnded, got returned) error {
	defer d.unlock()
	next := got.next
	var asked Record
	err := d.lock()
	if err == nil {
		err = d.record("from "+step.Name(), func(add func(Payload) Record) error {
			head, err := git(d.task.Worktree(), "rev-parse", "HEAD")
			if err != nil {
				return err
			}
			add(&ended)
			if got.question != "" {
				q := workersQuestion(d.task)
				q.Text = got.question
				asked = add(&q)
				// A question makes the same move from every step. It names the
				// question's record, so it can't be made any sooner.
				next = stepMove{"Asked", worker.Asked(step, asked.ID)}
			}
			data, err := worker.Data(next.to)
			if err != nil {
				return err
			}
			add(&Stepped{Step: next.to.Name(), Move: next.name, Head: head, Data: data})
			return nil
		})
	}
	if err != nil {
		return fail("%s goes no further: its call %s returned, but crew couldn't record the move from %s: %v", d.task.ID(), ended.Call, step.Name(), err)
	}
	if got.question != "" {
		d.list(asked)
	}
	d.printf("%s: %s, now %s\n", d.task.ID(), next.name, next.to.Name())
	return nil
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
