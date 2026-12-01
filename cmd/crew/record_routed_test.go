package main

import "testing"

func TestRoutedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"routed":{"question":""}`:         "a routed record needs its question",
		`"routed":{"question":"aaaaaaaa"}`: "it routes aaaaaaaa, which no line adds as a question",
	})
}
