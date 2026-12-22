package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// CallEnded, a call_ended record, says how a call ended and what it cost. When
// the call's return makes a move, both are written in the same commit.
type CallEnded struct {
	Call    string      `json:"call"` // the called record
	Outcome CallOutcome `json:"outcome"`
	// Why is every reason crew refused the return, the agent's error, or how
	// the call was cut short or failed to start.
	Why string `json:"why,omitempty"`
	// Died is whether a call cut short died, or its driver did. Otherwise crew
	// ended it on purpose: for a pause, say, or a task that's over. Only a call
	// that died counts toward its step's limit (triesAt).
	Died bool `json:"died,omitempty"`
	// Until is when the usage limit that ended the call lifts, if the agent
	// said. No call of the project starts before it (heldByLimit).
	Until time.Time `json:"until,omitzero"`
	Turns int       `json:"turns"` // the agent's count, as agent.Return gives it
	// Usage is what this call spent, so a step's cost is the sum of its calls'.
	// The agent reports its session's totals, so crew takes off the earlier calls
	// those include (see Exited).
	Usage agent.Usage `json:"usage"`
	// Exited is whether the call's process exited of its own accord. Only then
	// do the session's later totals include what it spent.
	Exited bool            `json:"exited,omitempty"`
	Result json.RawMessage `json:"result,omitempty"` // what the call returned, once crew's checks passed
}

// A CallOutcome is how a call ended, in crew's words.
type CallOutcome string

const (
	callReturned     CallOutcome = "returned"      // with a return crew's checks passed
	callRefused      CallOutcome = "refused"       // with a return crew's checks refused, for Why
	callCutShort     CallOutcome = "cut_short"     // before it was done: for a pause, say, or its process died
	callUsageLimited CallOutcome = "usage_limited" // at a usage limit, which lifts at Until if the agent said when
	callCannotResume CallOutcome = "cannot_resume" // the agent can't resume the session: the next call starts afresh
	callFailed       CallOutcome = "failed"        // with any other error from the agent, in Why
	callStopped      CallOutcome = "stopped"       // the user stopped the task
)

var callOutcomes = []CallOutcome{callReturned, callRefused, callCutShort, callUsageLimited, callCannotResume,
	callFailed, callStopped}

func init() { registerPayload("call_ended", &CallEnded{}) }

func (r Record) CallEnded() *CallEnded { p, _ := r.Payload.(*CallEnded); return p }

func (c *CallEnded) check() error {
	switch {
	case c.Call == "":
		return errors.New("a call_ended record needs its call")
	case !slices.Contains(callOutcomes, c.Outcome):
		return fmt.Errorf("'%s' isn't how a call ends: give one of %s", c.Outcome, orList(callOutcomes))
	case c.Outcome == callRefused && c.Why == "":
		return errors.New("a call_ended record of a refused return needs why")
	case c.Outcome == callFailed && c.Why == "":
		return errors.New("a call_ended record of a failed call needs why")
	case c.Outcome != callCutShort && c.Died:
		return errors.New("a call_ended record says a call died only when it was cut short")
	case (c.Outcome == callReturned) != (c.Result != nil):
		return errors.New("a call_ended record holds a result when its call returned, and only then")
	case c.Outcome != callUsageLimited && !c.Until.IsZero():
		return errors.New("a call_ended record says when a usage limit lifts only for a call that reached one")
	}
	return nil
}

// A usage limit with no lift time waits for the user to lift it (LimitLifted).
func (c *CallEnded) adds() string {
	if c.Outcome == callUsageLimited && c.Until.IsZero() {
		return kindOpenLimit
	}
	return ""
}

func (c *CallEnded) names() link { return link{c.Call, kindCall, "ends"} }
