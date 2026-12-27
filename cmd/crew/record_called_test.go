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
		`"called":{"step":"aaaaaaaa","session":"s1","fresh":false,"worker":false,"host":"tower"}`:                     "it names aaaaaaaa, which no line adds as a step",
		`"called":{"step":"aaaaaaaa","session":"s1","fresh":true,"worker":false,"host":"tower","notes":["aaaaaaaa"]}`: "a called record of a side call names no notes: only the worker is told them",
	})
}

func TestACallsPromptHoldsOnlyNotes(t *testing.T) {
	err := (&Called{Notes: []string{"f1"}}).checkAmong(map[string]Record{"f1": {ID: "f1", Payload: &FollowedUp{}}})
	if want := "its prompt holds f1, which isn't a note"; err == nil || err.Error() != want {
		t.Errorf("a prompt said to hold a followup that has no note gives %v, want %q", err, want)
	}
}
