package main

import "testing"

func TestRebasedRecordRefusals(t *testing.T) {
	const missing = "a rebased record needs its restack and the commit the rebase made"
	checkPayloadRefusals(t, map[string]string{
		`"rebased":{"restack":"","commit":"c"}`:         missing,
		`"rebased":{"restack":"aaaaaaaa","commit":""}`:  missing,
		`"rebased":{"restack":"aaaaaaaa","commit":"c"}`: "it records the rebase of aaaaaaaa, which no line adds as a restack",
	})
}
