package main

import "testing"

func TestEvidenceOverruledRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"evidence_overruled":{}`:                      "an evidence_overruled record needs its evidence",
		`"evidence_overruled":{"evidence":"aaaaaaaa"}`: "it overrules aaaaaaaa, which isn't evidence",
	})
}
