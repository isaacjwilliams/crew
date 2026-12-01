package main

import (
	"errors"
	"regexp"
	"strings"
)

// CriterionEvidence, an evidence record, shows one of a task's acceptance
// criteria holds: the commit its check ran on, whether it ran, and what it
// shows. crew record-evidence writes it. A later record for the same criterion
// replaces it.
type CriterionEvidence struct {
	Criterion int    `json:"criterion"` // its number, from 1
	Commit    string `json:"commit"`    // in full
	Ran       bool   `json:"ran"`
	// What ran and what it showed, or what was seen and how. For a check that
	// didn't run, why it couldn't, and what to try.
	Shows string `json:"shows"`
}

func init() {
	registerPayload("evidence", &CriterionEvidence{})
	registerView(evidenceHeading, withEvidence)
}

func (r Record) Evidence() *CriterionEvidence { p, _ := r.Payload.(*CriterionEvidence); return p }

func (e *CriterionEvidence) check() error {
	if e.Criterion < 1 || !fullSHA.MatchString(e.Commit) || strings.TrimSpace(e.Shows) == "" {
		return errors.New("an evidence record needs its criterion, its commit in full and what it shows")
	}
	return nil
}

// fullSHA is a commit's SHA as git gives it in full.
var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)
