package main

import (
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// sessionFor is the session a call made as next runs in, and whether it's a
// fresh one. A side call's is always fresh. A worker call resumes the task's
// worker session, unless that session's last call shows it shouldn't: there's
// none, the agent couldn't resume it, it ran on another host or with another
// model, effort or fingerprint, or the session has gone cold since it ended.
//
// The worker session's own last call is the one judged, not the task's newest:
// that may be a side call, which says nothing of the worker's session.
func (d driver) sessionFor(records []Record, next Called) (session string, fresh bool) {
	if !next.Worker {
		return agent.NewUUID(), true
	}
	last, ok := newest(records, func(r Record) bool { c := r.Called(); return c != nil && c.Worker })
	if !ok {
		return agent.NewUUID(), true
	}
	ended, ok := endOf(records, last.ID)
	was := last.Called()
	if !ok || ended.CallEnded().Outcome == callCannotResume ||
		was.Host != next.Host || was.Model != next.Model || was.Effort != next.Effort || was.Fingerprint != next.Fingerprint ||
		d.agent.Cold(time.Since(ended.At), lastContext(records, was.Session)) {
		return agent.NewUUID(), true
	}
	return was.Session, false
}

// endOf is the call_ended record of the call on record as call.
func endOf(records []Record, call string) (Record, bool) {
	return newest(records, func(r Record) bool { e := r.CallEnded(); return e != nil && e.Call == call })
}

// lastContext is the context the session's last request sent, as the newest of
// its calls to report one gave it. A call that ends with no usage reports none.
func lastContext(records []Record, session string) int {
	inSession := sessionCalls(records, session)
	last, _ := newest(records, func(r Record) bool {
		e := r.CallEnded()
		return e != nil && inSession[e.Call] && e.Usage.Context > 0
	})
	if e := last.CallEnded(); e != nil {
		return e.Usage.Context
	}
	return 0
}

// sessionCalls are the IDs of the calls on record in session.
func sessionCalls(records []Record, session string) map[string]bool {
	calls := map[string]bool{}
	for _, r := range records {
		if c := r.Called(); c != nil && c.Session == session {
			calls[r.ID] = true
		}
	}
	return calls
}
