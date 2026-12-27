package main

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// CriterionEvidence, an evidence record, is what the check of one of a task's
// acceptance criteria showed: the commit it ran on, whether it ran, whether it
// failed, and what it shows. crew record-evidence writes it, for a criterion that
// holds; the driver writes it from what a gathering call returns, a failed check
// included. A later record for the same criterion replaces it.
type CriterionEvidence struct {
	Criterion int    `json:"criterion"` // its number, from 1
	Commit    string `json:"commit"`    // in full
	Ran       bool   `json:"ran"`
	// The check ran, and the criterion doesn't hold: the task isn't handed over
	// until a later record says it does.
	Failed bool `json:"failed,omitempty"`
	// What ran and what it showed, or what was seen and how. For a check that
	// didn't run, why it couldn't, and what to try.
	Shows string `json:"shows"`
	// The criterion's words then, in full, by which crew can tell whether the
	// evidence is for the criterion as the brief has it now. Only the driver
	// writes them.
	Wording string `json:"wording,omitempty"`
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
	if e.Failed && !e.Ran {
		return errors.New("an evidence record can't say a check failed that didn't run")
	}
	return nil
}

// criterion is the criterion the evidence is for, by its number and its first
// line in criteria, the brief's.
func (e *CriterionEvidence) criterion(criteria []string) string {
	return fmt.Sprintf("%d. %s", e.Criterion, criterionLine(criteria, e.Criterion))
}

// criterionLine is criterion n's first line in criteria, the brief's.
func criterionLine(criteria []string, n int) string {
	if n > len(criteria) {
		return "(a criterion the brief no longer has)" // its criteria were edited since
	}
	return criteria[n-1]
}

// heading heads the evidence where crew prints it: its criterion, and the commit
// its check ran on.
func (e *CriterionEvidence) heading(criteria []string) string {
	return fmt.Sprintf("### %s (on %s)", e.criterion(criteria), cut(e.Commit, 12))
}

// fullSHA is a commit's SHA as git gives it in full.
var fullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// recordedEvidence is the evidence recorded through crew, by the number of the
// criterion it shows: each criterion's newest record, as newest picks it.
func recordedEvidence(records []Record) map[int]Record {
	evidence := map[int]Record{}
	for _, r := range records {
		if r.Evidence() == nil {
			continue
		}
		n := r.Evidence().Criterion
		if _, picked := evidence[n]; !picked {
			evidence[n], _ = newest(records, func(r Record) bool { e := r.Evidence(); return e != nil && e.Criterion == n })
		}
	}
	return evidence
}

// withEvidence is the task file's lines with the evidence and security review
// recorded through crew under ## Evidence, above what's typed there
// (withRecordedAbove). When crew can't read the records, the section says why;
// before crew migrate, there are none to show.
func withEvidence(t Task, ls []string) []string {
	records, unread := t.Records()
	var shown []string
	switch {
	case errors.Is(unread, errNotMigrated):
	case unread != nil:
		shown = []string{"crew can't read the evidence recorded through crew: " + unread.Error()}
	default:
		shown = evidenceLines(t, records)
	}
	return withRecordedAbove(ls, evidenceHeading, shown)
}

// evidenceLines are the evidence records as crew show prints them: each
// criterion's newest, in order, with whether its check ran or failed and what it
// shows, then the newest security review. The security review is shown here too
// because it's part of the same ## Evidence section.
func evidenceLines(t Task, records []Record) []string {
	var out []string
	entry := func(heading, status, body string) {
		if len(out) > 0 {
			out = append(out, "")
		}
		out = append(append(out, heading, status), strings.Split(body, "\n")...)
	}
	criteria := t.AcceptanceCriteria()
	evidence := recordedEvidence(records)
	for _, n := range slices.Sorted(maps.Keys(evidence)) {
		r := evidence[n]
		e := r.Evidence()
		ran := "Ran"
		switch {
		case !e.Ran:
			ran = "Not run"
		case e.Failed:
			ran = "Ran, and failed"
		}
		entry(e.heading(criteria), fmt.Sprintf("%s; recorded %s:", ran, stamp(r)), e.Shows)
	}
	if r, open := openSecurityFindings(records); open {
		entry(securityReview, fmt.Sprintf("Found %s, with nothing recorded yet of what was done about it:", stamp(r)), numbered(r.SecurityFindings().Findings))
	} else if r, ok := securityReviewRecord(records); ok {
		entry(securityReview, fmt.Sprintf("Recorded %s:", stamp(r)), r.SecurityReview().Findings)
	}
	return out
}
