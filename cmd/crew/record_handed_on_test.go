package main

import "testing"

func TestHandedOnRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"handed_on":{"question":"","why":"W"}`:         "a handed_on record needs its question and its why",
		`"handed_on":{"question":"cccccccc","why":" "}`: "a handed_on record needs its question and its why",
		`"handed_on":{"question":"aaaaaaaa","why":"W"}`: "it hands on aaaaaaaa, which no line adds as a question",
	})
}
