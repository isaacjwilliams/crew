package main

// A task's risk tier, and the look at its PR each tier asks of the user.

import "slices"

// A task's risk tier: what kind of look its PR needs from the user. The lead
// sets it at intake, and crew raises it to high when the branch touches one of
// the project's sensitive paths. Crew never lowers it.
type Risk string

const (
	RiskLow    Risk = "low"
	RiskMedium Risk = "medium"
	RiskHigh   Risk = "high"
)

// risks are the tiers, cheapest look first.
var risks = []Risk{RiskLow, RiskMedium, RiskHigh}

// riskMeans is when a task gets each tier, which crew help says after its look.
var riskMeans = map[Risk]string{
	RiskLow:    "no new structure: docs, copy, tests, a fix\ninside existing code",
	RiskMedium: "adds or changes structure",
	RiskHigh:   "touches a sensitive path, or can't be undone:\na migration, public API, dependency or\ndesign principle",
}

func (r Risk) Valid() bool { return slices.Contains(risks, r) }

// Look is what the tier asks of the user before they merge. A task without a
// tier, one marked ready before crew ready asked for one say, gets the safe
// look: the diff.
func (r Risk) Look() string {
	switch r {
	case RiskLow:
		return "approve from the evidence"
	case RiskMedium:
		return "read the diff"
	case RiskHigh:
		return "read the diff; security review ran"
	}
	return "read the diff"
}

// PRLine is the sentence a PR's Risk section opens with: the tier, and the look it
// asks for.
func (r Risk) PRLine() string {
	tier := "No risk tier"
	if r.Valid() {
		tier = sentence(string(r)) + " risk"
	}
	return tier + ": " + r.Look() + "."
}

// Label names the tier, or says there's none.
func (r Risk) Label() string {
	if !r.Valid() {
		return "no risk tier"
	}
	return string(r)
}

// order puts tiers cheapest look first. A task without a tier needs the diff
// read, so it comes after high.
func (r Risk) order() int {
	if i := slices.Index(risks, r); i >= 0 {
		return i
	}
	return len(risks)
}
