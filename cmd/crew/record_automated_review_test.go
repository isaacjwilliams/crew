package main

import "testing"

func TestAutomatedReviewRecordRefusals(t *testing.T) {
	const commits = `"from":"1111111","fork":"0000000","head":"2222222"`
	checkPayloadRefusals(t, map[string]string{
		`"automated_review":{"number":0,` + commits + `,"reviewers":["claude"],"finding_count":0}`:                                   "an automated_review record needs its number and the commits it read",
		`"automated_review":{"number":1,"from":"","fork":"0000000","head":"2222222","reviewers":["claude"],"finding_count":0}`:       "an automated_review record needs its number and the commits it read",
		`"automated_review":{"number":1,"from":"1111111","fork":"","head":"2222222","reviewers":["claude"],"finding_count":0}`:       "an automated_review record needs its number and the commits it read",
		`"automated_review":{"number":1,"from":"1111111","fork":"0000000","head":"","reviewers":["claude"],"finding_count":0}`:       "an automated_review record needs its number and the commits it read",
		`"automated_review":{"number":1,` + commits + `,"reviewers":[],"finding_count":0}`:                                           "an automated_review record needs the reviewers that ran it",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude"],"finding_count":-1}`:                                  "an automated_review record can't have fewer than no findings",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","gpt"],"finding_count":0}`:                             "'gpt' isn't a reviewer crew knows: give claude or codex",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude"],"failed":["codex"],"finding_count":0}`:                "'codex' failed but isn't among the reviewers that ran it (claude)",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude"],"finding_count":0,"replaces":"aaaaaaaa"}`:             "it names aaaaaaaa, which no line adds as an automated review",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","codex"],"failed":["gpt"],"finding_count":0}`:          "'gpt' isn't a reviewer crew knows: give claude or codex",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","codex"],"failed":["claude"],"finding_count":0,"x":1}`: `not a record crew can read: json: unknown field "x"`,
	})
}
