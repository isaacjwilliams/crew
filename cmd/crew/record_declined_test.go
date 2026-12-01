package main

import "testing"

func TestDeclinedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"declined":{"suggestion":"","reason":"R"}`:         "a declined record needs its suggestion and its reason",
		`"declined":{"suggestion":"aaaaaaaa","reason":" "}`: "a declined record needs its suggestion and its reason",
		`"declined":{"suggestion":"aaaaaaaa","reason":"R"}`: "it names aaaaaaaa, which no line adds as a memory suggestion",
	})
}
