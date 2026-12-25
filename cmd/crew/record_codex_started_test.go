package main

import "testing"

func TestCodexStartedRecordRefusals(t *testing.T) {
	const needs = "a codex_started record needs its step and its host"
	checkPayloadRefusals(t, map[string]string{
		`"codex_started":{"host":"here"}`:                   needs,
		`"codex_started":{"step":"aaaaaaaa"}`:               needs,
		`"codex_started":{"step":"aaaaaaaa","host":"here"}`: "it is a run for aaaaaaaa, which no line adds as a step",
	})
}
