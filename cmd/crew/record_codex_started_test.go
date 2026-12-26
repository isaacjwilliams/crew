package main

import "testing"

func TestCodexStartedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"codex_started":{"step":""}`:         "a codex_started record needs its step",
		`"codex_started":{"step":"aaaaaaaa"}`: "it names aaaaaaaa, which no line adds as a step",
	})
}
