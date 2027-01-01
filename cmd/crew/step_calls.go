package main

// The calls a task's steps made, as its records have them.

import (
	"cmp"
	"time"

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

// ended is what the record of the call's end says: nothing while it has none.
func (c stepCall) ended() *CallEnded { return cmp.Or(c.end.CallEnded(), &CallEnded{}) }

// ranOnlyInSteps is whether every call made for the task with these records is
// on record with its step. It's false for a task begun before crew ran tasks in
// steps, even once crew migrate has put it on one.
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
