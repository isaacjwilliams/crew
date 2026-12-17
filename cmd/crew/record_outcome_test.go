package main

import (
	"fmt"
	"os"
	"slices"
	"testing"
)

func TestOutcomeRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"outcome":{"finding":"","kind":"recorded","text":"recorded"}`:                                                "an outcome record needs its finding",
		`"outcome":{"finding":"aaaaaaaa","kind":"left for user","text":"left for user"}`:                              "'left for user' isn't an outcome crew knows: give one of fixed, proposal, recorded, withdrawn, not a defect or left for the user",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","text":"recorded"}`:                                           "an outcome record's text starts with its kind, 'fixed'",
		`"outcome":{"finding":"aaaaaaaa","kind":"left for the user","still_open_from":-1,"text":"left for the user"}`: "an outcome record can't be still open from before the first review",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","still_open_from":1,"text":"fixed in abc1234"}`:               "only a finding left for the user is still open from an earlier review",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","in_description":true,"text":"recorded"}`:                  "only a fixed finding is fixed in the PR description",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded"}`:                                        "it names aaaaaaaa, which no line adds as a finding",
		`"outcome":{"finding":"cccccccc","kind":"recorded","text":"recorded"}`:                                        "it names cccccccc, which no line adds as a finding",

		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"agree"}`:                           "an outcome record has both the author's verdict and its severity, or neither",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","severity":"nitpick"}`:                        "an outcome record has both the author's verdict and its severity, or neither",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","flipped":true}`:                              "an outcome record keeps its finding's labels only with a verdict",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"maybe","severity":"nitpick"}`:      "'maybe' isn't a verdict crew knows: give one of agree, disagree or uncertain",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"agree","severity":"urgent"}`:       "'urgent' isn't a severity crew knows: give one of must fix, should fix, fix later, nitpick, withdrawn, disputed or uncertain",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"agree","severity":"disputed"}`:     "the verdict 'agree' goes with the severity must fix, should fix, fix later or nitpick, not disputed",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"disagree","severity":"must fix"}`:  "the verdict 'disagree' goes with the severity disputed, not must fix",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"uncertain","severity":"disputed"}`: "the verdict 'uncertain' goes with the severity uncertain, not disputed",
	})
}

// TestOutcomeGoesWithTheAuthorsSeverity tries every outcome with each severity
// the author can give: the ones that go with it, and the rest refused.
func TestOutcomeGoesWithTheAuthorsSeverity(t *testing.T) {
	for _, tt := range []struct {
		verdict     Verdict
		severity    Severity
		preExisting bool
		kinds       []Outcome
		list        string
	}{
		{VerdictAgree, SeverityMustFix, false, []Outcome{OutcomeFixed, OutcomeLeftForUser}, "fixed or left for the user"},
		{VerdictAgree, SeverityShouldFix, false, []Outcome{OutcomeFixed, OutcomeLeftForUser}, "fixed or left for the user"},
		{VerdictAgree, SeverityMustFix, true, []Outcome{OutcomeFixed, OutcomeLeftForUser, OutcomeProposal}, "fixed, left for the user or proposal"},
		{VerdictAgree, SeverityShouldFix, true, []Outcome{OutcomeFixed, OutcomeLeftForUser, OutcomeProposal}, "fixed, left for the user or proposal"},
		{VerdictAgree, SeverityFixLater, false, []Outcome{OutcomeFixed, OutcomeLeftForUser, OutcomeProposal}, "fixed, left for the user or proposal"},
		{VerdictAgree, SeverityNitpick, false, []Outcome{OutcomeFixed, OutcomeLeftForUser, OutcomeProposal, OutcomeRecorded}, "fixed, left for the user, proposal or recorded"},
		{VerdictDisagree, SeverityDisputed, false, []Outcome{OutcomeLeftForUser}, "left for the user"},
		{VerdictUncertain, SeverityUncertain, false, []Outcome{OutcomeLeftForUser}, "left for the user"},
	} {
		for _, kind := range outcomes {
			o := FindingOutcome{Finding: "f1", Kind: kind, Text: string(kind), Verdict: tt.verdict, Severity: tt.severity, PreExisting: tt.preExisting}
			want := ""
			if !slices.Contains(tt.kinds, kind) {
				want = fmt.Sprintf("with the author's severity %s, the outcome is %s, not '%s'", tt.severity, tt.list, kind)
			}
			got := ""
			if err := o.check(); err != nil {
				got = err.Error()
			}
			if got != want {
				t.Errorf("%s, pre-existing %v, %s: %q, want %q", tt.severity, tt.preExisting, kind, got, want)
			}
		}
	}
}

// The author may keep any label its finding carries, whatever the verdict, and
// none it doesn't.
func TestOutcomeKeepsOnlyItsFindingsLabels(t *testing.T) {
	const review = `{"id":"a1000001","at":"2026-11-25T10:00:00Z","by":"crew x","automated_review":{"number":1,"reviewers":["claude"],"finding_count":1}}
{"id":"a1000002","at":"2026-11-25T10:00:00Z","by":"crew x","finding":{"review":"a1000001","number":1,"title":"T","severity":"must fix"}}
{"id":"a1000003","at":"2026-11-25T10:00:00Z","by":"crew x","outcome":{"finding":"a1000002","kind":"left for the user","text":"left for the user","verdict":"agree","severity":"must fix",`
	for label, want := range map[string]string{
		`"flipped":true`:      "it keeps the label flipped, which its finding, a1000002, doesn't carry",
		`"pre_existing":true`: "it keeps the label pre-existing, which its finding, a1000002, doesn't carry",
		`"repeat":true`:       "it keeps the label repeat, which its finding, a1000002, doesn't carry",
	} {
		task := learnTask(t, "## Log\n")
		if err := os.WriteFile(task.RecordsPath(), []byte(review+label+"}}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := task.Records(); err == nil || err.Error() != "001-a.records.jsonl:3: "+want {
			t.Errorf("keeping %s: %v, want 001-a.records.jsonl:3: %s", label, err, want)
		}
	}

	byID := map[string]Record{"f1": {ID: "f1", Payload: &Finding{Severity: SeverityMustFix, Flipped: true, PreExisting: true, Repeats: "f0"}}}
	for _, v := range verdicts {
		o := FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, Text: "left for the user", Verdict: v, Severity: v.severities()[0], Flipped: true, PreExisting: true, Repeat: true}
		if err := o.check(); err != nil {
			t.Errorf("%s, keeping every label: %v", v, err)
		}
		if err := o.checkAmong(byID); err != nil {
			t.Errorf("%s, keeping every label its finding carries: %v", v, err)
		}
	}
}

// A finding that's still open from an earlier review is a repeat of one there.
func TestStillOpenOutcomeKeepsTheRepeatLabel(t *testing.T) {
	byID := map[string]Record{"f1": {ID: "f1", Payload: &Finding{Severity: SeverityMustFix, Repeats: "f0"}}}
	o := FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, StillOpenFrom: 1, Text: "left for the user: still open from review 1", Verdict: VerdictAgree, Severity: SeverityMustFix}
	want := "it's still open from an earlier review, but doesn't keep the label repeat, which its finding, f1, carries"
	if err := o.checkAmong(byID); err == nil || err.Error() != want {
		t.Errorf("without the label: %v, want %s", err, want)
	}
	o.Repeat = true
	if err := o.checkAmong(byID); err != nil {
		t.Errorf("with the label: %v", err)
	}
	if err := (&FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, StillOpenFrom: 1, Text: o.Text}).checkAmong(byID); err != nil {
		t.Errorf("with no verdict: %v", err)
	}
}
