package main

import (
	"fmt"
	"os"
	"testing"
)

// A task's auto_review turns its automated review off only while it isn't high
// risk, and hand-over waits for a review whenever one should have run.
func TestAutomatedReviewOffAndAwaited(t *testing.T) {
	const reviewed = true
	for _, c := range []struct {
		front    string // the task's front matter
		reviewed bool   // it has a review recorded
		project  string // the project's AUTO_REVIEWS
		reviews  string // what AutoReviews gives
		awaits   bool   // what AwaitsAutomatedReview gives
	}{
		// Without auto_review, hand-over waits for a review of a PR.
		{"risk: low\npr: u", false, "3", "3", true},
		{"risk: medium\npr: u", false, "3", "3", true},
		{"risk: high\npr: u", false, "3", "3", true},
		{"risk: high\npr: u", reviewed, "3", "3", false},
		// No PR, no review to wait for.
		{"risk: high", false, "3", "3", false},
		// Off below high risk.
		{"auto_review: no\nrisk: medium\npr: u", false, "3", "0", false},
		// Back on at high risk.
		{"auto_review: no\nrisk: high\npr: u", false, "3", "3", true},
		{"auto_review: no\nrisk: high\npr: u", reviewed, "3", "3", false},
		// A project without automated review has none to wait for.
		{"risk: low\npr: u", false, "0", "0", false},
		{"auto_review: no\nrisk: high\npr: u", false, "0", "0", false},
	} {
		task := learnTask(t, "---\n"+c.front+"\n---\n## Log\n")
		if c.reviewed {
			recordReviews(t, task, testReview{"2026-11-10 10:00", nil, nil})
		}
		if got := task.AutoReviews(c.project); got != c.reviews {
			t.Errorf("%q with AUTO_REVIEWS=%s: AutoReviews = %s, want %s", c.front, c.project, got, c.reviews)
		}
		if got, err := task.AwaitsAutomatedReview(c.project); got != c.awaits || err != nil {
			t.Errorf("%q, reviewed %v, with AUTO_REVIEWS=%s: AwaitsAutomatedReview = %v, %v", c.front, c.reviewed, c.project, got, err)
		}
	}
}

// In a home upgraded but not yet migrated, a task's reviews are still only
// text: crew can't tell whether one ran, so it doesn't say none did.
func TestAwaitsAutomatedReviewBeforeMigrate(t *testing.T) {
	task := learnTask(t, "---\nrisk: low\npr: u\n---\n"+
		"## Automated reviews\n### Automated review 1 — 2026-11-20 10:00\n- Reviewers: Claude reviewer\nNo findings.\n\n## Log\n")
	if err := os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644); err != nil {
		t.Fatal(err)
	}
	awaits, err := task.AwaitsAutomatedReview("3")
	if want := "p's ledger isn't migrated to this crew's records yet: run crew migrate"; awaits || err == nil || err.Error() != want {
		t.Errorf("AwaitsAutomatedReview before crew migrate = %v, %v; want false, %q", awaits, err, want)
	}
}

// A task's pre_pr_review turns its pre-PR passes off only while it isn't high risk.
func TestPrePRReviewOff(t *testing.T) {
	for _, c := range []struct{ front, want string }{
		{"risk: low", "yes"},
		{"pre_pr_review: yes\nrisk: low", "yes"},
		{"pre_pr_review: no\nrisk: low", "no"},
		{"pre_pr_review: no\nrisk: medium", "no"},
		{"pre_pr_review: no\nrisk: high", "yes"},
	} {
		task := Task{docWith(t, "---\n"+c.front+"\n---\n## Log\n")}
		if got := task.PrePRReview(); got != c.want {
			t.Errorf("%q: PrePRReview = %s, want %s", c.front, got, c.want)
		}
	}
}
