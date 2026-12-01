package main

import "testing"

func TestSecurityReviewRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"security_review":{"findings":""}`: "a security_review record needs its findings",
	})
}
