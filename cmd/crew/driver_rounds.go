package main

// How a task that's with the user takes up its review rounds. A round may hold
// several kinds of thing, and each kind has a step of its own. One move into
// that step takes up the kind from every round so far, and leaves the rest of
// those rounds pending. So the task may go through a round once for each kind it
// holds, and is handed over again after each.

import "github.com/isaacjwilliams/crew/cmd/crew/worker"

// takeUpRound moves a task that's with the user into the step for what a round
// holds, when some of it is pending: red CI, so far. Each other kind comes with
// its step. The move's record names the newest round it takes up.
func (d driver) takeUpRound(records []Record, step worker.WithUser) (took bool, err error) {
	red := redCIRounds(records)
	if len(red) == 0 {
		return false, nil
	}
	newest := red[len(red)-1].Number
	if _, upTo := takenUp(records, worker.FixingCI{}); newest <= upTo {
		return false, nil
	}
	return true, d.makeMove(step, stepMove{"CIRed", step.CIRed()}, func(s *Stepped) { s.Round = newest })
}

// takenUp is the numbers between which the last move into step took up rounds:
// those after the first number, up to the second. It took up what step is for
// from each of them. A move to WithUser that names a round took up all that the
// rounds up to it hold, whatever the step.
func takenUp(records []Record, step worker.Step) (after, upTo int) {
	for _, r := range steppedInOrder(records) {
		s := r.Stepped()
		if s.Round > upTo && (s.Step == step.Name() || s.Step == worker.WithUser{}.Name()) {
			after, upTo = upTo, s.Round
		}
	}
	return after, upTo
}
