package main

import "errors"

// CICause, a ci_cause record, is the worker's word on red CI crew reported on
// a head: whether its branch caused it. crew's driver writes it from a call's
// return, for a head in a review round, and crew migrate wrote one for each round
// line that ended ciNotTheBranch. An older record may name a head only the
// question past MAX_CI_FIXES reports. The latest one for a head counts (ciFixes).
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

// CIWords are the worker's words on the red CI on one head, oldest first:
// true where it said its branch caused it. The latest one stands.
type CIWords []bool

// ciWordsByHead are the worker's words on each head it gave any for.
func ciWordsByHead(records []Record) map[string]CIWords {
	words := map[string]CIWords{}
	for _, r := range records {
		if c := r.CICause(); c != nil {
			words[c.Head] = append(words[c.Head], c.BranchCaused)
		}
	}
	return words
}

// latest is the worker's latest word, and whether it said any.
func (w CIWords) latest() (caused, said bool) {
	if len(w) == 0 {
		return false, false
	}
	return w[len(w)-1], true
}

// countsTowardCIFixes says whether a round of red CI on which the worker gave
// these words counts toward MAX_CI_FIXES. It counts until the worker's latest
// word is that its branch didn't cause it.
func (w CIWords) countsTowardCIFixes() bool {
	caused, said := w.latest()
	return caused || !said
}

// shownLines are the words as crew show lists them under the red CI, one to a
// line, oldest first.
func (w CIWords) shownLines() []string {
	var out []string
	for i, caused := range w {
		said := "the worker said"
		if i > 0 {
			said = "then said"
		}
		cause := "its branch didn't cause it"
		if caused {
			cause = "its branch caused it"
		}
		out = append(out, "    - "+said+" "+cause)
	}
	return out
}

// newCICause is the word to record on the red CI on head, or nil when the latest
// word on it says so already.
func newCICause(records []Record, head string, branchCaused bool) *CICause {
	if caused, said := ciWordsByHead(records)[head].latest(); said && caused == branchCaused {
		return nil
	}
	return &CICause{Head: head, BranchCaused: branchCaused}
}
