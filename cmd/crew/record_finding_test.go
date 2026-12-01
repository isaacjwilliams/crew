package main

import "testing"

func TestFindingRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"finding":{"review":"","number":1,"title":"T","severity":"must fix"}`:                                     "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":0,"title":"T","severity":"must fix"}`:                             "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"","severity":"must fix"}`:                              "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"urgent"}`:                               "'urgent' isn't a severity crew knows: give one of must fix, should fix, fix later, nitpick, withdrawn, disputed or uncertain",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"withdrawn","split":true}`:               "a withdrawn finding isn't held at a severity, so it can't be split, flipped or pre-existing",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix","flipped":true,"split":true}`: "a flipped finding's split or pre-existing label goes on its Verdict line, not its severity",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"nitpick","flipped":true}`:               "only a finding held at must fix or should fix is flipped, not one at nitpick",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix"}`:                             "it names aaaaaaaa, which no line adds as an automated review",
	})
}
