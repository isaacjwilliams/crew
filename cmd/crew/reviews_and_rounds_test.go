package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Four automated reviews over two passes: the first needs fixes, the second
// fixes only a nitpick, but its Claude reviewer didn't report, the third is
// clean though Codex failed, and the fourth, in a later pass, has no findings.
// Their outcomes take every form the record has, 026's and 027's included.
const reviewedTask = "## Automated reviews\n<!-- Appended by the worker. -->\n\n" +
	"### Automated review 1 — 2026-11-10 10:00\n\n- Reviewers: Claude reviewer and Codex\n\n" +
	"#### 1. [must fix] a — `a.go:1`\n- Finding:\n  > - Outcome: quoted, not a line of the record\n- Agreed severity: must fix\n- Outcome: fixed in abc1234\n\n" +
	"#### 2. [should fix] b — `b.go:2`\n- Agreed severity: split: held at pre-existing: should fix, Codex refutes\n- Outcome: not a defect: `b.go:2` checks it first\n\n" +
	"#### 3. [nitpick] c — `c.go:3`\n- Agreed severity: nitpick\n- Outcome: recorded\n\n" +
	"#### 4. [fix later] d — `d.go:4`\n- Agreed severity: fix later\n- Outcome: proposal 012-d.md\n\n" +
	"### Automated review 2 — 2026-11-10 11:00\n\n- Reviewers: Claude reviewer (failed: it stalled) and Codex\n\n" +
	"#### 1. [nitpick] e — `e.go:5`\n- Agreed severity: nitpick\n- Outcome: fixed in def5678\n\n" +
	"#### 2. [should fix] f — `f.go:6`\n- Agreed severity: withdrawn\n- Outcome: withdrawn in round 1\n\n" +
	"### Automated review 3 — 2026-11-10 12:00\n\n- Reviewers: Claude reviewer (failed in round 2: it stalled) and Codex (failed: signed out)\n\n" +
	"#### 1. [must fix] g — `g.go:7`\n- Agreed severity: disputed\n- Outcome: left for the user\n\n" +
	"#### 2. [must fix] h — `h.go:8`\n- Agreed severity: pre-existing: must fix\n- Outcome: left for the user: pre-existing, proposal 013-h.md\n\n" +
	"#### 3. [must fix] i — `i.go:9`\n- Agreed severity: flipped: must fix, was withdrawn in review 2\n- Outcome: left for the user: verdict changed since review 2\n\n" +
	"#### 4. [nitpick] j — `j.go:10`\n- Agreed severity: nitpick\n- Outcome:\n\nSummary posted\n\n" +
	"### Automated review 4 — 2026-11-11 09:00\n\n- Reviewers: Claude reviewer\n\nNo findings.\n\n" +
	"## Review rounds\n### Round 1\n  > ### Automated review 9\n\n## Log\n"

func TestAutomatedReviews(t *testing.T) {
	reviews := Task{docWith(t, reviewedTask)}.AutomatedReviews()
	var outcomes [][]Outcome
	var reported, clean []bool
	var setAside []string
	for _, r := range reviews {
		var found []Outcome
		for _, f := range r.Findings {
			found = append(found, f.Outcome)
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
	if got := (Task{docWith(t, sampleTask)}).AutomatedReviews(); got != nil {
		t.Errorf("a task without automated reviews: %v", got)
	}
}

// Round 1 comes before any automated review; review 1 follows it. Round 2
// only reports red CI, round 3 has a review summary and an inline comment,
// and round 4 a conversation comment, after review 2.
const commentedTask = "## Automated reviews\n" +
	"### Automated review 1 — 2026-11-10 12:00\n\n- Reviewers: Claude reviewer\n\n" +
	"#### 1. [should fix] a — `a.go:1`\n- Agreed severity: should fix\n- Outcome: fixed in abc1234\n\nSummary posted\n\n" +
	"### Automated review 2 — 2026-11-11 09:00\n\n- Reviewers: Claude reviewer\n\nNo findings.\n\nSummary posted\n\n" +
	"## Review rounds\n" +
	"### Round 1 — 2026-11-10 10:00 (PR #12)\n\n**Conversation comments**\n- [x] comment 5 — [link](u5)\n  > too early\n\n" +
	"### Round 2 — 2026-11-10 13:00 (PR #12)\n\n- [x] CI failed on aaa1111: test\n\n" +
	"### Round 3 — 2026-11-10 14:00 (PR #12)\n\n**Review summaries**\n- [x] review 7 (changes_requested)\n  > Two things.\n  > - [ ] not an item\n\n" +
	"**Inline comments**\n- [x] `a.go:3` — comment 9 — [link](u9)\n  > why?\n\n- [x] Automated review requested (comment 11)\n\n" +
	"### Round 4 — 2026-11-11 10:00 (PR #12)\n\n**Conversation comments**\n- [ ] comment 12 — [link](u12)\n  > ok\n\n" +
	"## Log\n"

func TestCommentsAfterReview(t *testing.T) {
	var got []string
	for _, c := range (Task{docWith(t, commentedTask)}).CommentsAfterReview() {
		got = append(got, fmt.Sprintf("round %d, %s, after review %d", c.Round, c.Comment.Item, c.Review.Number))
	}
	// Round 1 came before any review, and round 2 holds no comment.
	want := []string{"round 3, review 7 (changes_requested), after review 1", "round 3, `a.go:3` — comment 9 — [link](u9), after review 1", "round 4, comment 12 — [link](u12), after review 2"}
	if !slices.Equal(got, want) {
		t.Errorf("CommentsAfterReview = %q\nwant %q", got, want)
	}
	// Without a time, a review can't be placed before a round.
	undated := strings.Replace(strings.Replace(commentedTask, "1 — 2026-11-10 12:00", "1", 1), "2 — 2026-11-11 09:00", "2", 1)
	if got := (Task{docWith(t, undated)}).CommentsAfterReview(); got != nil {
		t.Errorf("after undated reviews: %v", got)
	}
}
