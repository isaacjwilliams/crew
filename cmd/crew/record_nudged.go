package main

import "errors"

// Nudged, a nudged record, says crew nudge, a command crew no longer has, found that
// the task's worker had ended its turn mid-task, and what it did about it:
//   - Resumed, with Head: it resumed the worker, with the branch at Head.
//   - Head alone: the worker had stalled again at Head, with no change of
//     status since, so it asked the lead a nudge question instead.
//   - Neither: the worktree isn't on this machine, so it asked the lead.
//
// Only crew migrate writes one now, for each nudge that an older ledger's Logs hold
// (migrateNudges). Only that migration looks for one, so that a second run adds
// none. crew keeps the kind to read the records a ledger has.
type Nudged struct {
	Head    string `json:"head,omitempty"`
	Resumed bool   `json:"resumed,omitempty"`
}

func init() { registerPayload("nudged", &Nudged{}) }

func (r Record) Nudged() *Nudged { p, _ := r.Payload.(*Nudged); return p }

func (n *Nudged) check() error {
	if n.Resumed && n.Head == "" {
		return errors.New("a nudged record that resumed the worker needs the head of its branch")
	}
	return nil
}
