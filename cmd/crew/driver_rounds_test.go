package main

import (
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A round is pending for a step until a move from the user into that step takes
// it up. Which are pending, which the step has in hand, and where those no step has
// taken up start and end, comes from the records alone.
func TestPendingRounds(t *testing.T) {
	comments := func(n int) *Round { return &Round{Number: n, Comments: []UserComment{convo("5", "Rename it.")}} }
	redCI := func(n int) *Round { return &Round{Number: n, RedCI: RedCI{Head: "aaa1111", Checks: []string{"test"}}} }
	conflict := func(n int) *Round { return &Round{Number: n, Conflict: BaseConflict{Base: "main", At: "bbb2222"}} }
	asked := func(n int) *Round { return &Round{Number: n, ReviewRequests: []string{"crew review"}} }
	notes := func(n int) *Round { return &Round{Number: n, Notes: []string{"n1"}} }
	stepped := func(step worker.Step, round int) *Stepped { return &Stepped{Step: step.Name(), Round: round} }
	for name, c := range map[string]struct {
		records                                []Payload
		comments, ci, merging, reviews, inHand []int
	}{
		"none taken up": {
			records:  []Payload{stepped(worker.WithUser{}, 0), comments(1), redCI(2), conflict(3), comments(4)},
			comments: []int{1, 4}, ci: []int{2}, merging: []int{3},
		},
		"comments taken up on both sides of red CI and a conflict": {
			records: []Payload{comments(3), redCI(4), comments(5), conflict(6), comments(7), stepped(worker.Answering{}, 7), stepped(worker.WithUser{}, 0)},
			ci:      []int{4}, merging: []int{6}, inHand: []int{3, 5, 7},
		},
		"comments taken up twice": {
			records: []Payload{comments(3), stepped(worker.Answering{}, 3), stepped(worker.WithUser{}, 0), redCI(4), comments(5), stepped(worker.Answering{}, 5)},
			ci:      []int{4}, inHand: []int{5},
		},
		"red CI taken up after older comments": {
			records:  []Payload{comments(1), redCI(2), stepped(worker.FixingCI{}, 2)},
			comments: []int{1},
		},
		"comments since the step was entered, and a question answered since": {
			records:  []Payload{comments(1), stepped(worker.Answering{}, 1), comments(2), stepped(worker.Blocked{}, 0), stepped(worker.Answering{}, 0)},
			comments: []int{2}, inHand: []int{1},
		},
		"a task put with the user, its rounds done": {
			records:  []Payload{comments(1), redCI(2), comments(3), stepped(worker.WithUser{}, 3), comments(4), stepped(worker.Answering{}, 4)},
			comments: nil, inHand: []int{4},
		},
		"a request for a review isn't a comment": {
			records: []Payload{&Round{Number: 1, ReviewRequests: []string{"comment 8"}}},
			reviews: []int{1},
		},
		"requests taken up around a comment, and the same one made again": {
			records:  []Payload{asked(1), comments(2), asked(3), stepped(worker.Reviewing{}, 3), asked(4)},
			comments: []int{2}, reviews: []int{4},
		},
		"a round whose comments were taken up, but not its request": {
			records: []Payload{&Round{Number: 1, Comments: comments(1).Comments, ReviewRequests: []string{"comment 8"}}, stepped(worker.Answering{}, 1)},
			reviews: []int{1}, inHand: []int{1},
		},
		"notes from the lead, taken up between the user's comments": {
			records:  []Payload{comments(1), notes(2), stepped(worker.Answering{}, 2), comments(3)},
			comments: []int{3}, inHand: []int{1, 2},
		},
		"reviews of a pass after the one its request started": {
			records: []Payload{asked(1), stepped(worker.Reviewing{}, 1), asked(2), stepped(worker.AddressingReview{}, 0), stepped(worker.Reviewing{}, 0)},
			reviews: []int{2},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var records []Record
			for _, p := range c.records {
				r := newRecord("test", records)
				r.Payload = p
				records = append(records, r)
			}
			for _, got := range []struct {
				what   string
				rounds []ReviewRound
				want   []int
			}{
				{"pending for its comments", pendingRounds(records, worker.Answering{}), c.comments},
				{"pending for red CI", pendingRounds(records, worker.FixingCI{}), c.ci},
				{"pending for a conflict", pendingRounds(records, worker.MergingBase{}), c.merging},
				{"pending for a review", pendingRounds(records, worker.Reviewing{}), c.reviews},
				{"in hand", roundsInHand(records, worker.Answering{}), c.inHand},
			} {
				var numbers []int
				for _, r := range got.rounds {
					numbers = append(numbers, r.Number)
				}
				if !slices.Equal(numbers, got.want) {
					t.Errorf("the rounds %s are %v, want %v", got.what, numbers, got.want)
				}
			}
			waiting := slices.Concat(c.comments, c.ci, c.merging, c.reviews)
			oldest, newest := roundsNotTakenUp(records)
			if len(waiting) == 0 {
				if oldest <= newest {
					t.Errorf("rounds %d to %d aren't taken up, want none", oldest, newest)
				}
			} else if oldest != slices.Min(waiting) || newest != slices.Max(waiting) {
				t.Errorf("rounds %d to %d aren't taken up, want %d to %d", oldest, newest, slices.Min(waiting), slices.Max(waiting))
			}
		})
	}
}
