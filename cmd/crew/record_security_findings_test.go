package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSecurityFindingsRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"security_findings":{"findings":[]}`:             "a security_findings record needs at least one finding",
		`"security_findings":{"findings":["A leak.",""]}`: "a security_findings record has an empty finding",
	})
}

// Findings are open until a security review is recorded after them, whatever the
// records' times say, and wherever a merge of two clones' records puts the lines.
// Open ones keep a high-risk task awaiting its review.
func TestSecurityFindingsAreOpenUntilAReviewFollowsThem(t *testing.T) {
	found := &SecurityFindings{Findings: []string{"A token in a log line."}}
	review := &SecurityReview{Findings: "A token in a log line. Fixed."}
	for name, c := range map[string]struct {
		written []Payload // each an hour before the last
		open    bool
	}{
		"a review and no findings":   {[]Payload{review}, false},
		"found":                      {[]Payload{found}, true},
		"found, then settled":        {[]Payload{found, review}, false},
		"found again since a review": {[]Payload{review, found}, true},
		"found, settled, found":      {[]Payload{found, review, found}, true},
	} {
		for _, merged := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, merged %v", name, merged), func(t *testing.T) {
				task := learnTask(t, "---\nid: 001-a\nrisk: high\n---\n# A\n\n## Log\n")
				addClockBack(t, task, merged, c.written...)
				records, err := task.Records()
				if err != nil {
					t.Fatal(err)
				}
				if _, open := openSecurityFindings(records); open != c.open {
					t.Errorf("openSecurityFindings says open = %v, want %v", open, c.open)
				}
				if awaits, err := task.AwaitsSecurityReview(); awaits != c.open || err != nil {
					t.Errorf("AwaitsSecurityReview = %v, %v; want %v", awaits, err, c.open)
				}
			})
		}
	}
}

// Once the driver has recorded anything of the task, the last security review
// recorded stands over the others, even when a clock put back has it timed
// earliest.
func TestTheLastSecurityReviewStandsOnceTheDriverHasRecords(t *testing.T) {
	found := &SecurityFindings{Findings: []string{"A token in a log line."}}
	last := &SecurityReview{Findings: "A token in a log line. Fixed."}
	for name, written := range map[string][]Payload{
		"after one from before the findings": {&SecurityReview{Findings: "Nothing found."}, found, last},
		"after another that settles them":    {found, &SecurityReview{Findings: "Dealt with."}, last},
		"after another, with no findings":    {&Stepped{Step: "observing", Move: "Under"}, &SecurityReview{Findings: "Nothing found."}, last},
	} {
		for _, merged := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, merged %v", name, merged), func(t *testing.T) {
				task := learnTask(t, "# A\n")
				addClockBack(t, task, merged, written...)
				records, err := task.Records()
				if err != nil {
					t.Fatal(err)
				}
				if r, ok := securityReviewRecord(records); !ok || r.SecurityReview().Findings != last.Findings {
					t.Errorf("the security review on record is %+v, want the last recorded", r.Payload)
				}
			})
		}
	}
}

// addClockBack records written on task in turn, each in a write of its own, on a
// clock that goes back an hour before each. merged then puts the later lines
// first, as a merge of two clones' records may.
func addClockBack(t *testing.T, task Task, merged bool, written ...Payload) {
	t.Helper()
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	for i, p := range written {
		r := Record{ID: fmt.Sprintf("%08x", i+1), At: at.Add(-time.Duration(i) * time.Hour), By: "crew drive", Payload: p}
		if err := task.AddRecords(r); err != nil {
			t.Fatal(err)
		}
	}
	if !merged {
		return
	}
	b, err := os.ReadFile(task.RecordsPath())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitAfter(strings.TrimSuffix(string(b), "\n"), "\n")
	lines[len(lines)-1] += "\n"
	slices.Reverse(lines)
	if err := os.WriteFile(task.RecordsPath(), []byte(strings.Join(lines, "")), 0o644); err != nil {
		t.Fatal(err)
	}
}
