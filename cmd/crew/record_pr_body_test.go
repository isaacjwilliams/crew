package main

import "testing"

func TestPRBodyRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"pr_body":{"text":" \n"}`: "a pr_body record needs its text",
	})
}
