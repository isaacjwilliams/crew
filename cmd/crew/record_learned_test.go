package main

import "testing"

func TestLearnedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"learned":{"item":"","answer":"A"}`:         "a learned record needs its item and its answer",
		`"learned":{"item":"aaaaaaaa","answer":" "}`: "a learned record needs its item and its answer",
		`"learned":{"item":"cccccccc","answer":"A"}`: "it names cccccccc, which no line adds as an item to learn",
	})
}
