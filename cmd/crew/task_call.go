package main

// The call a driven task has open, as crew sees it from this machine: whether the
// task's worker is running, for crew status, crew dispatch and crew upgrade.

import (
	"cmp"
	"sync"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// A taskCall is the task's last call, while that has no end on record. The zero
// one is of a task with no such call, or whose driver has left it. A reviewer's call
// counts as its worker running, like any other of the task's.
type taskCall struct {
	state      callState
	since      time.Time      // when it started, of a call at work
	background backgroundWork // what still runs, once its turn has ended
}

type callState int

const (
	noCall     callState = iota
	callAtWork           // it's running: its turn hasn't ended
	callIdle             // its turn has ended, and its driver waits on what it left running
	callUnseen           // it was made on another machine, so only that one can tell
)

// callUnseenHere is what crew says of a call it can't see.
const callUnseenHere = "call can't be seen from this machine"

// openCall is the call t has open. A driver holds its task's lock for as long as it
// waits on a call, so when the lock is free, nobody waits on this one.
func (c *Crew) openCall(t Task) taskCall {
	open := t.stepStatus().openCall
	switch {
	case open == nil:
		return taskCall{}
	case open.Called().Host != c.Host:
		return taskCall{state: callUnseen}
	}
	if lock, err := c.driverLock(t); err == nil {
		lock.Close()
		return taskCall{}
	}
	got := callsRead.progress(driver{Crew: c, task: t}.spec(*open))
	if !got.BetweenTurns() {
		return taskCall{state: callAtWork, since: open.At}
	}
	// Shaped as a goal lead's is, so status words both alike.
	idle := taskCall{state: callIdle}
	for _, description := range got.Background() {
		piece := backgroundPiece{description: cmp.Or(description, "work with no description")}
		idle.background.running = append(idle.background.running, piece)
	}
	return idle
}

// taskCalls are the calls that every project's tasks have open, by the task's file.
type taskCalls map[string]taskCall

func (c *Crew) taskCalls() taskCalls {
	calls := taskCalls{}
	for _, t := range c.tasks("") {
		calls[t.Path] = c.openCall(t)
	}
	return calls
}

// count is how many calls are in this state.
func (calls taskCalls) count(state callState) int {
	n := 0
	for _, call := range calls {
		if call.state == state {
			n++
		}
	}
	return n
}

// wording is what crew status says of the call in its worker column.
func (call taskCall) wording() wording {
	switch call.state {
	case callAtWork:
		return same("call running " + lasted(time.Since(call.since)))
	case callIdle:
		return shortened(call.background.idleText())
	case callUnseen:
		return shortened(callUnseenHere)
	}
	return wording{}
}

// callsRead keeps how far crew has read each open call's output, since the live
// view asks every few seconds and an output grows to megabytes.
var callsRead = callReads{read: map[string]*callOutput{}}

type callReads struct {
	mu   sync.Mutex
	read map[string]*callOutput // by the output's path
}

// progress is how far the call that runs as spec has got. When crew can't read the
// output, as before the call has written any, that's as far as it had when last read.
func (r *callReads) progress(spec agent.Spec) agent.Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	output, ok := r.read[spec.Output]
	if !ok {
		output = &callOutput{}
		r.read[spec.Output] = output
	}
	// To read an output, the agent needs none of its options.
	output.readEvents(claudecode.New(claudecode.Config{}), spec)
	return output.progress
}
