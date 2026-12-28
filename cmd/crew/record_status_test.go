package main

import "testing"

func TestStatusRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"status":{"to":"accepted"}`:                   `a status record needs a task's status, not "accepted"`,
		`"status":{"to":"pr-open","commit":"5555555"}`: `a status record names a commit only for a merge, not for "pr-open"`,
	})
}
