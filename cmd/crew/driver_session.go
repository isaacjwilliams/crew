package main

import (
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// sessionFor is the session a call made as next runs in, and whether it's a
// fresh one. A worker call would resume the task's worker session, and a side
// call the session of the step's call before it, if crew refused that one's
// return: what it did is still there, so only the return is made again. It's the
// same step after a Committed move too (stepBefore). Any other side call starts
// afresh.
//
// Neither resumes a session whose last call shows it shouldn't: the agent
// couldn't resume it, it ran on another host or with another model, effort or
// fingerprint, it reviewed another range, or the session has gone cold since that
// call was last active.
//
// The worker session's own last call is the one judged, not the task's:
// that may be a side call, which says nothing of the worker's session.
func (d driver) sessionFor(records []Record, next Called) (session string, fresh bool) {
	last, ok := lastDriverRecord(records, func(r Record) bool {
		c := r.Called()
		if next.Worker {
			return c != nil && c.Worker
		}
		return c != nil
	})
	if !ok {
		return agent.NewUUID(), true
	}
	ended, ok := endOf(records, last.ID)
	if !ok {
		return agent.NewUUID(), true
	}
	was, outcome := last.Called(), ended.CallEnded().Outcome
	idle := time.Since(ended.lastActive())
	redoesRefused := outcome == callRefused && callsSince(records, Record{ID: next.Step})[last.ID]
	if !next.Worker && !redoesRefused || outcome == callCannotResume ||
		was.Host != next.Host || was.Model != next.Model || was.Effort != next.Effort || was.Fingerprint != next.Fingerprint || was.Range != next.Range ||
		d.agent.Cold(idle, lastContext(records, was.Session)) {
		return agent.NewUUID(), true
	}
	return was.Session, false
}

// endOf is the call_ended record of the call on record as call.
func endOf(records []Record, call string) (Record, bool) {
	return lastDriverRecord(records, func(r Record) bool { e := r.CallEnded(); return e != nil && e.Call == call })
}

// lastContext is the context the session's last request sent, as the last of
// its calls to report one gave it, or 0 when none did.
func lastContext(records []Record, session string) int {
	if last, ok := lastContextReport(records, session); ok {
		return last.CallEnded().Usage.Context
	}
	return 0
}

// lastContextReport is the call_ended record of the last of the session's calls
// to report its context. A call that ends with no usage reports none.
func lastContextReport(records []Record, session string) (Record, bool) {
	inSession := callsOn(records, func(c *Called) bool { return c.Session == session })
	return lastDriverRecord(records, func(r Record) bool {
		e := r.CallEnded()
		return e != nil && inSession[e.Call] && e.Usage.Context > 0
	})
}

// callsOn are the IDs of the calls on record that is picks.
func callsOn(records []Record, is func(*Called) bool) map[string]bool {
	calls := map[string]bool{}
	for _, r := range records {
		if c := r.Called(); c != nil && is(c) {
			calls[r.ID] = true
		}
	}
	return calls
}

// callsOfStep are the IDs of the calls of step, each time the task was in it.
func callsOfStep(records []Record, step worker.Step) map[string]bool {
	entered := map[string]bool{}
	for _, r := range records {
		if s := r.Stepped(); s != nil && s.Step == step.Name() {
			entered[r.ID] = true
		}
	}
	return callsOn(records, func(c *Called) bool { return entered[c.Step] })
}

// spentAlone is what a call in session spent on its own, from totals, the
// session's as the call ended. Those count the session's earlier calls that
// exited of their own accord (see agent.Usage), so what their records hold
// comes off, model by model; a model the call spent nothing on is left out.
// Totals of zero, as a crash's may be, say nothing: the call records no usage,
// and what it spent falls to the session's next call.
//
// Say call A exits after spending 10 tokens, and B reports totals of 25: B
// records 15. If B is killed rather than exit, C's totals leave B out: C
// reports 30 and records 20. If B reports totals of zero instead, it records
// nothing, and C, reporting 45, records 35, its own 20 and B's 15.
func spentAlone(records []Record, session string, totals agent.Usage) agent.Usage {
	if totals.Total().Tokens() == 0 {
		return agent.Usage{}
	}
	inSession := callsOn(records, func(c *Called) bool { return c.Session == session })
	earlier := map[string]agent.Spend{}
	for _, r := range records {
		if e := r.CallEnded(); e != nil && inSession[e.Call] && e.Exited {
			for model, s := range e.Usage.Models {
				earlier[model] = earlier[model].Plus(s)
			}
		}
	}
	alone := agent.Usage{Models: map[string]agent.Spend{}, Context: totals.Context}
	for model, s := range totals.Models {
		if own := s.Minus(earlier[model]); own.Tokens() > 0 {
			alone.Models[model] = own
		}
	}
	return alone
}
