package main

import (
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
// records' times say. Open ones keep a high-risk task awaiting its review.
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
	} {
		t.Run(name, func(t *testing.T) {
			task := learnTask(t, "---\nid: 001-a\nrisk: high\n---\n# A\n\n## Log\n")
			at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
			for i, p := range c.written {
				add(t, task, Record{At: at.Add(-time.Duration(i) * time.Hour), Payload: p})
			}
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
