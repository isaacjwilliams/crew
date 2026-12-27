package main

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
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
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","same_as":"bbbbbbbb"}`:                        "an outcome record says its finding is one defect with another only with a verdict",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"maybe","severity":"nitpick"}`:      "'maybe' isn't a verdict crew knows: give one of agree, disagree or uncertain",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"agree","severity":"urgent"}`:       "'urgent' isn't a severity crew knows: give one of must fix, should fix, fix later, nitpick, withdrawn, disputed or uncertain",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"agree","severity":"disputed"}`:     "the verdict 'agree' goes with the severity must fix, should fix, fix later or nitpick, not disputed",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"disagree","severity":"must fix"}`:  "the verdict 'disagree' goes with the severity disputed, not must fix",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"uncertain","severity":"disputed"}`: "the verdict 'uncertain' goes with the severity uncertain, not disputed",
	})
}

// With the author's verdict, an outcome's fields say what was done, and each
// kind has those that fit it.
func TestOutcomeRecordRefusesFieldsItsKindHasNoUseFor(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","text":"recorded","verdict":"agree","severity":"nitpick"}`:                                             "an outcome record with the author's verdict says what was done in its fields, not in a text",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","verdict":"agree","severity":"nitpick"}`:                                                                  "a fixed finding names the commits that fixed it, or says the fix is in the PR description",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","commits":["abc1234"],"verdict":"agree","severity":"nitpick"}`:                                            "an outcome record names each commit by its full SHA, not 'abc1234'",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","in_description":true,"instances":-1,"verdict":"agree","severity":"nitpick"}`:                             "a fix can't have fewer than no instances",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","in_description":true,"why":"w","verdict":"agree","severity":"nitpick"}`:                                  "a fixed finding has no why: what it left undone goes in left_undone",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","in_description":true,"proposal":"p.md","verdict":"agree","severity":"nitpick"}`:                          "a finding whose outcome is a proposal names it, and no other does: a fix names the proposal for what it left undone in left_undone",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","in_description":true,"left_undone":{"proposal":"p.md","why":""},"verdict":"agree","severity":"nitpick"}`: "what a fix left undone says why: what's left, or why its proposal's fix is large",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","commits":["abc1234000000000000000000000000000000000"],"verdict":"agree","severity":"nitpick"}`:        "only a fixed finding has commits, instances or anything left undone",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","instances":2,"verdict":"agree","severity":"nitpick"}`:                                                 "only a fixed finding has commits, instances or anything left undone",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","left_undone":{"why":"w"},"verdict":"agree","severity":"nitpick"}`:                                     "only a fixed finding has commits, instances or anything left undone",
		`"outcome":{"finding":"aaaaaaaa","kind":"fixed","in_description":true,"in_tests":true,"verdict":"agree","severity":"nitpick"}`:                            "only a finding fixed in a commit is fixed in tests alone",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","in_tests":true,"verdict":"agree","severity":"nitpick"}`:                                               "only a finding fixed in a commit is fixed in tests alone",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","why":"w","verdict":"agree","severity":"nitpick"}`:                                                     "a recorded finding has no why",
		`"outcome":{"finding":"aaaaaaaa","kind":"proposal","why":"w","verdict":"agree","severity":"nitpick"}`:                                                     "a finding whose outcome is a proposal names it, and no other does: a fix names the proposal for what it left undone in left_undone",
		`"outcome":{"finding":"aaaaaaaa","kind":"proposal","proposal":"p.md","verdict":"agree","severity":"nitpick"}`:                                             "a proposal says why its fix is large",
		`"outcome":{"finding":"aaaaaaaa","kind":"left for the user","verdict":"agree","severity":"nitpick"}`:                                                      "a finding the author agrees with says why it's left for the user",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","approach":{"decided":"dropped","why":"w"},"verdict":"agree","severity":"nitpick"}`:                    "'dropped' isn't what crew knows an approach to be: give one of kept or changed",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","approach":{"decided":"kept","why":""},"verdict":"agree","severity":"nitpick"}`:                        "an approach says why it's kept, or what it changed to",
		`"outcome":{"finding":"aaaaaaaa","kind":"recorded","commits":["abc1234000000000000000000000000000000000"],"text":"recorded"}`:                             "an outcome record says what was done in fields only with the author's verdict",
	})
}

