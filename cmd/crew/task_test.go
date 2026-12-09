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

// A spike answers the item crew new tied it to in its draft's records, settled
// or not, and none when it informs no draft or was opened before crew kept the
// tie.
func TestSpikeAnswersTheItemItWasOpenedFor(t *testing.T) {
	f := newTestCrew(t, "git")
	draft := reportTask(t, f.Crew, "p", "001-draft", false, "status: draft")
	spike := reportTask(t, f.Crew, "p", "002-spike", false, "kind: spike", "informs: 001-draft")
	older := reportTask(t, f.Crew, "p", "003-older-spike", false, "kind: spike", "informs: 001-draft")
	alone := reportTask(t, f.Crew, "p", "004-spike-alone", false, "kind: spike")
	other := add(t, draft, Record{Payload: &ToLearn{"Which index?"}})
	pages := add(t, draft, Record{Payload: &ToLearn{"Does it page?"}})
	add(t, draft, Record{Payload: &SpikeOpened{Item: pages.ID, Spike: spike.ID()}})
	add(t, draft, Record{Payload: &Learned{Item: other.ID, Answer: "The existing one."}})
	add(t, draft, Record{Payload: &Learned{Item: pages.ID, Answer: "Yes, by cursor."}})

	if item, ok, err := spike.Answers(); err != nil || !ok || item.ID != pages.ID {
		t.Errorf("Answers of the spike opened for a settled item = %s, %v, %v; want %s", item.ID, ok, err, pages.ID)
	}
	for _, s := range []Task{older, alone} {
		if item, ok, err := s.Answers(); err != nil || ok {
			t.Errorf("Answers of %s = %s, %v, %v; want none", s.ID(), item.ID, ok, err)
		}
	}

	writeFile(t, f.Crew, "not json\n", "projects", "p", "tasks", "001-draft.records.jsonl")
	want := "can't read which of 001-draft's items 002-spike answers: 001-draft.records.jsonl:1: not a record crew can read: invalid character 'o' in literal null (expecting 'u')"
	if _, _, err := spike.Answers(); err == nil || err.Error() != want {
		t.Errorf("Answers with the draft's records unreadable = %v, want %q", err, want)
	}
}
