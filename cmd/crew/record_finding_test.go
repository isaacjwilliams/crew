package main

import (
	"os"
	"strings"
	"testing"
)

func TestFindingRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"finding":{"review":"","number":1,"title":"T","severity":"must fix"}`:                                          "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":0,"title":"T","severity":"must fix"}`:                                  "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"","severity":"must fix"}`:                                   "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"urgent"}`:                                    "'urgent' isn't a severity crew knows: give one of must fix, should fix, fix later, nitpick, withdrawn, disputed or uncertain",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"withdrawn","split":true}`:                    "a withdrawn finding isn't held at a severity, so it can't be split, flipped or pre-existing",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix","flipped":true,"split":true}`:      "a flipped finding's split or pre-existing label goes on its Verdict line, not its severity",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"nitpick","flipped":true}`:                    "only a finding held at must fix or should fix is flipped, not one at nitpick",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix","text":"W"}`:                       "a finding record that holds a reviewer's words needs the reviewer",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"disputed","reviewer":"claude"}`:              "a reviewer gives a finding one of must fix, should fix, fix later or nitpick, not disputed",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix","reviewer":"claude","split":true}`: "a finding as one reviewer reported it can't be split",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix"}`:                                  "it names aaaaaaaa, which no line adds as an automated review",
	})
}

// A finding's labels go on a severity a reviewer holds it at, and flipped goes on
// must fix or should fix: alone, unless the finding is as its reviewer reported it.
func TestFindingRefusesLabelsItsSeverityCantCarry(t *testing.T) {
	for _, c := range []struct {
		f    Finding
		want string
	}{
		{Finding{Severity: SeverityWithdrawn, Split: true}, "a withdrawn finding isn't held"},
		{Finding{Severity: SeverityDisputed, PreExisting: true}, "a disputed finding isn't held"},
		{Finding{Severity: SeverityMustFix, Flipped: true, PreExisting: true}, "goes on its Verdict line"},
		{Finding{Severity: SeverityNitpick, Flipped: true}, "not one at nitpick"},
	} {
		c.f.Review, c.f.Number, c.f.Title = "aaaaaaaa", 1, "a"
		if err := c.f.check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.f, err, c.want)
		}
	}
	for _, f := range []Finding{
		{Severity: SeverityShouldFix, Split: true, PreExisting: true},
		{Severity: SeverityShouldFix, Flipped: true},
		{Severity: SeverityMustFix, Flipped: true, PreExisting: true, Reviewer: reviewerClaude},
	} {
		f.Review, f.Number, f.Title = "aaaaaaaa", 1, "a"
		if err := f.check(); err != nil {
			t.Errorf("%+v: %v", f, err)
		}
	}
}

// Only a reviewer that reported in a review raised a finding of it.
func TestFindingNamesAReviewerThatReported(t *testing.T) {
	review := AutomatedReview{Number: 2, Reviewers: reviewers, Failed: []string{reviewerCodex}}
	byID := map[string]Record{"r2": {ID: "r2", Payload: &review}}
	if err := (&Finding{Review: "r2", Reviewer: reviewerClaude}).checkAmong(byID); err != nil {
		t.Errorf("a finding of the reviewer that reported: %v", err)
	}
	const want = "'codex' raised it, but didn't report in review 2"
	if err := (&Finding{Review: "r2", Reviewer: reviewerCodex}).checkAmong(byID); err == nil || err.Error() != want {
		t.Errorf("a finding of the one that failed: %v, want %q", err, want)
	}
}

// A finding repeats a finding of an earlier review, which it names by its
// record's ID, and reads back naming it.
func TestFindingRepeats(t *testing.T) {
	const reviews = `{"id":"a1000001","at":"2026-11-25T10:00:00Z","by":"crew x","automated_review":{"number":1,"reviewers":["claude"],"finding_count":1}}
{"id":"a1000002","at":"2026-11-25T10:00:00Z","by":"crew x","finding":{"review":"a1000001","number":1,"title":"T","severity":"must fix"}}
{"id":"a2000001","at":"2026-11-25T11:00:00Z","by":"crew x","automated_review":{"number":2,"reviewers":["claude"],"finding_count":2}}
{"id":"a2000002","at":"2026-11-25T11:00:00Z","by":"crew x","finding":{"review":"a2000001","number":1,"title":"T","severity":"must fix"}}
`
	read := func(repeat string) ([]Record, error) {
		t.Helper()
		task := learnTask(t, "## Log\n")
		if err := os.WriteFile(task.RecordsPath(), []byte(reviews+repeat+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return task.Records()
	}
	for repeat, want := range map[string]string{
		`{"id":"bbbbbbbb","at":"2026-11-25T11:00:00Z","by":"crew x","finding":{"review":"a2000001","number":2,"title":"T","severity":"must fix","repeats":"cccccccc"}}`: "it repeats cccccccc, which no line adds as a finding",
		`{"id":"bbbbbbbb","at":"2026-11-25T11:00:00Z","by":"crew x","finding":{"review":"a2000001","number":2,"title":"T","severity":"must fix","repeats":"a1000001"}}`: "it repeats a1000001, which no line adds as a finding",
		`{"id":"bbbbbbbb","at":"2026-11-25T11:00:00Z","by":"crew x","finding":{"review":"a2000001","number":2,"title":"T","severity":"must fix","repeats":"a2000002"}}`: "finding 2.2 repeats 2.1, but a repeat names a finding of an earlier review",
		`{"id":"bbbbbbbb","at":"2026-11-25T11:00:00Z","by":"crew x","finding":{"review":"a1000001","number":2,"title":"T","severity":"must fix","repeats":"a2000002"}}`: "finding 1.2 repeats 2.1, but a repeat names a finding of an earlier review",
	} {
		if _, err := read(repeat); err == nil || err.Error() != "001-a.records.jsonl:5: "+want {
			t.Errorf("reading\n%s\n= %v\nwant 001-a.records.jsonl:5: %s", repeat, err, want)
		}
	}
	records, err := read(`{"id":"bbbbbbbb","at":"2026-11-25T11:00:00Z","by":"crew x","finding":{"review":"a2000001","number":2,"title":"T","severity":"must fix","repeats":"a1000002"}}`)
	if err != nil {
		t.Fatal(err)
	}
	reviewed := recordedReviews(records)
	if got := reviewed[1].Findings[1]; got.Repeats != reviewed[0].Findings[0].ID || got.ID != "bbbbbbbb" {
		t.Errorf("finding 2.2 reads back as %s repeating %q, want bbbbbbbb repeating 1.1, %s", got.ID, got.Repeats, reviewed[0].Findings[0].ID)
	}
}
