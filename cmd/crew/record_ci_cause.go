package main

import "errors"

// CICause, a ci_cause record, is the worker's word on red CI crew reported on
// a head, in a review round or in the question past MAX_CI_FIXES: whether its
// branch caused it. crew ci-summary writes it, with --not-the-branch when the
// branch didn't, and crew migrate wrote one for each round line that ended
// ciNotTheBranch. The latest one for a head counts (ciFixes).
type CICause struct {
	Head         string `json:"head"` // short SHA, as the round and the question name it
	BranchCaused bool   `json:"branch_caused"`
}

func init() { registerPayload("ci_cause", &CICause{}) }

func (r Record) CICause() *CICause { p, _ := r.Payload.(*CICause); return p }

func (c *CICause) check() error {
	if c.Head == "" {
		return errors.New("a ci_cause record needs its head")
	}
	return nil
}

// ciWords are the worker's words on each head it gave any for, oldest first:
// true when it said its branch caused the red CI.
func ciWords(records []Record) map[string][]bool {
	words := map[string][]bool{}
	for _, r := range records {
		if c := r.CICause(); c != nil {
			words[c.Head] = append(words[c.Head], c.BranchCaused)
		}
	}
	return words
}

// ciCauses are the worker's latest word on each head it gave one for.
func ciCauses(records []Record) map[string]bool {
	causes := map[string]bool{}
	for head, words := range ciWords(records) {
		causes[head] = words[len(words)-1]
	}
	return causes
}

// recordCICause records the worker's word on the red CI on head, unless its
// latest word says so already, and says whether it recorded it. Before crew
// migrate it refuses, having written nothing.
func (t Task) recordCICause(head string, branchCaused bool) (bool, error) {
	records, err := t.Records()
	if err != nil {
		return false, err
	}
	if caused, given := ciCauses(records)[head]; given && caused == branchCaused {
		return false, nil
	}
	r := newRecord("crew ci-summary", records)
	r.Payload = &CICause{Head: head, BranchCaused: branchCaused}
	return true, t.AddRecords(r)
}
