package main

import (
	"errors"
	"slices"
)

// Nudged, a nudged record, says crew nudge found that the task's worker had
// ended its turn mid-task, and what it did about it:
//   - Resumed, with Head: it resumed the worker, with the branch at Head.
//   - Head alone: the worker had stalled again at Head, with no change of
//     status since, so it asked the lead a nudge question instead.
//   - Neither: the worktree isn't on this machine, so it asked the lead.
//
// crew nudge writes it, and crew migrate wrote one for each nudge a task's Log
// held before then.
//
// It records the nudge beside the question rather than in it: a question crew
// migrate opened from an older ledger carries the time of the migration, not
// of the nudge, and no head, and records never change.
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

// recordNudge records what crew nudge did about the worker's stall.
func (t Task) recordNudge(n Nudged) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	r := newRecord("crew nudge", records)
	r.Payload = &n
	return t.AddRecords(r)
}

// NudgedWithoutProgress: crew nudge last resumed the worker with its branch at
// head (so there's no new commit since), and the task's status hasn't changed
// since.
func (t Task) NudgedWithoutProgress(head string) (bool, error) {
	records, err := t.Records()
	if err != nil {
		return false, err
	}
	for _, r := range slices.Backward(nudgeHistory(records)) {
		switch n := r.Nudged(); {
		case r.StatusChanged() != nil:
			return false, nil
		case n != nil && n.Resumed:
			return n.Head == head, nil
		}
	}
	return false, nil
}

// nudgeHistory is the task's nudges and changes of status, oldest first. A
// merge of two clones' records may put a later one first, so it goes by when
// each was made.
func nudgeHistory(records []Record) []Record {
	var history []Record
	for _, r := range records {
		if r.Nudged() != nil || r.StatusChanged() != nil {
			history = append(history, r)
		}
	}
	slices.SortStableFunc(history, func(a, b Record) int { return a.At.Compare(b.At) })
	return history
}
