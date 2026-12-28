package main

import "testing"

func TestToldToWrapUpRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"told_to_wrap_up":{}`:                  "a told_to_wrap_up record needs its call",
		`"told_to_wrap_up":{"call":"aaaaaaaa"}`: "it names aaaaaaaa, which no line adds as a call",
	})
}
