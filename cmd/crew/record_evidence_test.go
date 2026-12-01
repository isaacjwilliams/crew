package main

import (
	"strings"
	"testing"
)

func TestEvidenceRecordRefusals(t *testing.T) {
	const want = "an evidence record needs its criterion, its commit in full and what it shows"
	sha := strings.Repeat("a", 40)
	checkPayloadRefusals(t, map[string]string{
		`"evidence":{"criterion":0,"commit":"` + sha + `","ran":true,"shows":"ok"}`: want,
		`"evidence":{"criterion":1,"commit":"abc1234","ran":true,"shows":"ok"}`:     want,
		`"evidence":{"criterion":1,"commit":"` + sha + `","ran":false,"shows":" "}`: want,
	})
}
