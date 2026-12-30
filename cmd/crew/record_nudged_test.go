package main

import "testing"

func TestNudgedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"nudged":{"resumed":true}`: "a nudged record that resumed the worker needs the head of its branch",
	})
}
