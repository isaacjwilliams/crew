package main

import "testing"

// crew outcome refuses an outcome crew doesn't know, a finding it hasn't
// recorded, and a finding of a review whose findings aren't all recorded yet.
func TestOutcomeRefusals(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	var rs testRecords
	finding := func(severity Severity, title string) testFinding {
		return testFinding{Finding: Finding{Severity: severity, Title: title}}
	}
	rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1, Reviewers: reviewers},
		finding(SeverityDisputed, "a"), finding(SeverityNitpick, "b"))
	rs.review(t, "2026-11-20 11:00", AutomatedReview{Number: 2, Reviewers: reviewers}, finding(SeverityDisputed, "a"))
	partial := rs.add(t, "2026-11-20 12:00", &AutomatedReview{Number: 3, Reviewers: reviewers, FindingCount: 2})
	rs.add(t, "2026-11-20 12:00", &Finding{Review: partial, Number: 1, Title: "a", Severity: SeverityNitpick})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}

	for _, r := range []struct{ name, finding, outcome, want string }{
		{"a misspelled kind", "1.1", "left for user", "'left for user' doesn't start with an outcome crew knows"},
		{"no kind", "1.1", "acted on at nitpick: fixed in abc1234", "doesn't start with an outcome crew knows"},
		{"a repeat with no review", "2.1", "left for the user: still open from review", "needs the number of the review it's still open from"},
		{"a repeat of a later review", "1.1", "left for the user: still open from review 2", "can only be still open from a review before 1"},
		{"the user's decision", "1.1", "left for the user; decided by the user: no change", "record the user's decision with crew user-decided once the outcome is recorded, not in the outcome"},
		{"a finding not recorded", "1.3", "recorded", "review 1 of " + testTask + " has no finding 3 recorded: it has 2"},
		{"a review with a finding not recorded yet", "3.1", "recorded", "review 3 of " + testTask + " has 1 of its 2 findings not recorded yet: the task's next automated review takes its place"},
		{"a review not recorded", "4.1", "recorded", "has no automated review 4 recorded"},
		{"no finding named", "1", "recorded", "give the finding as REVIEW.FINDING"},
	} {
		t.Run(r.name, func(t *testing.T) {
			refuses(t, f, task, r.want, "outcome", testTask, r.finding, r.outcome)
		})
	}
}

// An outcome recorded again in other words replaces the one before it, and the
// same words again record nothing. Each time, crew prints the finding's
// Outcome line.
func TestOutcomeRecordedAgain(t *testing.T) {
	f := newTestCrew(t, "git")
	task := recordReviews(t, f.task(t), testReview{at: "2026-11-20 10:00",
		findings: []testFinding{{Finding: Finding{Severity: SeverityShouldFix, Title: "a"}}}})
	for _, o := range []struct {
		text string
		kind Outcome
	}{{"left for the user", OutcomeLeftForUser}, {"fixed in abc1234", OutcomeFixed}, {"fixed in abc1234", OutcomeFixed}} {
		if got, want := crewPrints(t, f.Crew, "outcome", testTask, "1.1", o.text), "- Outcome: "+o.text; got != want {
			t.Errorf("crew outcome %q printed %q, want %q", o.text, got, want)
		}
		if got := recordedOf(t, task)[0].Findings[0].Outcome.Kind; got != o.kind {
			t.Errorf("after crew outcome %q, the finding's outcome is %q, want %q", o.text, got, o.kind)
		}
	}
	if records, _ := task.Records(); len(records) != 2+2 {
		t.Errorf("%d records, want the review, its finding and 2 outcomes", len(records))
	}
}
