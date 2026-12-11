package main

import "testing"

func TestOutcomeRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"outcome":{"finding":"","kind":"recorded","text":"recorded"}`:                                                "an outcome record needs its finding",
		`"outcome":{"finding":"aaaaaaaa","kind":"left for user","text":"left for user"}`:                              "'left for user' isn't an outcome crew knows: give one of fixed, proposal, recorded, withdrawn, not a defect or left for the user",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","text":"recorded"}`:                                           "an outcome record's text starts with its kind, 'fixed'",
		`"outcome":{"finding":"aaaaaaaa","kind":"left for the user","still_open_from":-1,"text":"left for the user"}`: "an outcome record can't be still open from before the first review",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","still_open_from":1,"text":"fixed in abc1234"}`:               "only a finding left for the user is still open from an earlier review",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","in_description":true,"text":"recorded"}`:                  "only a fixed finding is fixed in the PR description",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded"}`:                                        "it names aaaaaaaa, which no line adds as a finding",
		`"outcome":{"finding":"cccccccc","kind":"recorded","text":"recorded"}`:                                        "it names cccccccc, which no line adds as a finding",
	})
}
