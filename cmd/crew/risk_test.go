package main

import (
	"os"
	"strings"
	"testing"
)

func TestRiskLook(t *testing.T) {
	for r, want := range map[Risk]string{
		RiskLow:    "approve from the evidence",
		RiskMedium: "read the diff",
		RiskHigh:   "read the diff; security review ran",
		"":         "read the diff",
		"bogus":    "read the diff",
	} {
		if got := r.Look(); got != want {
			t.Errorf("Risk(%q).Look() = %q, want %q", r, got, want)
		}
	}
	for r, want := range map[Risk]bool{RiskLow: true, RiskMedium: true, RiskHigh: true, "": false, "High": false} {
		if r.Valid() != want {
			t.Errorf("Risk(%q).Valid() = %v", r, !want)
		}
	}
	for r, want := range map[Risk]string{RiskMedium: "medium", "": "no risk tier", "High": "no risk tier"} {
		if got := r.Label(); got != want {
			t.Errorf("Risk(%q).Label() = %q, want %q", r, got, want)
		}
	}
}

// The sentence crew writes in a PR's Risk section is one of those the PR body's
// template gives workers to write.
func TestPRLineIsOneOfTheTemplates(t *testing.T) {
	template, err := os.ReadFile("../../templates/pr-body.md")
	if err != nil {
		t.Fatal(err)
	}
	given := strings.Join(strings.Fields(string(template)), " ")
	for _, r := range risks {
		if line := strings.TrimSuffix(r.PRLine(), "."); !strings.Contains(given, `"`+line+`"`) {
			t.Errorf("templates/pr-body.md doesn't give %q", line)
		}
	}
	if got, want := Risk("").PRLine(), "No risk tier: read the diff."; got != want {
		t.Errorf("a task with no tier gets %q, want %q", got, want)
	}
}
