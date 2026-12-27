package main

import (
	"cmp"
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
	// the call died, was cut short, was stopped or failed to start.
	Why string `json:"why,omitempty"`
	// Until is when the usage limit that ended the call lifts, if the agent
	// said. No call of the project starts before it (heldByLimit).
	Until time.Time `json:"until,omitzero"`
	Turns int       `json:"turns"` // the agent's count, as agent.Return gives it
	// Usage is what this call spent, so a step's cost is the sum of its calls'.
	// The agent reports its session's totals, so crew takes off the earlier calls
	// those include (see Exited).
	Usage agent.Usage `json:"usage"`
	// Exited is whether the call's process exited of its own accord. Only then
	// do the session's later totals include what it spent. When crew can't tell,
	// it's false and the call has no Usage.
	Exited bool `json:"exited,omitempty"`
	// LastActive is when a call that another driver left last wrote anything, or
	// when it started if crew finds nothing it wrote. Its end may go on record
	// hours later.
	LastActive time.Time       `json:"last_active,omitzero"`
	Result     json.RawMessage `json:"result,omitempty"` // what the call returned, once crew's checks passed
	// Head is the branch's head as the call ended, in full: the commits since
	// its called record's are the call's own. For a call on another host, it's
	// origin's head, when the branch here holds it once crew has tried to
	// fast-forward to it. It's empty when the branch doesn't, and when origin's
	// lacked the commit the call started on.
	Head string `json:"head,omitempty"`
}

// A CallOutcome is how a call ended, in crew's words.
type CallOutcome string

const (
	callReturned     CallOutcome = "returned"      // with a return crew's checks passed
	callRefused      CallOutcome = "refused"       // with a return crew's checks refused, for Why
	callDied         CallOutcome = "died"          // before it was done, by no choice of crew's: how is in Why
	callCutShort     CallOutcome = "cut_short"     // before it was done, by crew, for a pause, say
	callUsageLimited CallOutcome = "usage_limited" // at a usage limit, which lifts at Until if the agent said when
	callCannotResume CallOutcome = "cannot_resume" // the agent can't resume the session: the next call starts afresh
	callFailed       CallOutcome = "failed"        // with any other error from the agent, in Why
	callStopped      CallOutcome = "stopped"       // the user stopped the task
)

var callOutcomes = []CallOutcome{callReturned, callRefused, callDied, callCutShort, callUsageLimited,
	callCannotResume, callFailed, callStopped}

// kindOpenLimit is a usage limit whose call_ended record gives no time it
// lifts. It holds the project's calls until the user lifts it: crew resume.
const kindOpenLimit = "a usage limit with no lift time"

func init() { registerPayload("call_ended", &CallEnded{}) }

func (r Record) CallEnded() *CallEnded { p, _ := r.Payload.(*CallEnded); return p }

// lastActive is when the call whose end r records was last active, for all crew
// knows.
func (r Record) lastActive() time.Time { return cmp.Or(r.CallEnded().LastActive, r.At) }

// gaveReturn says whether the call returned, whether or not crew took what it
// returned.
func (c *CallEnded) gaveReturn() bool {
	return c.Outcome == callReturned || c.Outcome == callRefused
}

// leftByItsDriver says whether the driver that started the call was gone before the
// call ended, so another one recorded its end: only that one gives LastActive.
func (c *CallEnded) leftByItsDriver() bool { return !c.LastActive.IsZero() }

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
	case c.Outcome == callDied && c.Why == "":
		return errors.New("a call_ended record of a call that died needs why")
	case (c.Outcome == callReturned) != (c.Result != nil):
		return errors.New("a call_ended record holds a result when its call returned, and only then")
	case c.Outcome != callUsageLimited && !c.Until.IsZero():
		return errors.New("a call_ended record says when a usage limit lifts only for a call that reached one")
	}
	return nil
}

func (c *CallEnded) names() link { return link{c.Call, kindCall, "ends"} }

// adds: only a usage limit with no lift time waits for a later record, the
// limit_lifted one.
func (c *CallEnded) adds() string {
	if c.Outcome == callUsageLimited && c.Until.IsZero() {
		return kindOpenLimit
	}
	return ""
}
