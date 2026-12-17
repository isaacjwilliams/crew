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

// end is how a call ended and, for a return crew accepts, what crew takes from
// it. ret is the call's last return, and crash is why it didn't exit of its own
// accord, if it didn't.
func (read reading) end(ret agent.Return, crash error) (CallEnded, returned) {
	ended := CallEnded{Turns: ret.Turns, Usage: ret.Usage, Exited: crash == nil}
	if limit, ok := errors.AsType[agent.UsageLimit](ret.Err); ok {
		ended.Outcome, ended.Until = callUsageLimited, limit.Until
		return ended, returned{}
	}
	if ret.Err != nil && !errors.Is(ret.Err, agent.ErrNoResult) {
		ended.Outcome, ended.Why = callFailed, cmp.Or(ret.Err.Error(), "the agent gave no reason")
		return ended, returned{}
	}
	if crash != nil {
		// It may have cut off a later turn, whose return would replace this one.
		ended.Outcome, ended.Why = callCutShort, "it crashed after a turn ended: "+crash.Error()
		return ended, returned{}
	}
	got, err := read.take(ret)
	if err != nil {
		ended.Outcome, ended.Why = callRefused, err.Error()
		return ended, returned{}
	}
	ended.Outcome, ended.Result = callReturned, ret.Result
	return ended, got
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
