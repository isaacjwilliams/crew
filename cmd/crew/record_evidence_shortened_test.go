package main

import "testing"

func TestEvidenceShortenedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"evidence_shortened":{"evidence":"aaaaaaaa","shows":" \n"}`: "an evidence_shortened record needs its evidence and what it shows",
		`"evidence_shortened":{"shows":"ok"}`:                        "an evidence_shortened record needs its evidence and what it shows",
		`"evidence_shortened":{"evidence":"aaaaaaaa","shows":"ok"}`:  "it shortens aaaaaaaa, which isn't evidence",
	})
}
