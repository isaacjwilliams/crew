package main

import "testing"

func TestCalledRecordRefusals(t *testing.T) {
	const missing = "a called record needs its step, its session and its host"
	checkPayloadRefusals(t, map[string]string{
		`"called":{"step":"","session":"s1","fresh":true,"worker":true,"host":"tower"}`:         missing,
		`"called":{"step":"aaaaaaaa","session":"","fresh":true,"worker":true,"host":"tower"}`:   missing,
		`"called":{"step":"aaaaaaaa","session":"s1","fresh":true,"worker":true,"host":""}`:      missing,
		`"called":{"step":"aaaaaaaa","session":"s1","fresh":true,"worker":true,"host":"tower"}`: "it names aaaaaaaa, which no line adds as a step",
		// A side call may resume its session: only its step's missing record is refused.
		`"called":{"step":"aaaaaaaa","session":"s1","fresh":false,"worker":false,"host":"tower"}`: "it names aaaaaaaa, which no line adds as a step",
	})
}
