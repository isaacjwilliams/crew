package main

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// noLimit is the deadline of a call's background work. A worker's step has no
// limit, so it's longer than any work should take. With none set, the agent's
// own short one would stop work that a turn starts once the input has closed.
const noLimit = 7 * 24 * time.Hour

// call runs the call of step, which the task entered at the record at, and
// makes the move its return leads to, as read decodes it. Every call starts a
// fresh session.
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
		Role:     called.Role,
		Session:  called.Session,
		Prompt:   d.prompt(step),
		Schema:   asks.Schema,
		Model:    called.Model,
		Effort:   called.Effort,
		Dirs:     []string{d.Home},
		Deadline: noLimit,
		Output:   filepath.Join(runs, id+".jsonl"),
		Group:    proc.Group{Name: "crew-call-" + d.task.ID() + "-" + id, Dir: d.task.Worktree()},
	}
	running, err := d.agent.Start(spec)
	if err != nil {
		return d.stay(step, CallEnded{Call: id, Outcome: callFailed, Why: "it didn't start: " + err.Error()})
	}
	ret, exited, err := d.follow(spec, running)
	if err != nil {
		return fail("%s's call %s: %v (its output is in %s)", d.task.ID(), id, err, spec.Output)
	}
	ended, got := read.end(ret)
	ended.Call, ended.Exited = id, exited
	if ended.Outcome != callReturned {
		return d.stay(step, ended)
	}
	return d.move(step, ended, got)
}

// How often follow looks for what a call has done.
const followEvery = 100 * time.Millisecond

// follow waits until the call exits. It gives the call's last return, since
// background work can start a turn after one that returned, and whether the
// call exited of its own accord. It fails when the call returned nothing, or
// crashed after a return crew could take: the crash may have cut off a later
// turn, whose return would have replaced that one.
//
// A call exits only once its input closes, which follow does when a turn has
// ended and no background work runs. The driver sends the call no messages, so
// there's none to wait for.
func (d driver) follow(spec agent.Spec, call agent.Call) (ret agent.Return, exited bool, err error) {
	done := make(chan error, 1)
	go func() { done <- call.Wait() }()
	var offset int64
	returned, background := false, false
	// catchUp takes in what the call has done since it last did.
	catchUp := func() error {
		events, next, err := d.agent.Read(spec, offset)
		offset = next
		for _, e := range events {
			switch e := e.(type) {
			case agent.Background:
				background = len(e.Running) > 0
			case agent.TurnEnded:
				ret, returned = e.Return, true
			}
		}
		return err
	}
	for {
		select {
		case waitErr := <-done:
			if err := catchUp(); err != nil {
				return ret, false, err
			}
			if !returned || (waitErr != nil && ret.Err == nil) {
				return ret, false, errors.Join(errors.New("it exited before its work was done"), waitErr)
			}
			return ret, waitErr == nil, nil
		case <-time.After(followEvery):
		}
		err := catchUp()
		idle := returned && !background
		if idle || err != nil {
			if closeErr := call.CloseInput(); closeErr != nil {
				d.warn("couldn't close the input of %s's call: %v", d.task.ID(), closeErr)
			}
		}
		if err != nil {
			<-done // so the driver never lets go of a task whose call still runs
			return ret, false, err
		}
	}
}

// stay records a call that makes no move, and fails with how it ended.
func (d driver) stay(step worker.Caller, ended CallEnded) error {
	err := d.write(step.Name()+"'s call "+string(ended.Outcome), func(add func(Payload) Record) error {
		add(&ended)
		return nil
	})
	why := string(ended.Outcome)
	if ended.Why != "" {
		why += ": " + ended.Why
	}
	if err != nil {
		return fail("%s's call for %s ended (%s), but crew couldn't record it: %v", d.task.ID(), step.Name(), why, err)
	}
	return fail("%s stays at %s: its call ended %s", d.task.ID(), step.Name(), why)
}

// move records the end of step's call, its question if it asked one, and the
// step the task enters, in one commit.
func (d driver) move(step worker.Caller, ended CallEnded, got returned) error {
	next := got.next
	err := d.write("from "+step.Name(), func(add func(Payload) Record) error {
		head, err := git(d.task.Worktree(), "rev-parse", "HEAD")
		if err != nil {
			return err
		}
		add(&ended)
		if got.question != "" {
			q := workersQuestion(d.task)
			q.Text = got.question
			asked := add(&q)
			if err := errors.Join(d.task.listQuestions(asked), d.task.Log(asked.askedLine())); err != nil {
				return err
			}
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
	if err != nil {
		return fail("%s stays at %s: its call returned, but crew couldn't record the move: %v", d.task.ID(), step.Name(), err)
	}
	d.printf("%s: %s, now %s\n", d.task.ID(), next.name, next.to.Name())
	return nil
}
