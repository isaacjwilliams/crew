package main

// The calls a task's steps made, as its records have them.

import (
	"slices"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// stepCall is an agent call one of a task's steps made.
type stepCall struct {
	step    string // as stepRow names it
	session string
	began   time.Time
	end     Record // its call_ended record, or the zero Record when it has none yet
}

// stepCalls are the calls on record, oldest first.
func stepCalls(records []Record) []stepCall {
	steps, ends := map[string]string{}, map[string]Record{}
	var calls []stepCall
	ordered := inOrder(records)
	for _, r := range ordered {
		if s := r.Stepped(); s != nil {
			steps[r.ID] = stepRow(s.Step)
		}
		if e := r.CallEnded(); e != nil {
			ends[e.Call] = r
		}
	}
	for _, r := range ordered {
		if c := r.Called(); c != nil {
			calls = append(calls, stepCall{steps[c.Step], c.Session, r.At, ends[r.ID]})
		}
	}
	return calls
}

// exited is whether the call's process exited of its own accord (CallEnded.Exited).
func (c stepCall) exited() bool {
	e := c.end.CallEnded()
	return e != nil && e.Exited
}

// leftByItsDriver is whether another driver than its own recorded its end.
func (c stepCall) leftByItsDriver() bool {
	e := c.end.CallEnded()
	return e != nil && e.leftByItsDriver()
}

// usage is what the call's records say it spent: nothing until it ends, or when
// crew couldn't tell.
func (c stepCall) usage() agent.Usage {
	if e := c.end.CallEnded(); e != nil {
		return e.Usage
	}
	return agent.Usage{}
}

// ranOnlyInSteps is whether every call made for the task with these records is
// on record with its step. It's false for a task crew dispatched before it ran
// tasks in steps, even once crew migrate has put it on one.
func ranOnlyInSteps(records []Record) bool { return isDriven(records) && !migratedOntoStep(records) }

// stepRow is the name of a step's row in a report: "Addressing review".
func stepRow(name string) string { return sentence(stepNameWords(name)) }

// callingSteps are the rows of the steps that make calls, in the order a task
// meets them.
var callingSteps = func() []string {
	var rows []string
	for _, step := range worker.EveryStep {
		if _, calls := step.(worker.Caller); calls {
			rows = append(rows, stepRow(step.Name()))
		}
	}
	return rows
}()

// droppedSteps are the rows that aren't in known, sorted, each once: those of
// steps this crew no longer has.
func droppedSteps(rows, known []string) []string {
	dropped := slices.DeleteFunc(slices.Sorted(slices.Values(rows)), func(row string) bool { return slices.Contains(known, row) })
	return slices.Compact(dropped)
}
