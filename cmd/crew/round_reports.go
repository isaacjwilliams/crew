package main

// What crew reads back from its own reports in a task's review rounds: the red
// CI it sent, with the worker's word on its cause, and the conflicts it sent.
// It reads them from the records alone (Round, CICause, Question): the rounds'
// text is the worker's to read and tick, and decides nothing.

import "slices"

// redCIRounds are the rounds that sent the worker red CI, in the order
// recorded: one for each time it was sent a red build to fix.
func redCIRounds(records []Record) []*Round {
	var rounds []*Round
	for _, r := range records {
		if round := r.Round(); round != nil && !round.RedCI.IsZero() {
			rounds = append(rounds, round)
		}
	}
	return rounds
}

// ciFixes counts the rounds of red CI that count toward MAX_CI_FIXES.
func ciFixes(records []Record) int {
	words, n := ciWords(records), 0
	for _, round := range redCIRounds(records) {
		if countsTowardCIFixes(words[round.RedCI.Head]) {
			n++
		}
	}
	return n
}

// countsTowardCIFixes: a round of red CI on which the worker gave words, oldest
// first, counts toward MAX_CI_FIXES unless its latest word is that its branch
// didn't cause it. A round the worker said nothing on yet counts.
func countsTowardCIFixes(words []bool) bool {
	return len(words) == 0 || words[len(words)-1]
}

// ciReported: red CI on head was sent to the worker in a review round, or put
// to the user as a question past MAX_CI_FIXES, whether it's open or settled.
func ciReported(records []Record, head string) bool {
	inRound := slices.ContainsFunc(redCIRounds(records), func(round *Round) bool { return round.RedCI.Head == head })
	asked := slices.ContainsFunc(ofKind(items(records, kindQuestion), QuestionRedCI), func(q Item) bool { return q.Question().Head == head })
	return inRound || asked
}

// conflictReported: a review round sent the worker the PR's conflict with its
// base at the base's commit at.
func conflictReported(records []Record, at string) bool {
	return slices.ContainsFunc(records, func(r Record) bool {
		round := r.Round()
		return round != nil && round.Conflict.At == at
	})
}
