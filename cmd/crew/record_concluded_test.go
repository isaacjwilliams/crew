package main

import "testing"

func TestConcludedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"concluded":{"conclusion":" "}`: "a concluded record needs its conclusion",
	})
}
