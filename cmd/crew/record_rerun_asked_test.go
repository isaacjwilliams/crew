package main

import "testing"

func TestRerunAskedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"rerun_asked":{"run":0}`:               "a rerun_asked record needs its run",
		`"rerun_asked":{"refused":"HTTP 502."}`: "a rerun_asked record needs its run",
	})
}
