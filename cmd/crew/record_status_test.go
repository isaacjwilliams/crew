package main

import "testing"

func TestStatusRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"status":{"to":"accepted"}`: `a status record needs a task's status, not "accepted"`,
	})
}
