package main

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// call runs the call of step, which the task entered at the record at, and
// makes the move its return leads to. Every call starts a fresh session.
func (d driver) call(at Record, step worker.Caller) error {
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
	err := d.write("call for "+step.Name(), func(records []Record) error {
		r := newRecord("drive", records)
		r.Payload = called
		id = r.ID
		return d.task.AddRecords(r)
	})
	if err != nil {
		return fail("no call started for %s's step %s, since crew couldn't record it: %v", d.task.ID(), step.Name(), err)
	}
	d.printf("%s: call %s for %s\n", d.task.ID(), id, step.Name())

	// Deadline stays zero. It limits only background work that outlasts the
	// call's input, and follow closes the input once none is left.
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
	ended := &CallEnded{Call: id}
	running, err := d.agent.Start(spec)
	if err != nil {
		ended.Outcome, ended.Why = callFailed, "it didn't start: "+err.Error()
		return d.stay(step, ended)
	}
	ret, exited, err := d.follow(spec, running)
	if err != nil {
		return fail("%s's call %s: %v", d.task.ID(), id, err)
	}
	ended.Turns, ended.Usage, ended.Exited = ret.Turns, ret.Usage, exited

	limit, limited := errors.AsType[agent.UsageLimit](ret.Err)
	switch {
	case limited:
		ended.Outcome, ended.Until = callUsageLimited, limit.Until
	case ret.Err != nil && !errors.Is(ret.Err, agent.ErrNoResult):
		ended.Outcome, ended.Why = callFailed, cmp.Or(ret.Err.Error(), "the agent gave no reason")
	default:
		got, refusals := d.check(ret, readingOf(step))
		if len(refusals) == 0 {
			ended.Outcome, ended.Result = callReturned, ret.Result
			return d.move(step, ended, got)
		}
		ended.Outcome, ended.Why = callRefused, strings.Join(refusals, "; ")
	}
	return d.stay(step, ended)
}

// How often follow looks for what a call has done.
const followEvery = 100 * time.Millisecond

// follow waits until the call exits. It gives the call's last return, since
// background work can start a turn after one that returned, and whether the
// call exited of its own accord. It fails when the call returned nothing.
//
// A call exits only once its input closes, which follow does when a turn has
// ended and no background work runs. The driver sends the call no messages, so
// there's none to wait for.
func (d driver) follow(spec agent.Spec, call agent.Call) (ret agent.Return, exited bool, err error) {
	done := make(chan error, 1)
	go func() { done <- call.Wait() }()
	var offset int64
	returned, background := false, false
	// read takes in what the call has done since the last read.
	read := func() error {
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
			if err := read(); err != nil {
				return ret, false, err
			}
			if !returned {
				return ret, false, errors.Join(errors.New("it exited before its turn ended"), waitErr)
			}
			return ret, waitErr == nil, nil
		case <-time.After(followEvery):
		}
		err := read()
		if err != nil || returned && !background {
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
func (d driver) stay(step worker.Caller, ended *CallEnded) error {
	err := d.write(step.Name()+"'s call "+string(ended.Outcome), func(records []Record) error {
		r := newRecord("drive", records)
		r.Payload = ended
		return d.task.AddRecords(r)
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
func (d driver) move(step worker.Caller, ended *CallEnded, got returned) error {
	head, err := git(d.task.Worktree(), "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	next := got.next
	err = d.write("from "+step.Name(), func(records []Record) error {
		var rs []Record
		add := func(p Payload) Record {
			r := newRecord("drive", append(records, rs...))
			r.Payload = p
			rs = append(rs, r)
			return r
		}
		add(ended)
		var asked []Record
		if got.question != "" {
			q := workersQuestion(d.task)
			q.Text = got.question
			asked = append(asked, add(&q))
			next = stepMove{"Asked", worker.Asked(step, asked[0].ID)}
		}
		data, err := worker.Data(next.to)
		if err != nil {
			return err
		}
		add(&Stepped{Step: next.to.Name(), Move: next.name, Head: head, Data: data})
		if err := d.task.AddRecords(rs...); err != nil {
			return err
		}
		for _, q := range asked {
			if err := errors.Join(d.task.listQuestions(q), d.task.Log(q.askedLine())); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fail("%s stays at %s: its call returned, but crew couldn't record the move: %v", d.task.ID(), step.Name(), err)
	}
	d.printf("%s: %s, now %s\n", d.task.ID(), next.name, next.to.Name())
	return nil
}
