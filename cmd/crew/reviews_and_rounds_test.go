package main

import (
	"fmt"
	"reflect"
	"slices"
	"testing"
)

// Four automated reviews over two passes: the first needs fixes, the second
// fixes only a nitpick, but its Claude reviewer didn't report, the third is
// clean though Codex failed, and the fourth, in a later pass, has no findings.
// Their outcomes take every form an outcome in words can.
var reviewedReviews = []testReview{
	{"2026-11-10 10:00", nil, []testFinding{
		{Finding{Severity: SeverityMustFix, Title: "a"}, "fixed in abc1234", ""},
		{Finding{Severity: SeverityShouldFix, Title: "b", Split: true, PreExisting: true}, "not a defect: `b.go:2` checks it first", ""},
		{Finding{Severity: SeverityNitpick, Title: "c"}, "recorded", ""},
		{Finding{Severity: SeverityFixLater, Title: "d"}, "proposal 012-d.md", ""},
	}},
	{"2026-11-10 11:00", []string{reviewerClaude}, []testFinding{
		{Finding{Severity: SeverityNitpick, Title: "e"}, "fixed in def5678", ""},
		{Finding{Severity: SeverityWithdrawn, Title: "f"}, "withdrawn in round 1", ""},
	}},
	{"2026-11-10 12:00", []string{reviewerCodex}, []testFinding{
		{Finding{Severity: SeverityDisputed, Title: "g"}, "left for the user", ""},
		{Finding{Severity: SeverityMustFix, Title: "h", PreExisting: true}, "left for the user: pre-existing, proposal 013-h.md", ""},
		{Finding{Severity: SeverityMustFix, Title: "i", Flipped: true}, "left for the user: verdict changed since review 2", ""},
		{Finding{Severity: SeverityNitpick, Title: "j"}, "", ""},
	}},
	{"2026-11-11 09:00", nil, nil},
}

// reviewedTask is a task with reviewedReviews recorded.
func reviewedTask(t *testing.T) Task {
	t.Helper()
	return recordReviews(t, learnTask(t, "# A\n\n## Log\n"), reviewedReviews...)
}

func TestAutomatedReviews(t *testing.T) {
	reviews, err := reviewedTask(t).AutomatedReviews()
	if err != nil {
		t.Fatal(err)
	}
	var outcomes [][]Outcome
	var reported, clean []bool
	var setAside []string
	for _, r := range reviews {
		var found []Outcome
		for _, f := range r.Findings {
			found = append(found, f.Outcome.Kind)
			if f.SetAside() {
				setAside = append(setAside, fmt.Sprintf("%d.%d", r.Number, f.Number))
			}
		}
		outcomes = append(outcomes, found)
		reported = append(reported, r.ClaudeReported())
		clean = append(clean, r.Clean())
	}
	want := [][]Outcome{
		{OutcomeFixed, OutcomeNotADefect, OutcomeRecorded, OutcomeProposal},
		{OutcomeFixed, OutcomeWithdrawn},
		{OutcomeLeftForUser, OutcomeLeftForUser, OutcomeLeftForUser, OutcomeOpen},
		nil,
	}
	if !reflect.DeepEqual(outcomes, want) {
		t.Errorf("outcomes = %q\nwant %q", outcomes, want)
	}
	if want := []bool{true, false, true, true}; !slices.Equal(reported, want) {
		t.Errorf("ClaudeReported = %v, want %v", reported, want)
	}
	if want := []bool{false, false, true, true}; !slices.Equal(clean, want) {
		t.Errorf("Clean = %v, want %v", clean, want)
	}
	// The split settled as not a defect, and the disputed finding.
	if want := []string{"1.2", "3.1"}; !slices.Equal(setAside, want) {
		t.Errorf("set aside: %v, want %v", setAside, want)
	}
	if got, err := learnTask(t, sampleTask).AutomatedReviews(); got != nil || err != nil {
		t.Errorf("a task without automated reviews: %v, %v", got, err)
	}
}

// Round 1 comes before any automated review; review 1 follows it. Round 2
// only reports red CI, round 3 has a review summary and an inline comment, and
// round 4 a conversation comment, after review 2. Round 5 only asks for
// another review. Round 6 holds the user's words that a lead passed on, and round 7
// the lead's own note.
func commentedTask(t *testing.T) Task {
	t.Helper()
	task := learnTask(t, "## Review rounds\n\n## Log\n")
	note := add(t, task, Record{At: localTime(t, "2026-11-10 09:00"), Payload: &FollowedUp{Note: "Mind the gap."}})
	recordRounds(t, task,
		testRound{"2026-11-10 10:00", Round{Number: 1, Comments: []UserComment{convo("5", "too early")}}},
		testRound{"2026-11-10 13:00", Round{Number: 2, RedCI: RedCI{Head: "aaa1111", Checks: []string{"test"}}}},
		testRound{"2026-11-10 14:00", Round{Number: 3, Comments: []UserComment{
			{Kind: reviewSummary, ID: "7", State: "changes_requested", Text: "Two things.\n- [ ] not an item"},
			{Kind: inlineComment, ID: "9", Path: "a.go", Line: 3, URL: "u9", Text: "why?"},
		}}},
		testRound{"2026-11-11 10:00", Round{Number: 4, Comments: []UserComment{convo("12", "ok")}}},
		testRound{"2026-11-11 11:00", Round{Number: 5, ReviewRequests: []string{"crew review"}}},
		testRound{"2026-11-11 12:00", Round{Number: 6, Comments: []UserComment{{Kind: passedOn, ID: "1", Text: "Ship it soon."}}}},
		testRound{"2026-11-11 13:00", Round{Number: 7, Notes: []string{note.ID}}},
	)
	return recordReviews(t, task,
		testReview{"2026-11-10 12:00", nil, []testFinding{{Finding{Severity: SeverityShouldFix, Title: "a"}, "fixed in abc1234", ""}}},
		testReview{"2026-11-11 09:00", nil, nil})
}

func TestCommentsAfterReview(t *testing.T) {
	task := commentedTask(t)
	reviews, err := task.AutomatedReviews()
	if err != nil {
		t.Fatal(err)
	}
	comments, err := task.CommentsAfterReview(reviews)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range comments {
		got = append(got, fmt.Sprintf("round %d, %s, after review %d", c.Round, c.Comment.name(), c.Review.Number))
	}
	// Round 1 came before any review, and rounds 2, 5 and 7 hold no comment.
	want := []string{"round 3, review 7, after review 1", "round 3, comment 9, after review 1", "round 4, comment 12, after review 2",
		"round 6, note 1, after review 2"}
	if !slices.Equal(got, want) {
		t.Errorf("CommentsAfterReview = %q\nwant %q", got, want)
	}
}
