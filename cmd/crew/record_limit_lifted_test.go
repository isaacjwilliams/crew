package main

import "testing"

func TestLimitLiftedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"limit_lifted":{"limit":""}`:         "a limit_lifted record needs its limit",
		`"limit_lifted":{"limit":"aaaaaaaa"}`: "it lifts aaaaaaaa, which no line adds as a usage limit with no lift time",
	})
}
