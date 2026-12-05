package main

import (
	"fmt"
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

// recordCICause records the worker's word on a head only when its latest word
// there says otherwise.
func TestRecordCICauseRecordsOnlyAChangedWord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := migrateTask(t, f.Crew, "p", "001-a", "", 0)
	writeFile(t, f.Crew, fmt.Sprintf("%d\n", ledgerFormat), "projects", "p", "ledger-format")
	var recorded []bool
	for _, caused := range []bool{false, false, true, true, false} {
		added, err := task.recordCICause("aaa1111", caused)
		if err != nil {
			t.Fatal(err)
		}
		recorded = append(recorded, added)
	}
	if want := []bool{true, false, true, false, true}; !slices.Equal(recorded, want) {
		t.Errorf("recordCICause recorded %v, want %v", recorded, want)
	}
	records, _ := task.Records()
	if got, want := ciWordsByHead(records)["aaa1111"], (CIWords{false, true, false}); !slices.Equal(got, want) {
		t.Errorf("the words on aaa1111 are %v, want %v", got, want)
	}
}
