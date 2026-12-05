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

// ciFixes counts the rounds of red CI that count toward MAX_CI_FIXES, each by
// the worker's words on its own head: aaa1111's round doesn't count, and
// bbb2222's does.
func TestCIFixes(t *testing.T) {
	if got := ciFixes(reportsRecords()); got != 1 {
		t.Errorf("ciFixes = %d, want 1: aaa1111's round doesn't count", got)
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
