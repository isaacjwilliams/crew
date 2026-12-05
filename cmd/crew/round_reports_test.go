package main

import (
	"slices"
	"testing"
)

// Rounds that sent red CI on aaa1111 and bbb2222, the worker's words on both,
// a round asking for a review, two rounds that sent a conflict with main, and a
// question past MAX_CI_FIXES about ddd4444.
func reportsRecords() []Record {
	round := func(n int, r Round) Record {
		r.Number, r.PR = n, "12"
		return Record{Payload: &r}
	}
	cause := func(head string, branchCaused bool) Record {
		return Record{Payload: &CICause{Head: head, BranchCaused: branchCaused}}
	}
	return []Record{
		round(1, Round{RedCI: RedCI{Head: "aaa1111", Checks: []string{"test", "lint"}}}),
		cause("aaa1111", false),
		round(2, Round{RedCI: RedCI{Head: "bbb2222", Checks: []string{"test"}}}),
		round(3, Round{ReviewRequests: []string{"crew review"}}),
		round(4, Round{Conflict: BaseConflict{Base: "main", At: "eee5555"}}),
		round(5, Round{Conflict: BaseConflict{Base: "main", At: "fff6666"}}),
		cause("bbb2222", true),
		{Payload: &Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "ddd4444", Text: "CI is still red on ddd4444."}},
	}
}

func TestRedCIRounds(t *testing.T) {
	var heads []string
	for _, round := range redCIRounds(reportsRecords()) {
		heads = append(heads, round.RedCI.Head)
	}
	if want := []string{"aaa1111", "bbb2222"}; !slices.Equal(heads, want) {
		t.Errorf("redCIRounds sent red CI on %q, want %q", heads, want)
	}
}

// A round counts toward MAX_CI_FIXES unless the worker's latest word on its
// head is that its branch didn't cause it.
func TestCIFixes(t *testing.T) {
	records := reportsRecords()
	if got := ciFixes(records); got != 1 {
		t.Errorf("ciFixes = %d, want 1: aaa1111's round doesn't count", got)
	}
	records = append(records, Record{Payload: &CICause{Head: "aaa1111", BranchCaused: true}})
	if got := ciFixes(records); got != 2 {
		t.Errorf("once the worker says its branch caused aaa1111 after all, ciFixes = %d, want 2", got)
	}
	unsaid := append(reportsRecords()[:1], reportsRecords()[2:]...)
	if got := ciFixes(unsaid); got != 2 {
		t.Errorf("with no word on aaa1111, ciFixes = %d, want 2: a round counts until the worker says otherwise", got)
	}
	if got := ciFixes(nil); got != 0 {
		t.Errorf("with no rounds, ciFixes = %d", got)
	}
}

// Red CI on a head is reported when a round sent it, or a question put it to
// the user. A word from the worker on a head reports nothing.
func TestCIReported(t *testing.T) {
	records := append(reportsRecords(), Record{Payload: &CICause{Head: "ccc3333", BranchCaused: false}})
	for head, want := range map[string]bool{"aaa1111": true, "bbb2222": true, "ddd4444": true, "ccc3333": false, "eee5555": false} {
		if got := ciReported(records, head); got != want {
			t.Errorf("ciReported(%s) = %v, want %v", head, got, want)
		}
	}
}

func TestConflictReported(t *testing.T) {
	for at, want := range map[string]bool{"eee5555": true, "fff6666": true, "aaa1111": false, "ggg7777": false} {
		if got := conflictReported(reportsRecords(), at); got != want {
			t.Errorf("conflictReported(%s) = %v, want %v", at, got, want)
		}
	}
}
