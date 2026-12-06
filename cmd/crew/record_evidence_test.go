package main

import (
	"strings"
	"testing"
	"time"
)

func TestEvidenceRecordRefusals(t *testing.T) {
	const want = "an evidence record needs its criterion, its commit in full and what it shows"
	sha := strings.Repeat("a", 40)
	checkPayloadRefusals(t, map[string]string{
		`"evidence":{"criterion":0,"commit":"` + sha + `","ran":true,"shows":"ok"}`: want,
		`"evidence":{"criterion":1,"commit":"abc1234","ran":true,"shows":"ok"}`:     want,
		`"evidence":{"criterion":1,"commit":"` + sha + `","ran":false,"shows":" "}`: want,
	})
}

// Each criterion's evidence is its newest record, read back from the task's
// records file beside records of other kinds.
func TestRecordedEvidenceIsEachCriterionsNewest(t *testing.T) {
	task := learnTask(t, "# A\n\n## Log\n")
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	sha := strings.Repeat("0a1b2c3d", 5)
	add(t, task, Record{At: at, Payload: &ToLearn{Text: "Does it page?"}})
	for _, r := range []Record{
		{At: at.Add(time.Hour), Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: "go test: ok"}},
		{At: at, Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: "go test: FAIL"}}, // older, though written later
		{At: at, Payload: &CriterionEvidence{Criterion: 3, Commit: sha, Shows: "It needs a browser.\nTo try: open the list."}},
		{At: at, Payload: &SecurityReview{Findings: "Nothing found."}},
	} {
		add(t, task, r)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	evidence := recordedEvidence(records)
	if len(evidence) != 2 {
		t.Fatalf("evidence for criteria %v; want 1 and 3", evidence)
	}
	for n, want := range map[int]CriterionEvidence{
		1: {Criterion: 1, Commit: sha, Ran: true, Shows: "go test: ok"},
		3: {Criterion: 3, Commit: sha, Shows: "It needs a browser.\nTo try: open the list."},
	} {
		if got := *evidence[n].Evidence(); got != want {
			t.Errorf("criterion %d's evidence = %+v; want %+v", n, got, want)
		}
	}
}
