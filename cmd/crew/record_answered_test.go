package main

import "testing"

func TestAnsweredRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"answered":{"question":"","text":"A"}`:                          "an answered record needs its question, and its text or a choice",
		`"answered":{"question":"cccccccc","text":" "}`:                  "an answered record needs its question, and its text or a choice",
		`"answered":{"question":"cccccccc","text":"A","choice":"maybe"}`: `an answer's choice is split or review, not "maybe"`,
		`"answered":{"question":"aaaaaaaa","text":"A"}`:                  "it names aaaaaaaa, which no line adds as a question",
	})
}
