package main

import "testing"

// A security_findings record holds what was found, each finding with words.
func TestSecurityFindingsRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"security_findings":{"findings":[]}`:        "a security_findings record needs at least one finding",
		`"security_findings":{"findings":["a"," "]}`: "a security_findings record has an empty finding",
	})
}