// done is what was done about a finding whose outcome is kind.
func done(kind Outcome) worker.Handling {
	switch kind {
	case OutcomeFixed:
		return inCommits("abc1234")
	case OutcomeProposal:
		return worker.Handling{Proposal: "013-h.md", Why: "its fix is large"}
	case OutcomeLeftForUser:
		return worker.Handling{Why: "its fix would cross criterion 2"}
	}
	return worker.Handling{}
}

// An outcome a call returned makes a record that holds each of its facts, which
// a person reads in the style of the forms implementer.md gives. Nothing written in a why
// changes what crew takes the outcome to be.
func TestReturnedOutcomeIsToldFromItsFields(t *testing.T) {
	const abc, def = "abc1234000000000000000000000000000000000", "def5678000000000000000000000000000000000"
	for _, tt := range []struct{ returned, sentence string }{
		{`"kind":"fixed","commits":["` + abc + `"]`, "fixed in abc1234"},
		{`"kind":"fixed","commits":["` + abc + `","` + def + `"],"instances":2`, "fixed in abc1234 and def5678 (2 instances)"},
		{`"kind":"fixed","in_description":true`, "fixed in the PR description"},
		{`"kind":"fixed","commits":["` + abc + `"],"in_tests":true,"instances":2`, "fixed in abc1234 (2 instances), changing no code but tests"},
		{`"kind":"fixed","commits":["` + abc + `"],"in_description":true`, "fixed in abc1234 and the PR description"},
		{`"kind":"fixed","commits":["` + abc + `"],"instances":2,"left_undone":{"proposal":"013-h.md","why":"its fix is large"}`, "fixed in abc1234 (2 instances); proposal 013-h.md: its fix is large"},
		{`"kind":"fixed","commits":["` + abc + `"],"instances":2,"left_undone":{"why":"also at the fork point, f.go:9"}`, "fixed in abc1234 (2 instances); left for the user: also at the fork point, f.go:9"},
		{`"kind":"fixed","commits":["` + abc + `"],"approach":{"decided":"kept","why":"it's small"}`, "fixed in abc1234; approach kept: it's small"},
		{`"kind":"proposal","proposal":"013-h.md","why":"its fix is large"`, "proposal 013-h.md: its fix is large"},
		{`"kind":"recorded"`, "recorded"},
		{`"kind":"left for the user","why":"fixed in the PR description"`, "left for the user: fixed in the PR description"},
		{`"kind":"left for the user","still_open_from":2`, "left for the user: still open from review 2"},
		{`"kind":"left for the user","why":"it grew","approach":{"decided":"changed","why":"one lock"}`, "left for the user: it grew; approach changed: one lock"},
	} {
		var o worker.Outcome
		if err := json.Unmarshal([]byte(`{"finding":2,"same_as":1,"verdict":"agree","severity":"nitpick","flipped":true,"pre_existing":true,"repeat":true,`+tt.returned+`}`), &o); err != nil {
			t.Fatal(err)
		}
		got, err := returnedOutcome(map[int]string{1: "f1", 2: "f2"}, o)
		if err != nil {
			t.Fatal(err)
		}
		want := &FindingOutcome{Finding: "f2", SameAs: "f1", Kind: Outcome(o.Kind), Handling: o.Handling, Verdict: VerdictAgree, Severity: SeverityNitpick, Flipped: true, PreExisting: true, Repeat: true}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: recorded as %+v, want %+v", tt.returned, got, want)
		}
		if err := got.check(); err != nil {
			t.Errorf("%s: %v", tt.returned, err)
		}
		if sentence := got.sentence(); sentence != tt.sentence {
			t.Errorf("%s: told as %q, want %q", tt.returned, sentence, tt.sentence)
		}
	}
}

func TestReturnedOutcomeRefusesAMatchWithNoFinding(t *testing.T) {
	_, err := returnedOutcome(map[int]string{1: "f1", 2: "f2"}, worker.Outcome{Finding: 2, SameAs: 7})
	if want := "finding 2 is matched with finding 7, which the review doesn't have"; err == nil || err.Error() != want {
		t.Errorf("returnedOutcome: %v, want %s", err, want)
	}
}

