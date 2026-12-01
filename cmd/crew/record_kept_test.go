package main

import "testing"

func TestKeptRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"kept":{"suggestion":""}`:         "a kept record needs its suggestion",
		`"kept":{"suggestion":"aaaaaaaa"}`: "it names aaaaaaaa, which no line adds as a memory suggestion",
	})
}
