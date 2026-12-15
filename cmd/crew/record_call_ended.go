package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// CallEnded, a call_ended record, says how a call ended and what it cost. The
// driver will write it with the move the call's return makes, in the same
// commit. Nothing writes one yet.
type CallEnded struct {
	Call    string      `json:"call"` // the called record
	Outcome CallOutcome `json:"outcome"`
	Why     string      `json:"why,omitempty"`
	Turns   int         `json:"turns"`
	// Usage is the call's own share of its session's tokens, each model's
	// apart, with their cost in dollars and the last request's context.
	Usage  agent.Usage     `json:"usage"`
	Exited bool            `json:"exited,omitempty"` // its process exited normally, so a resume restores its spend
	Result json.RawMessage `json:"result,omitempty"` // the call's return, once crew's checks passed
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
	case c.Result != nil && c.Outcome != callReturned:
		return fmt.Errorf("a call_ended record keeps a result only for a call that returned, not for one %s", c.Outcome)
	}
	return nil
}

func (c *CallEnded) names() link { return link{c.Call, kindCall, "ends"} }
