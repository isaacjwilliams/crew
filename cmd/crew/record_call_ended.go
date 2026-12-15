package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// CallEnded, a call_ended record, says how a call ended and what it cost. The
// driver will write it with the move the call's return makes, in the same
// commit. Nothing writes one yet.
type CallEnded struct {
	Call    string      `json:"call"` // the called record
	Outcome CallOutcome `json:"outcome"`
	Why     string      `json:"why,omitempty"` // every reason crew refused the return, or the agent's error
	// Until is when the usage limit that failed the call lifts, if the agent
	// said. No call starts for the project before then.
	Until time.Time `json:"until,omitzero"`
	Turns int       `json:"turns"`
	// Usage is the call's own share of its session's spend, kept apart by
	// model, so a step's cost is the sum of its calls'. Its Context is the
	// last request's size.
	Usage  agent.Usage     `json:"usage"`
	Exited bool            `json:"exited,omitempty"` // its process exited of its own accord, so a resume restores its spend
	Result json.RawMessage `json:"result,omitempty"` // what the call returned, once crew's checks passed
}

// A CallOutcome is how a call ended, in crew's words.
type CallOutcome string

const (
	callReturned CallOutcome = "returned"  // with a return crew's checks passed
	callRefused  CallOutcome = "refused"   // with a return crew's checks refused, for Why
	callCutShort CallOutcome = "cut_short" // ended by a pause, a stand-down or a move to another host, or with no return
	callFailed   CallOutcome = "failed"    // with an error from the agent, a usage limit among them
	callTimedOut CallOutcome = "timed_out" // past its step's deadline
	callStopped  CallOutcome = "stopped"   // the user stopped the task
)

var callOutcomes = []CallOutcome{callReturned, callRefused, callCutShort, callFailed, callTimedOut, callStopped}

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
	case (c.Outcome == callReturned) != (c.Result != nil):
		return errors.New("a call_ended record holds a result when its call returned, and only then")
	case c.Outcome != callFailed && !c.Until.IsZero():
		return errors.New("a call_ended record says when a usage limit lifts only for a call that failed")
	}
	return nil
}

func (c *CallEnded) names() link { return link{c.Call, kindCall, "ends"} }
