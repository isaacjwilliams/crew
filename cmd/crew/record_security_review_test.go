package main

import (
	"cmp"
	"fmt"
	"os"
	"testing"
	"time"
)

func TestSecurityReviewRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"security_review":{"findings":""}`: "a security_review record needs its findings",
	})
}

// A high-risk task awaits its security review until one is recorded through
// crew: one typed under ## Evidence is for people. Before crew migrate it
// can't tell, so it says why rather than take there to be none. A task below
// high risk needs none, so its records aren't read.
func TestAwaitsSecurityReview(t *testing.T) {
	typed := "## Evidence\n" + securityReview + "\nNothing found.\n\n## Log\n"
	for _, c := range []struct {
		name, risk string
		review     bool // recorded through crew
		migrated   bool
		awaits     bool
		err        string
	}{
		{name: "high risk, none recorded", risk: "high", migrated: true, awaits: true},
		{name: "high risk, recorded", risk: "high", review: true, migrated: true},
		{name: "high risk, before crew migrate", risk: "high", err: "p's ledger isn't migrated to this crew's records yet: run crew migrate"},
		{name: "medium risk, before crew migrate", risk: "medium"},
	} {
		t.Run(c.name, func(t *testing.T) {
			task := learnTask(t, "---\nid: 001-a\nrisk: "+c.risk+"\n---\n# A\n\n"+typed)
			if c.review {
				r := newRecord("crew record-security-review", nil)
				r.Payload = &SecurityReview{Findings: "Nothing found."}
				if err := task.AddRecords(r); err != nil {
					t.Fatal(err)
				}
			}
			if !c.migrated {
				os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644)
			}
			awaits, err := task.AwaitsSecurityReview()
			if awaits != c.awaits || fmt.Sprint(err) != cmp.Or(c.err, "<nil>") {
				t.Errorf("AwaitsSecurityReview = %v, %v; want %v, %s", awaits, err, c.awaits, cmp.Or(c.err, "<nil>"))
			}
		})
	}
}

// A task's security review is its newest record of one.
func TestSecurityReviewRecordIsTheNewest(t *testing.T) {
	task := learnTask(t, "# A\n\n## Log\n")
	if _, ok := securityReviewRecord(nil); ok {
		t.Error("securityReviewRecord with no records found one")
	}
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	for _, r := range []Record{
		{At: at.Add(time.Hour), Payload: &SecurityReview{Findings: "A token in a log line; removed it."}},
		{At: at, Payload: &SecurityReview{Findings: "A token in a log line."}}, // older, though written later
		{At: at.Add(2 * time.Hour), Payload: &ToLearn{Text: "Does it page?"}},
	} {
		add(t, task, r)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := securityReviewRecord(records); !ok || r.SecurityReview().Findings != "A token in a log line; removed it." {
		t.Errorf("securityReviewRecord = %+v, %v; want the newer review", r.SecurityReview(), ok)
	}
}
