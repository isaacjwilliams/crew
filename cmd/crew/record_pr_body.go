package main

import (
	"errors"
	"strings"
)

// PRBody, a pr_body record, is the worker's part of its task's PR body: all of
// it but the Evidence list, which crew hand-over adds from the evidence records
// each time it writes the body to the PR. crew pr-body writes it. A later
// record replaces it.
type PRBody struct {
	Text string `json:"text"`
}

func init() { registerPayload("pr_body", &PRBody{}) }

func (r Record) PRBody() *PRBody { p, _ := r.Payload.(*PRBody); return p }

func (b *PRBody) check() error {
	if strings.TrimSpace(b.Text) == "" {
		return errors.New("a pr_body record needs its text")
	}
	return nil
}

// prBodyRecord is the newest PR body recorded through crew, if there is one.
func prBodyRecord(records []Record) (Record, bool) {
	return newest(records, func(r Record) bool { return r.PRBody() != nil })
}

// prBody is the task's whole PR body, as crew hand-over writes it: the
// worker's part, recorded with crew pr-body, then the Evidence list from the
// evidence records. It's false when no body is recorded.
func prBody(t Task, records []Record) (string, bool) {
	r, ok := prBodyRecord(records)
	if !ok {
		return "", false
	}
	return strings.TrimRight(r.PRBody().Text, "\n") + "\n\n" + prEvidenceList(t, records), true
}
