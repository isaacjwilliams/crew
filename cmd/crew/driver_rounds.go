package main

// Which review rounds a step has still to work on, and which it's working on
// now. A round can hold work for several steps, each of which takes up its own
// part. A move from the user into a round's step names the last round it took up
// (Stepped.Round). It took up the earlier ones with work for that step too, and
// nothing meant for another step.
//
// A move to the user that names a round says that all of them up to it are done,
// whatever they hold. The driver never makes one: it's for a task that had rounds
// before the driver took it over, and nothing writes it yet.

import (
	"math"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// hasWorkFor says whether the round holds what step works on.
func (r *Round) hasWorkFor(step worker.Step) bool {
	switch step.(type) {
	case worker.Answering:
		return len(r.Comments)+len(r.Notes) > 0
	case worker.FixingCI:
		return !r.RedCI.IsZero()
	case worker.MergingBase:
		return !r.Conflict.IsZero()
	case worker.Reviewing:
		return len(r.ReviewRequests) > 0
	}
	return false
}

// pendingRounds are the rounds with work for step that it hasn't taken up, oldest
// first.
func pendingRounds(records []Record, step worker.Step) []ReviewRound {
	return roundsBetween(records, step, takenUpThrough(steppedInOrder(records), step), math.MaxInt)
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

// roundsNotTakenUp are the numbers of the oldest and the newest round that a step still
// has to take up. The oldest is past the newest when there's none.
func roundsNotTakenUp(records []Record) (oldest, newest int) {
	oldest = math.MaxInt
	for _, step := range []worker.Step{worker.MergingBase{}, worker.FixingCI{}, worker.Answering{}, worker.Reviewing{}} {
		for _, r := range pendingRounds(records, step) {
			oldest, newest = min(oldest, r.Number), max(newest, r.Number)
		}
	}
	return oldest, newest
}

// roundsInHand are the rounds step took up when the task last came to it from
// the user, oldest first. One recorded since isn't among them. A move back into
// the step after a question names no round, so it's passed over.
func roundsInHand(records []Record, step worker.Step) []ReviewRound {
	entries := steppedInOrder(records)
	for i, e := range slices.Backward(entries) {
		s := e.Stepped()
		if s.Step == step.Name() && s.Round != 0 {
			return roundsTakenUp(records, entries[:i], step, s.Round)
		}
	}
	return nil
}

// roundsTakenUp are the rounds that a move into step naming round took up, after the
// stepped records in before.
func roundsTakenUp(records, before []Record, step worker.Step, round int) []ReviewRound {
	return roundsBetween(records, step, takenUpThrough(before, step), round)
}

// takenUpThrough is the number of the round up to which entries, stepped records,
// leave step nothing to take up, or 0 when they've taken up none.
func takenUpThrough(entries []Record, step worker.Step) int {
	through := 0
	for _, e := range entries {
		if s := e.Stepped(); s.Step == step.Name() || s.Step == (worker.WithUser{}).Name() {
			through = max(through, s.Round)
		}
	}
	return through
}

// answerCommentsAndNotes makes next, the move from the user into Answering, which takes
// up the user's comments. When notes of the lead's wait, it records a round of them in
// the same commit, so one call answers them all.
func (d driver) answerCommentsAndNotes(head string, step worker.Step, next stepMove) error {
	err := d.ownMoveAt(head, step, next, "", func(add func(Payload) Record) error {
		records, err := d.task.Records()
		if err != nil {
			return err
		}
		if notes := waitingNotes(records); len(notes) > 0 {
			add(&Round{Number: d.task.nextRound(records), PR: d.task.PRNumber(), Notes: notes})
		}
		return nil
	})
	if err != nil {
		return err
	}
	d.writeRounds()
	return nil
}

// writeRounds writes the rounds on record that the task file doesn't show yet into it.
// They're for people, so it only warns when it can't: the task's next driver does it
// then, unless a command that writes rounds comes first.
func (d driver) writeRounds() {
	if !d.task.hasUnwrittenRounds() {
		return
	}
	write := func() error {
		defer d.unlock()
		if err := d.lock(); err != nil {
			return err
		}
		_, written, err := d.task.finishRounds()
		if err != nil || len(written) == 0 {
			return err
		}
		d.task.Touch()
		return d.commitWrite("write the review rounds")
	}
	if err := write(); err != nil {
		d.warn("crew couldn't write %s's review rounds into its file: %v", d.task.ID(), err)
	}
}
