package main

import (
	"strings"
	"testing"
)

func TestPRBodyRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"pr_body":{"text":" \n"}`: "a pr_body record needs its text",
	})
}

// The PR body is the worker's recorded part as written, its trailing blank
// lines aside, then a blank line and the Evidence list.
func TestPRBodyIsTheRecordedPartThenTheEvidenceList(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- It pages.\n\n## Log\n")
	part := "Adds paging.\n\n## Risk\n\nLow.\n\n"
	var records []Record
	for _, p := range []Payload{
		&PRBody{Text: part},
		&CriterionEvidence{Criterion: 1, Commit: strings.Repeat("0a1b2c3d", 5), Ran: true, Shows: "ok"},
	} {
		r := newRecord("test", records)
		r.Payload = p
		records = append(records, r)
	}
	want := "Adds paging.\n\n## Risk\n\nLow.\n\n## Evidence\n\n1. It pages. (on 0a1b2c3d0a1b)\n\n   ok\n"
	if got, ok := prBody(task, records); !ok || got != want {
		t.Errorf("prBody = %q, %v; want %q", got, ok, want)
	}
	if _, ok := prBody(task, records[1:]); ok {
		t.Error("prBody with no body recorded is ok")
	}
}
