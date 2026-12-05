package main

import (
	"maps"
	"testing"
)

func TestCICauseRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"ci_cause":{"head":"","branch_caused":true}`: "a ci_cause record needs its head",
		`"ci_cause":{"branch_caused":false}`:          "a ci_cause record needs its head",
	})
}

// The worker's latest word on a head is the one that counts, whatever it said
// about other heads in between.
func TestCICausesAreTheLatestWordOnEachHead(t *testing.T) {
	cause := func(head string, branchCaused bool) Record {
		return Record{Payload: &CICause{Head: head, BranchCaused: branchCaused}}
	}
	records := []Record{
		cause("aaa1111", false),
		{Payload: &Round{Number: 1, PR: "7", RedCI: RedCI{Head: "bbb2222", Checks: []string{"test"}}}},
		cause("bbb2222", false),
		cause("aaa1111", true),
	}
	want := map[string]bool{"aaa1111": true, "bbb2222": false}
	if got := ciCauses(records); !maps.Equal(got, want) {
		t.Errorf("ciCauses = %v, want %v", got, want)
	}
}