// A finding is fixed in code when a commit fixed it, whatever was done to the
// PR's description too. An outcome in words names no commits, so any fix it
// tells of is in code unless it's in the description.
func TestFixedInCode(t *testing.T) {
	both := inCommits("abc1234")
	both.InDescription = true
	for name, tt := range map[string]struct {
		o    FindingOutcome
		want bool
	}{
		"in a commit":                            {FindingOutcome{Kind: OutcomeFixed, Handling: inCommits("abc1234"), Verdict: VerdictAgree}, true},
		"in the description":                     {FindingOutcome{Kind: OutcomeFixed, Handling: worker.Handling{InDescription: true}, Verdict: VerdictAgree}, false},
		"in a commit and the description":        {FindingOutcome{Kind: OutcomeFixed, Handling: both, Verdict: VerdictAgree}, true},
		"in words: fixed in abc1234":             {readOutcomeWords("fixed in abc1234"), true},
		"in words: fixed in the PR description":  {readOutcomeWords("fixed in the PR description"), false},
		"left for the user, naming a fix in why": {FindingOutcome{Kind: OutcomeLeftForUser, Handling: worker.Handling{Why: "fixed in abc1234"}, Verdict: VerdictAgree}, false},
	} {
		if got := tt.o.fixedInCode(); got != tt.want {
			t.Errorf("%s: fixedInCode = %v, want %v", name, got, tt.want)
		}
	}
}

// What a fix left undone is the user's to decide, as a finding left for them
// is, unless a proposal has it.
func TestOutcomeLeftForUser(t *testing.T) {
	partly := func(left worker.LeftUndone) FindingOutcome {
		h := inCommits("abc1234")
		h.LeftUndone = left
		return FindingOutcome{Kind: OutcomeFixed, Handling: h}
	}
	for name, tt := range map[string]struct {
		o    FindingOutcome
		want bool
	}{
		"left for the user":             {FindingOutcome{Kind: OutcomeLeftForUser}, true},
		"fixed":                         {partly(worker.LeftUndone{}), false},
		"fixed, the rest left for them": {partly(worker.LeftUndone{Why: "also at the fork point, f.go:9"}), true},
		"fixed, the rest a proposal":    {partly(worker.LeftUndone{Proposal: "013-h.md", Why: "its fix is large"}), false},
		"a proposal":                    {FindingOutcome{Kind: OutcomeProposal, Handling: done(OutcomeProposal)}, false},
	} {
		if got := tt.o.leftForUser(); got != tt.want {
			t.Errorf("%s: leftForUser = %v, want %v", name, got, tt.want)
		}
	}
}

