package main

import "testing"

func TestUserDecidedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"user_decided":{"finding":"","decision":"no change"}`:                       "a user_decided record needs its finding",
		`"user_decided":{"finding":"aaaaaaaa","decision":" "}`:                       "a user_decided record needs the user's decision, or undone",
		`"user_decided":{"finding":"aaaaaaaa","decision":"no change","undone":true}`: "an undone user_decided record has no decision",
		`"user_decided":{"finding":"aaaaaaaa","decision":"no change"}`:               "it names aaaaaaaa, which no line adds as a finding",
		`"user_decided":{"finding":"cccccccc","undone":true}`:                        "it names cccccccc, which no line adds as a finding",
	})
}
