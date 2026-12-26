package main

import "testing"

func TestCodexEndedRecordRefusals(t *testing.T) {
	const missing = "a codex_ended record needs its run and its cost"
	checkPayloadRefusals(t, map[string]string{
		`"codex_ended":{"run":"","cost":"1m"}`:         missing,
		`"codex_ended":{"run":"aaaaaaaa","cost":""}`:   missing,
		`"codex_ended":{"run":"aaaaaaaa","cost":"1m"}`: "it ends aaaaaaaa, which no line adds as a run of Codex",
	})
}