// A finding is wholly fixed only when its fields say the fix left nothing undone.
func TestOutcomeWhollyFixed(t *testing.T) {
	fixed := func(left worker.LeftUndone) FindingOutcome {
		h := inCommits("abc1234")
		h.LeftUndone = left
		return FindingOutcome{Kind: OutcomeFixed, Handling: h, Verdict: VerdictAgree}
	}
	for name, tt := range map[string]struct {
		o    FindingOutcome
		want bool
	}{
		"fixed":                         {fixed(worker.LeftUndone{}), true},
		"fixed, the rest left for them": {fixed(worker.LeftUndone{Why: "also at the fork point, f.go:9"}), false},
		"fixed, the rest a proposal":    {fixed(worker.LeftUndone{Proposal: "013-h.md", Why: "its fix is large"}), false},
		"fixed, told in words":          {readOutcomeWords("fixed in abc1234; left for the user: f.go:9"), false},
		"set aside":                     {readOutcomeWords("not a defect: `a.go:1` checks it"), false},
		"left for later":                {FindingOutcome{Kind: OutcomeProposal, Handling: done(OutcomeProposal)}, false},
	} {
		if got := tt.o.whollyFixed(); got != tt.want {
			t.Errorf("%s: whollyFixed = %v, want %v", name, got, tt.want)
		}
	}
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
			o := FindingOutcome{Finding: "f1", Kind: kind, Handling: done(kind), Verdict: tt.verdict, Severity: tt.severity, PreExisting: tt.preExisting}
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
{"id":"a1000003","at":"2026-11-25T10:00:00Z","by":"crew x","outcome":{"finding":"a1000002","kind":"left for the user","why":"w","verdict":"agree","severity":"must fix",`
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
		o := FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, Handling: done(OutcomeLeftForUser), Verdict: v, Severity: v.severities()[0], Flipped: true, PreExisting: true, Repeat: true}
		if err := o.check(); err != nil {
			t.Errorf("%s, keeping every label: %v", v, err)
		}
		if err := o.checkAmong(byID); err != nil {
			t.Errorf("%s, keeping every label its finding carries: %v", v, err)
		}
	}
}

// An outcome told in fields can only be still open from a review before its
// finding's own. One in words reads whichever review it names.
func TestStillOpenOutcomeNamesAnEarlierReview(t *testing.T) {
	byID := map[string]Record{
		"r2": {ID: "r2", Payload: &AutomatedReview{Number: 2}},
		"f1": {ID: "f1", Payload: &Finding{Review: "r2", Severity: SeverityMustFix}},
	}
	for from, want := range map[int]string{
		1: "",
		2: "it's still open from review 2, but its finding, f1, is in review 2, and only one from an earlier review is still open",
		9: "it's still open from review 9, but its finding, f1, is in review 2, and only one from an earlier review is still open",
	} {
		o := FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, Handling: worker.Handling{StillOpenFrom: from}, Verdict: VerdictAgree, Severity: SeverityMustFix}
		got := ""
		if err := o.checkAmong(byID); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("still open from review %d: %q, want %q", from, got, want)
		}
	}
	inWords := FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, Handling: worker.Handling{StillOpenFrom: 2}, Text: "left for the user: still open from review 2"}
	if err := inWords.checkAmong(byID); err != nil {
		t.Errorf("in words, still open from its own review: %v", err)
	}
}

// A finding that's still open from an earlier review is a repeat of one there.
func TestStillOpenOutcomeKeepsTheRepeatLabel(t *testing.T) {
	byID := map[string]Record{
		"r2": {ID: "r2", Payload: &AutomatedReview{Number: 2}},
		"f1": {ID: "f1", Payload: &Finding{Review: "r2", Severity: SeverityMustFix, Repeats: "f0"}},
	}
	o := FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, Handling: worker.Handling{StillOpenFrom: 1}, Verdict: VerdictAgree, Severity: SeverityMustFix}
	want := "it's still open from an earlier review, but doesn't keep the label repeat, which its finding, f1, carries"
	if err := o.checkAmong(byID); err == nil || err.Error() != want {
		t.Errorf("without the label: %v, want %s", err, want)
	}
	o.Repeat = true
	if err := o.checkAmong(byID); err != nil {
		t.Errorf("with the label: %v", err)
	}
	if err := (&FindingOutcome{Finding: "f1", Kind: OutcomeLeftForUser, Handling: o.Handling, Text: "left for the user: still open from review 1"}).checkAmong(byID); err != nil {
		t.Errorf("with no verdict: %v", err)
	}
}

// The author matches a finding only with an earlier one of the same review.
func TestAMatchIsAnEarlierFindingOfTheReview(t *testing.T) {
	byID := map[string]Record{"r2": {ID: "r2", Payload: &AutomatedReview{Number: 2}}}
	for id, f := range map[string]Finding{"f11": {Review: "r1", Number: 1}, "f21": {Review: "r2", Number: 1}, "f22": {Review: "r2", Number: 2}, "f23": {Review: "r2", Number: 3}} {
		byID[id] = Record{ID: id, Payload: &f}
	}
	for sameAs, want := range map[string]string{
		"f21": "",
		"f11": "it says its finding, f22, is one defect with f11, which isn't an earlier finding of the same review",
		"f22": "it says its finding, f22, is one defect with f22, which isn't an earlier finding of the same review",
		"f23": "it says its finding, f22, is one defect with f23, which isn't an earlier finding of the same review",
		"r2":  "it says its finding, f22, is one defect with r2, which isn't an earlier finding of the same review",
	} {
		o := FindingOutcome{Finding: "f22", Kind: OutcomeRecorded, Verdict: VerdictAgree, Severity: SeverityNitpick, SameAs: sameAs}
		got := ""
		if err := o.checkAmong(byID); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("matched with %s: %q, want %q", sameAs, got, want)
		}
	}
}
