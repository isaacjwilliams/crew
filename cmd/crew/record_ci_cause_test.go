package main

import (
	"maps"
	"slices"
	"testing"
)

func TestCICauseRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"ci_cause":{"head":"","branch_caused":true}`: "a ci_cause record needs its head",
		`"ci_cause":{"branch_caused":false}`:          "a ci_cause record needs its head",
	})
}

// The worker's words on each head are in the order it gave them, whatever it
// said about other heads in between.
func TestCIWordsByHeadKeepsEachHeadsWordsInOrder(t *testing.T) {
	cause := func(head string, branchCaused bool) Record {
		return Record{Payload: &CICause{Head: head, BranchCaused: branchCaused}}
	}
	records := []Record{
		cause("aaa1111", false),
		{Payload: &Round{Number: 1, PR: "7", RedCI: RedCI{Head: "bbb2222", Checks: []string{"test"}}}},
		cause("bbb2222", false),
		cause("aaa1111", true),
	}
	want := map[string]CIWords{"aaa1111": {false, true}, "bbb2222": {false}}
	if got := ciWordsByHead(records); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("ciWordsByHead = %v, want %v", got, want)
	}
}

// A round of red CI counts toward MAX_CI_FIXES until the worker's latest word
// on its head is that its branch didn't cause it.
func TestCIWordsCountTowardCIFixesByTheLatestWord(t *testing.T) {
	for _, c := range []struct {
		words CIWords
		want  bool
	}{
		{nil, true},
		{CIWords{true}, true},
		{CIWords{false}, false},
		{CIWords{true, false}, false},
		{CIWords{false, true}, true},
	} {
		if got := c.words.countsTowardCIFixes(); got != c.want {
			t.Errorf("CIWords%v.countsTowardCIFixes() = %v, want %v", c.words, got, c.want)
		}
	}
}

// crew show lists the worker's words oldest first, the first as what it said
// and each later one as what it then said.
func TestCIWordsShownLines(t *testing.T) {
	if got := CIWords(nil).shownLines(); got != nil {
		t.Errorf("with no words, shownLines = %q, want none", got)
	}
	want := []string{
		"    - the worker said its branch didn't cause it",
		"    - then said its branch caused it",
		"    - then said its branch didn't cause it",
	}
	if got := (CIWords{false, true, false}).shownLines(); !slices.Equal(got, want) {
		t.Errorf("shownLines =\n%q\nwant\n%q", got, want)
	}
}

// A word on a head is recorded only when the latest word there says otherwise.
func TestNewCICauseIsOnlyAChangedWord(t *testing.T) {
	var records []Record
	for _, caused := range []bool{false, false, true, true, false} {
		if cause := newCICause(records, "aaa1111", caused); cause != nil {
			records = append(records, Record{Payload: cause})
		}
	}
	if got, want := ciWordsByHead(records)["aaa1111"], (CIWords{false, true, false}); !slices.Equal(got, want) {
		t.Errorf("the words on aaa1111 are %v, want %v", got, want)
	}
}
