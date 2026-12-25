package main

// Which review rounds a step has still to work on, and which it's working on
// now. A round can hold work for several steps, each of which takes up its own
// part. A move from the user into a round's step names the last round it took up
// (Stepped.Round). It took up the earlier ones with work for that step too, and
// nothing meant for another step. A move to the user that names a round says
// that all of them up to it are done, whatever they hold.

import (
	"math"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// hasWorkFor says whether the round holds what step works on.
func (r *Round) hasWorkFor(step worker.Step) bool {
	switch step.(type) {
	case worker.Answering:
		return len(r.Comments) > 0
	case worker.FixingCI:
		return !r.RedCI.IsZero()
	case worker.MergingBase:
		return !r.Conflict.IsZero()
	}
	return false
}

// pendingRounds are the rounds with work for step that it hasn't taken up, oldest
// first.
func pendingRounds(records []Record, step worker.Step) []ReviewRound {
	return roundsBetween(records, step, lastTakenUp(steppedInOrder(records), step), math.MaxInt)
}

// roundsBetween are the rounds with work for step that come after the round
// numbered after, up to the one numbered last.
func roundsBetween(records []Record, step worker.Step, after, last int) []ReviewRound {
	return slices.DeleteFunc(reviewRounds(records), func(r ReviewRound) bool {
		return r.Number <= after || r.Number > last || !r.hasWorkFor(step)
	})
}

// lastPending is the number of the newest round pending for step, or 0 when
// there's none.
func lastPending(records []Record, step worker.Step) int {
	pending := pendingRounds(records, step)
	if len(pending) == 0 {
		return 0
	}
	return pending[len(pending)-1].Number
}

// roundsInHand are the rounds step took up when the task last came to it from
// the user, oldest first. One recorded since isn't among them.
func roundsInHand(records []Record, step worker.Step) []ReviewRound {
	entries := steppedInOrder(records)
	for i, e := range slices.Backward(entries) {
		s := e.Stepped()
		if s.Step == step.Name() && s.Round != 0 {
			return roundsBetween(records, step, lastTakenUp(entries[:i], step), s.Round)
		}
	}
	return nil
}

// lastTakenUp is the number of the last round with work for step that's taken up
// by entries, stepped records, or 0 when none is.
func lastTakenUp(entries []Record, step worker.Step) int {
	last := 0
	for _, e := range entries {
		if s := e.Stepped(); s.Step == step.Name() || s.Step == (worker.WithUser{}).Name() {
			last = max(last, s.Round)
		}
	}
	return last
}
