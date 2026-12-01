package main

import "testing"

func TestAnsweredRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"answered":{"question":"","text":"A"}`:         "an answered record needs its question and its text",
		`"answered":{"question":"cccccccc","text":" "}`: "an answered record needs its question and its text",
		`"answered":{"question":"aaaaaaaa","text":"A"}`: "it names aaaaaaaa, which no line adds as a question",
	})
}
