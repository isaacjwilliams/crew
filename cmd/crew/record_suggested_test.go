package main

import "testing"

func TestSuggestedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"suggested":{"fact":" ","why":"W","source":"lead"}`: "a suggested record needs its fact, its why and its source",
		`"suggested":{"fact":"F","why":" ","source":"lead"}`: "a suggested record needs its fact, its why and its source",
		`"suggested":{"fact":"F","why":"W","source":""}`:     "a suggested record needs its fact, its why and its source",
	})
}
