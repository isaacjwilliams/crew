package main

import "testing"

func TestToLearnRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"to_learn":{"text":" "}`: "a to_learn record needs its text",
	})
}
