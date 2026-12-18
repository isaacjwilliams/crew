package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A stepMove is a move the driver makes: its method in package worker, and the
// step it enters.
type stepMove struct {
	name string
	to   worker.Step
}

// returned is what crew takes from a call's return: the question it asks or,
// with none, the move its result leads to.
type returned struct {
	question string
	next     stepMove
}

// A reading decodes a step's return, or says why it isn't one.
type reading func(json.RawMessage) (returned, error)

// readingOf is how the driver reads what step's call returns, or nil for a
// step it can't run yet. Each step is added here with its own checks, the
// records its result becomes and its prompt. The ones here are enough to run a
// task through several moves, to a question.
func readingOf(step worker.Step) reading {
	switch s := step.(type) {
	case worker.Observing:
		return readAs(func(r worker.Observed) stepMove {
			if len(r.Findings) > 0 {
				return stepMove{"Found", s.Found(r)}
			}
			return stepMove{"Nothing", s.Nothing(r)}
		})
	case worker.AddressingObserver:
		return readAs(func(r worker.Addressed) stepMove { return stepMove{"Addressed", s.Addressed(r)} })
	case worker.SecurityReviewing:
		return readAs(func(r worker.SecurityReviewed) stepMove {
			if len(r.Findings) > 0 {
				return stepMove{"Found", s.Found(r)}
			}
			return stepMove{"Nothing", s.Nothing(r)}
		})
	}
	return nil
}

// readAs reads a return whose result is an R, and makes next's move from it.
func readAs[R any](next func(R) stepMove) reading {
	return func(b json.RawMessage) (returned, error) {
		ret, err := worker.ParseReturn[R](b)
		if err != nil {
			return returned{}, err
		}
		if ret.Result == nil {
			return returned{question: strings.TrimSpace(ret.Question)}, nil
		}
		return returned{next: next(*ret.Result)}, nil
	}
}

// end says how a call ended, from its last return (nil when no turn ended) and
// crash (why its process didn't exit of its own accord, nil if it did), and
// what crew takes from a return it doesn't refuse. The first that holds:
//   - no turn ended: the call was cut short;
//   - the last turn ended at a usage limit or in the agent's error: that,
//     whatever the process did next;
//   - the process didn't exit of its own accord: cut short too, since a later
//     turn might have replaced the last return;
//   - otherwise crew takes the return, or refuses it.
//
// Where the agent gave no reason, the reason names the call's output.
func (read reading) end(last *agent.Return, crash error, output string) (CallEnded, returned) {
	ended := CallEnded{Exited: crash == nil}
	seeOutput := " (its output is in " + output + ")"
	if last == nil {
		why := "it exited before a turn ended"
		if crash != nil {
			why += ": " + crash.Error()
		}
		ended.Outcome, ended.Why = callCutShort, why+seeOutput
		return ended, returned{}
	}
	ended.Turns, ended.Usage = last.Turns, last.Usage
	limit, limited := errors.AsType[agent.UsageLimit](last.Err)
	switch {
	case limited:
		ended.Outcome, ended.Until = callUsageLimited, limit.Until
	case last.Err != nil && !errors.Is(last.Err, agent.ErrNoResult):
		// agent.ErrCannotResume counts as the agent's error like any other:
		// crew doesn't yet record a resume that can't be made as such.
		ended.Outcome, ended.Why = callFailed, cmp.Or(last.Err.Error(), "the agent gave no reason"+seeOutput)
	case crash != nil:
		ended.Outcome, ended.Why = callCutShort, "it didn't exit of its own accord after a turn ended: "+crash.Error()+seeOutput
	default:
		got, err := read.take(*last)
		if err != nil {
			ended.Outcome, ended.Why = callRefused, err.Error()
			return ended, returned{}
		}
		ended.Outcome, ended.Result = callReturned, last.Result
		return ended, got
	}
	return ended, returned{}
}

// take is what crew takes from a call's return, read as its step's. Its error
// says why crew refuses the return: in the agent's own words, when its turn
// ended with no result that meets the schema.
func (read reading) take(ret agent.Return) (returned, error) {
	if ret.Err == nil {
		return read(ret.Result)
	}
	if ret.Message == "" {
		return returned{}, ret.Err
	}
	return returned{}, fmt.Errorf("%w: %s", ret.Err, ret.Message)
}
