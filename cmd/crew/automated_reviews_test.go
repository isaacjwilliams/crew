package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// testReview is an automated review as crew records it: when it ran,
// which reviewers didn't report, and its findings.
type testReview struct {
	at       string
	failed   []string
	findings []testFinding
}

// testFinding is a finding of a testReview: what the review agreed on (its
// severity, title and labels), then the worker's outcome in words and the
// user's decision, each empty when there's none. An outcome told in fields is
// the Finding's own (handled).
type testFinding struct {
	Finding
	outcome, decision string
}

// by is the finding, raised by that reviewer.
func (f testFinding) by(reviewer string) testFinding {
	f.Reviewer = reviewer
	return f
}

// sameAs is the finding, matched by its author with the review's finding of that
// number.
func (f testFinding) sameAs(number int) testFinding {
	f.Outcome.SameAs = fmt.Sprint(number) // review puts the finding's ID in its place
	return f
}

// reviews adds the records of each review, numbered on from first, as crew
// writes them: the review, which read h<n-1>..h<n> of a PR that forked
// at f1, then its findings.
func (rs *testRecords) reviews(t *testing.T, first int, reviews ...testReview) {
	t.Helper()
	for i, r := range reviews {
		n := first + i
		from := fmt.Sprint("h", n-1)
		if n == 1 {
			from = "f1"
		}
		rs.review(t, r.at, AutomatedReview{Number: n, From: from, Fork: "f1", Head: fmt.Sprint("h", n),
			Reviewers: reviewers, Failed: r.failed}, r.findings...)
	}
}

// review adds the records of the review, then each of its findings, with its
// outcome and the user's decision, and returns the IDs of the findings'
// records.
func (rs *testRecords) review(t *testing.T, at string, r AutomatedReview, findings ...testFinding) []string {
	t.Helper()
	r.FindingCount = len(findings)
	review := rs.add(t, at, &r)
	var ids []string
	for k, tf := range findings {
		f := tf.Finding
		o := f.Outcome
		f.Review, f.Number, f.Outcome = review, k+1, FindingOutcome{}
		id := rs.add(t, at, &f)
		ids = append(ids, id)
		if tf.outcome != "" {
			o = readOutcomeWords(tf.outcome)
		}
		if o.Kind != OutcomeOpen {
			o.Finding = id
			if n, err := strconv.Atoi(o.SameAs); err == nil {
				o.SameAs = ids[n-1]
			}
			rs.add(t, at, &o)
		}
		if tf.decision != "" {
			rs.add(t, at, &UserDecided{Finding: id, Decision: tf.decision})
		}
	}
	return ids
}

// raised adds the records of reviews with these findings, numbered from 1, and
// returns the IDs of the findings' records by the findings' names, "1.1" say. The
// Repeats of each finding is such a name.
func (rs *testRecords) raised(t *testing.T, reviews ...[]testFinding) map[string]string {
	t.Helper()
	ids := map[string]string{}
	for i, findings := range reviews {
		findings = slices.Clone(findings)
		for k := range findings {
			findings[k].Repeats = ids[findings[k].Repeats]
		}
		for k, id := range rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: i + 1, Reviewers: reviewers}, findings...) {
			ids[fmt.Sprintf("%d.%d", i+1, k+1)] = id
		}
	}
	return ids
}

// handled is the finding with the outcome of an author that agrees with its
// reviewer: its severity and labels as they are, and what was done in fields.
func handled(f Finding, kind Outcome, h worker.Handling) testFinding {
	verdict := VerdictAgree
	for _, v := range verdicts {
		if slices.Contains(v.severities(), f.Severity) {
			verdict = v
		}
	}
	f.Outcome = FindingOutcome{Kind: kind, Handling: h, Verdict: verdict, Severity: f.Severity,
		Flipped: f.Flipped, PreExisting: f.PreExisting, Repeat: f.Repeats != ""}
	return testFinding{Finding: f}
}

// inCommits is a fix in the commits whose SHAs start with each of short.
func inCommits(short ...string) worker.Handling {
	var h worker.Handling
	for _, sha := range short {
		h.Commits = append(h.Commits, worker.Commit(sha+strings.Repeat("0", 40-len(sha))))
	}
	return h
}

// judge adds the author's outcome for the finding.
func (rs *testRecords) judge(t *testing.T, at, finding string, judged FindingOutcome) {
	t.Helper()
	judged.Finding = finding
	rs.add(t, at, &judged)
}

// recordReviews records the reviews on the task, numbered from 1, and returns
// it.
func recordReviews(t *testing.T, task Task, reviews ...testReview) Task {
	t.Helper()
	var rs testRecords
	rs.reviews(t, 1, reviews...)
	if len(rs) == 0 {
		return task
	}
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	return task
}

// The records of reviews, findings, outcomes and decisions read back the same in
// crew show and in AutomatedReviews: a review recorded again stands in for the
// one it replaces, findings and all; a review whose findings aren't all recorded
// is listed but doesn't count; the outcome and decision made last stand,
// wherever their lines are; and an undone decision leaves none.
func TestReviewRecordsReadBack(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	later := at.Add(time.Minute)
	const commit = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	review := func(id string, n, findings int, replaces string) Record {
		return Record{ID: id, At: at, By: "crew automated-review", Payload: &AutomatedReview{Number: n, From: commit, Fork: commit, Head: commit,
			Reviewers: []string{reviewerClaude}, FindingCount: findings, Replaces: replaces}}
	}
	finding := func(id, review string, n int, severity Severity) Record {
		return Record{ID: id, At: at, By: "crew finding", Payload: &Finding{Review: review, Number: n, Title: id, Severity: severity}}
	}
	outcome := func(id, finding string, made time.Time, text string) Record {
		o := readOutcomeWords(text)
		o.Finding = finding
		return Record{ID: id, At: made, By: "crew outcome", Payload: &o}
	}
	// An empty decision is an undo.
	decided := func(id, finding string, made time.Time, decision string) Record {
		return Record{ID: id, At: made, By: "crew user-decided", Payload: &UserDecided{Finding: finding, Decision: decision, Undone: decision == ""}}
	}
	const reviewLine = "- Review %d, 2026-11-25 10:00: `aaaaaaaaaaaa..aaaaaaaaaaaa` (fork point `aaaaaaaaaaaa`), by claude"
	const reviewFact = "review %d at 2026-11-25 10:00, " + commit + ".." + commit + " (fork point " + commit + "), Claude reported true, clean %v, awaiting the user %d"
	for _, c := range []struct {
		name    string
		records []Record
		shown   []string
		facts   []string
	}{
		{"a review recorded again", []Record{
			review("r1", 1, 2, ""), finding("f1", "r1", 1, SeverityMustFix),
			review("r2", 1, 1, "r1"), finding("f2", "r2", 1, SeverityNitpick),
		}, []string{
			fmt.Sprintf(reviewLine, 1), "  - 1.1 [nitpick] f2: no outcome yet",
		}, []string{
			fmt.Sprintf(reviewFact, 1, true, 0),
			`  1.1 nitpick split false flipped false pre-existing false must or should fix false: "" from "", still open from 0, decided false, set aside false`,
		}},
		{"a review with a finding not recorded yet", []Record{
			review("r1", 1, 1, ""), finding("f1", "r1", 1, SeverityNitpick),
			review("r2", 2, 2, ""), finding("f2", "r2", 1, SeverityMustFix),
		}, []string{
			fmt.Sprintf(reviewLine, 1), "  - 1.1 [nitpick] f1: no outcome yet",
			fmt.Sprintf(reviewLine, 2), "  - 2.1 [must fix] f2: no outcome yet", "  - 1 of its 2 findings not recorded yet",
		}, []string{
			fmt.Sprintf(reviewFact, 1, true, 0),
			`  1.1 nitpick split false flipped false pre-existing false must or should fix false: "" from "", still open from 0, decided false, set aside false`,
		}},
		{"an outcome and a decision made last, recorded first", []Record{
			review("r1", 1, 1, ""), finding("f1", "r1", 1, SeverityDisputed),
			outcome("o1", "f1", later, "left for the user: its fix would cross criterion 2"), outcome("o2", "f1", at, "fixed in abc1234"),
			decided("d1", "f1", later, "take it"), decided("d2", "f1", at, "no change"),
		}, []string{
			fmt.Sprintf(reviewLine, 1), "  - 1.1 [disputed] f1: left for the user: its fix would cross criterion 2", "    - the user decided: take it",
		}, []string{
			fmt.Sprintf(reviewFact, 1, true, 0),
			`  1.1 disputed split false flipped false pre-existing false must or should fix false: "left for the user" from "left for the user: its fix would cross criterion 2", still open from 0, decided true, set aside true`,
		}},
		{"a decision undone", []Record{
			review("r1", 1, 1, ""), finding("f1", "r1", 1, SeverityDisputed),
			outcome("o1", "f1", at, "left for the user"),
			decided("d1", "f1", at, "take it"), decided("d2", "f1", later, ""),
		}, []string{
			fmt.Sprintf(reviewLine, 1), "  - 1.1 [disputed] f1: left for the user",
		}, []string{
			fmt.Sprintf(reviewFact, 1, true, 1),
			`  1.1 disputed split false flipped false pre-existing false must or should fix false: "left for the user" from "left for the user", still open from 0, decided false, set aside true`,
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			task := learnTask(t, "# A\n\n## Automated reviews\n\n## Log\n")
			if err := task.AddRecords(c.records...); err != nil {
				t.Fatal(err)
			}
			want := "# A\n\n## Automated reviews\nRecorded through crew:\n" + strings.Join(c.shown, "\n") + "\n\n## Log\n"
			if got, err := taskWithRecords(task.Path); err != nil || got != want {
				t.Errorf("crew show lists\n%s\nwant\n%s", got, want)
			}
			reviews, err := task.AutomatedReviews()
			if err != nil {
				t.Fatal(err)
			}
			if got := reviewFacts(reviews); !slices.Equal(got, c.facts) {
				t.Errorf("AutomatedReviews reads\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.facts, "\n"))
			}
		})
	}
}

// reviewFacts is each review, then each of its findings, as a line of the facts
// crew decides from.
func reviewFacts(reviews []AutomatedReview) []string {
	var lines []string
	for _, r := range reviews {
		lines = append(lines, fmt.Sprintf("review %d at %s, %s..%s (fork point %s), Claude reported %v, clean %v, awaiting the user %d",
			r.Number, r.At.Local().Format(logTime), r.From, r.Head, r.Fork, r.ClaudeReported(), r.Clean(), r.AwaitingUser()))
		for _, f := range r.Findings {
			lines = append(lines, fmt.Sprintf("  %d.%d %s split %v flipped %v pre-existing %v must or should fix %v: %q from %q, still open from %d, decided %v, set aside %v",
				r.Number, f.Number, f.Severity, f.Split, f.Flipped, f.PreExisting, f.mustOrShouldFix(), f.Outcome.Kind, f.Outcome.Text, f.Outcome.StillOpenFrom, f.Decided, f.SetAside()))
		}
	}
	return lines
}

// recordedOf reads the task's reviews from its records.
func recordedOf(t *testing.T, task Task) []AutomatedReview {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	return recordedReviews(records)
}

// decidedReviews are reviewedReviews once the user decided two of the findings
// review 3 left for them, and a fifth review, of the whole PR, repeated two of
// them: the repeat of the one the user decided is decided too.
func decidedReviews() []testReview {
	reviews := slices.Clone(reviewedReviews)
	decided := slices.Clone(reviews[2].findings)
	decided[0].decision, decided[1].decision = "no change", "take it, fixed in fed4321"
	reviews[2].findings = decided
	return append(reviews, testReview{"2026-11-12 09:00", nil, []testFinding{
		{Finding{Severity: SeverityDisputed, Title: "g"}, "left for the user: still open from review 3", "no change"},
		{Finding{Severity: SeverityMustFix, Title: "i"}, "left for the user: still open from review 3", ""},
	}})
}

// reviewRecordFor is the record of review n, with two findings;
// findingRecordFor that of its finding n.
func reviewRecordFor(id string, n int) Record {
	return Record{ID: id, By: "crew automated-review", Payload: &AutomatedReview{Number: n, Reviewers: []string{"claude"}, FindingCount: 2}}
}

func findingRecordFor(id, review string, n int) Record {
	return Record{ID: id, By: "crew finding", Payload: &Finding{Review: review, Number: n, Title: id, Severity: SeverityNitpick}}
}

// Reviews and their findings read back in the order of their numbers, in
// whatever order they were recorded: crew migrate records a review from the
// text after the ones recorded since.
func TestReviewRecordsInNumberOrder(t *testing.T) {
	var got []string
	for _, r := range reviewRecords([]Record{reviewRecordFor("r2", 2), findingRecordFor("f22", "r2", 2), findingRecordFor("f21", "r2", 1), reviewRecordFor("r1", 1), findingRecordFor("f12", "r1", 2), findingRecordFor("f11", "r1", 1)}) {
		for _, f := range r.findings {
			got = append(got, fmt.Sprintf("%d.%d", r.AutomatedReview().Number, f.Finding().Number))
		}
	}
	if want := []string{"1.1", "1.2", "2.1", "2.2"}; !slices.Equal(got, want) {
		t.Errorf("findings read back as %q, want %q", got, want)
	}
}

// A fix at must fix or should fix, whatever its labels, leaves the review
// unclean; a fix at any other severity leaves it clean.
func TestCleanReadsTheSeverityHeld(t *testing.T) {
	for _, c := range []struct {
		f     Finding
		clean bool
	}{
		{Finding{Severity: SeverityMustFix}, false},
		{Finding{Severity: SeverityShouldFix}, false},
		{Finding{Severity: SeverityShouldFix, PreExisting: true}, false},
		{Finding{Severity: SeverityMustFix, Split: true}, false},
		{Finding{Severity: SeverityShouldFix, Flipped: true}, false},
		{Finding{Severity: SeverityNitpick}, true},
		{Finding{Severity: SeverityNitpick, Split: true}, true},
		{Finding{Severity: SeverityFixLater}, true},
	} {
		c.f.Outcome.Kind, c.f.Outcome.Text = OutcomeFixed, "fixed in abc1234"
		r := AutomatedReview{FindingCount: 1, Findings: []Finding{c.f}}
		if r.Clean() != c.clean {
			t.Errorf("a fix at %q: Clean = %v, want %v", c.f.agreed(), r.Clean(), c.clean)
		}
	}
}

// A must fix the author lowered to a nitpick, or disputes, counts as the author
// holds it: its fix leaves the review clean, and a disputed one is set aside.
func TestReviewCountsTheAuthorsSeverity(t *testing.T) {
	for _, c := range []struct {
		name            string
		judged          FindingOutcome
		clean, setAside bool
	}{
		{"no verdict", readOutcomeWords("fixed in abc1234"), false, false},
		{"agreed at must fix", FindingOutcome{Kind: OutcomeFixed, Handling: inCommits("abc1234"), Verdict: VerdictAgree, Severity: SeverityMustFix}, false, false},
		{"lowered to nitpick", FindingOutcome{Kind: OutcomeFixed, Handling: inCommits("abc1234"), Verdict: VerdictAgree, Severity: SeverityNitpick}, true, false},
		{"disputed", FindingOutcome{Kind: OutcomeLeftForUser, Verdict: VerdictDisagree, Severity: SeverityDisputed}, true, true},
	} {
		var rs testRecords
		ids := rs.review(t, "2026-12-01 10:00", AutomatedReview{Number: 1, Reviewers: []string{reviewerClaude}}, testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "a"}})
		rs.judge(t, "2026-12-01 11:00", ids[0], c.judged)
		r := recordedReviews(rs)[0]
		if r.Clean() != c.clean || r.Findings[0].SetAside() != c.setAside || r.Findings[0].ReviewerSeverity != SeverityMustFix {
			t.Errorf("%s: Clean %v, SetAside %v, the reviewer's severity %s; want %v, %v, must fix",
				c.name, r.Clean(), r.Findings[0].SetAside(), r.Findings[0].ReviewerSeverity, c.clean, c.setAside)
		}
	}
}

// Only a verdict changes a finding's labels: it keeps those the author kept,
// and settles a split.
func TestJudgedKeepsTheLabelsItsAuthorKept(t *testing.T) {
	raised := Finding{Severity: SeverityMustFix, Split: true, Flipped: true, PreExisting: true, Repeats: "f0"}
	for _, c := range []struct {
		name    string
		outcome FindingOutcome
		want    Finding
	}{
		{"no verdict", FindingOutcome{}, raised},
		{"every label kept", FindingOutcome{Verdict: VerdictAgree, Severity: SeverityMustFix, Flipped: true, PreExisting: true, Repeat: true},
			Finding{Flipped: true, PreExisting: true, Repeats: "f0"}},
		{"none kept", FindingOutcome{Verdict: VerdictAgree, Severity: SeverityMustFix}, Finding{}},
	} {
		got := recordedFinding{Record: Record{Payload: &raised}, outcome: &Record{Payload: &c.outcome}}.judged()
		if got.Split != c.want.Split || got.Flipped != c.want.Flipped || got.PreExisting != c.want.PreExisting || got.Repeats != c.want.Repeats {
			t.Errorf("%s: split %v, flipped %v, pre-existing %v, repeats %q; want %v, %v, %v, %q", c.name,
				got.Split, got.Flipped, got.PreExisting, got.Repeats, c.want.Split, c.want.Flipped, c.want.PreExisting, c.want.Repeats)
		}
	}
}

// Findings the author matched are read as one, the first, however many there are
// and whoever raised them. The review's other findings stay as they are.
func TestMatchedFindingsAreReadAsOne(t *testing.T) {
	raised := func(reviewer, title string) testFinding { return fixed(SeverityMustFix, title).by(reviewer) }
	var rs testRecords
	rs.review(t, "2026-12-01 10:00", AutomatedReview{Number: 1, Reviewers: reviewers},
		raised(claude, "a leak"), raised(claude, "a race"), raised(claude, "the same leak").sameAs(1),
		raised(codex, "that leak too").sameAs(3), raised(codex, "a typo"))
	var got []string
	for _, f := range recordedReviews(rs)[0].Findings {
		var titles []string
		for _, one := range f.ofDefect() {
			titles = append(titles, one.Title)
		}
		got = append(got, strings.Join(titles, " = "))
	}
	if want := []string{"a leak = the same leak = that leak too", "a race", "a typo"}; !slices.Equal(got, want) {
		t.Errorf("the review's findings are %q, want %q", got, want)
	}
}

// A label the author kept on any of the findings it matched counts for the defect,
// and so do the user's decision and its being still open from an earlier review.
func TestAMatchedDefectTakesInEachOfItsFindings(t *testing.T) {
	plain := handled(Finding{Severity: SeverityMustFix, Title: "a leak"}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"})
	with := func(change func(*testFinding)) testFinding {
		f := plain
		change(&f)
		return f
	}
	for name, c := range map[string]struct {
		marked testFinding
		counts func(AutomatedReview) bool // for the one defect of the review
	}{
		"flipped": {with(func(f *testFinding) { f.Flipped, f.Outcome.Flipped = true, true }),
			func(r AutomatedReview) bool { return r.Findings[0].Flipped }},
		"pre-existing": {with(func(f *testFinding) { f.PreExisting, f.Outcome.PreExisting = true, true }),
			func(r AutomatedReview) bool { return r.Findings[0].PreExisting }},
		"still open": {with(func(f *testFinding) { f.Outcome.Handling = worker.Handling{StillOpenFrom: 1} }),
			func(r AutomatedReview) bool { return r.Findings[0].StillOpen() }},
		"decided": {with(func(f *testFinding) { f.decision = "leave it" }),
			func(r AutomatedReview) bool { return r.AwaitingUser() == 0 }},
	} {
		for on, tt := range map[string]struct {
			first, second testFinding
			want          bool
		}{
			"neither":    {plain, plain, false},
			"the first":  {c.marked, plain, true},
			"the second": {plain, c.marked, true},
			"both":       {c.marked, c.marked, true},
		} {
			var rs testRecords
			rs.review(t, "2026-12-01 10:00", AutomatedReview{Number: 2, Reviewers: reviewers}, tt.first, tt.second.sameAs(1))
			if got := c.counts(recordedReviews(rs)[0]); got != tt.want {
				t.Errorf("%s on %s: it counts for the defect: %v, want %v", name, on, got, tt.want)
			}
		}
	}
}

// A defect that was fixed isn't still open, whatever the outcome of a finding
// matched with it says.
func TestAFixedDefectIsntStillOpen(t *testing.T) {
	var rs testRecords
	rs.review(t, "2026-12-01 10:00", AutomatedReview{Number: 2, Reviewers: reviewers}, fixed(SeverityMustFix, "a leak"),
		handled(Finding{Severity: SeverityMustFix, Title: "the same leak"}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}).sameAs(1))
	if f := recordedReviews(rs)[0].Findings[0]; f.StillOpen() {
		t.Errorf("the defect fixed is still open from review %d", f.Outcome.StillOpenFrom)
	}
}

// A must fix or should fix fixed in tests alone, or in the PR's description, leaves
// the review clean. One such finding with any other fix doesn't.
func TestFixesInTestsOrTheDescriptionLeaveAReviewClean(t *testing.T) {
	inTestsAndDescription := inTests("abc1234")
	inTestsAndDescription.InDescription = true
	mustFix := func(h worker.Handling) testFinding {
		return handled(Finding{Severity: SeverityMustFix}, OutcomeFixed, h)
	}
	shouldFix := func(h worker.Handling) testFinding {
		return handled(Finding{Severity: SeverityShouldFix}, OutcomeFixed, h)
	}
	for name, c := range map[string]struct {
		findings []testFinding
		failed   []string
		clean    bool
	}{
		"a must fix in tests":                          {[]testFinding{mustFix(inTests("abc1234"))}, nil, true},
		"a should fix in tests":                        {[]testFinding{shouldFix(inTests("abc1234"))}, nil, true},
		"a must fix in the description":                {[]testFinding{mustFix(inDescription)}, nil, true},
		"a should fix in the description":              {[]testFinding{shouldFix(inDescription)}, nil, true},
		"in tests and the description":                 {[]testFinding{mustFix(inTestsAndDescription)}, nil, true},
		"in tests and code":                            {[]testFinding{mustFix(inCommits("abc1234", "def5678"))}, nil, false},
		"one in tests, one in the description":         {[]testFinding{mustFix(inTests("abc1234")), shouldFix(inDescription)}, nil, true},
		"one in tests, one in code":                    {[]testFinding{mustFix(inTests("abc1234")), shouldFix(inCommits("def5678"))}, nil, false},
		"in tests, but the Claude reviewer failed":     {[]testFinding{mustFix(inTests("abc1234"))}, []string{reviewerClaude}, false},
		"in tests, and only Codex failed to report it": {[]testFinding{mustFix(inTests("abc1234"))}, []string{reviewerCodex}, true},
	} {
		r := AutomatedReview{Reviewers: reviewers, Failed: c.failed}
		for _, f := range c.findings {
			r.Findings = append(r.Findings, f.Finding)
		}
		if got := r.Clean(); got != c.clean {
			t.Errorf("%s: Clean = %v, want %v", name, got, c.clean)
		}
	}
}

// What a fix left for the user waits on them until they decide it.
func TestAwaitingUserCountsWhatAFixLeft(t *testing.T) {
	h := inCommits("abc1234")
	h.LeftUndone.Why = "also at the fork point, f.go:9"
	f := handled(Finding{Severity: SeverityMustFix}, OutcomeFixed, h).Finding
	decided := f
	decided.Decided = true
	if got := (AutomatedReview{Findings: []Finding{f, decided}}).AwaitingUser(); got != 1 {
		t.Errorf("one undecided and one decided: AwaitingUser = %d, want 1", got)
	}
}

// An outcome's kind is its first words, a repeat's names the review it's still
// open from, and a fix to the PR's description says so.
func TestReadOutcomeWords(t *testing.T) {
	for text, want := range map[string]FindingOutcome{
		"left for the user: still open from review 2":        {Kind: OutcomeLeftForUser, Handling: worker.Handling{StillOpenFrom: 2}},
		"left for the user: pre-existing, proposal 013-h.md": {Kind: OutcomeLeftForUser},
		"fixed in abc1234":                      {Kind: OutcomeFixed},
		"fixed in the PR description":           {Kind: OutcomeFixed, Handling: worker.Handling{InDescription: true}},
		"acted on at nitpick: fixed in abc1234": {Kind: OutcomeOther},
		"":                                      {Kind: OutcomeOpen},
	} {
		want.Text = text
		if got := readOutcomeWords(text); !reflect.DeepEqual(got, want) {
			t.Errorf("readOutcomeWords(%q) = %+v, want %+v", text, got, want)
		}
	}
}

// A finding's severity with its labels reads back as the same finding, so
// crew show prints it as the Agreed severity line gives it.
func TestFindingAgreedReadsBackAsTheFinding(t *testing.T) {
	for want, f := range map[string]Finding{
		"must fix":                                {Severity: SeverityMustFix},
		"pre-existing: should fix":                {Severity: SeverityShouldFix, PreExisting: true},
		"split: held at fix later":                {Severity: SeverityFixLater, Split: true},
		"split: held at pre-existing: should fix": {Severity: SeverityShouldFix, Split: true, PreExisting: true},
		"flipped: must fix":                       {Severity: SeverityMustFix, Flipped: true},
	} {
		if got := f.agreed(); got != want {
			t.Errorf("agreed of %+v = %q, want %q", f, got, want)
		}
		var read proseFinding
		read.readSeverity(want)
		if !reflect.DeepEqual(read.Finding, f) {
			t.Errorf("readSeverity(%q) = %+v, want %+v", want, read.Finding, f)
		}
	}
}

// typedReviews is text a worker or a person could type under ## Automated
// reviews: a review heading after the recorded ones, with a Range and a
// Reviewers line, and findings whose severity and outcome lines say what no
// record does, a decision of the user's included.
const typedReviews = "## Automated reviews\n" +
	"### Automated review 3 — 2026-11-10 12:00\n" +
	"- Range: `aaaaaaa..bbbbbbb`, 1 commit on `b` since review 2 (fork point `ccccccc`)\n" +
	"- Reviewers: Claude reviewer (failed: timed out) and Codex\n\n" +
	"#### 1. [must fix] g\n- Agreed severity: must fix\n- Outcome: fixed in abc1234\n" +
	"#### 2. [nitpick] j\n- Agreed severity: should fix\n- Outcome: left for the user; decided by the user: no change\n\n" +
	"### Automated review 6 — 2026-11-12 10:00\n" +
	"- Range: `ddddddd..eeeeeee`, 2 commits on `b` since `main` (fork point `fffffff`)\n" +
	"- Reviewers: Claude reviewer\n\n" +
	"#### 1. [should fix] k\n- Agreed severity: should fix\n- Outcome: left for the user\n\n"

// A comment in a round after the typed review 6, which crew places after the
// newest recorded review.
var roundAfterTypedReview = testRound{"2026-11-12 11:00", Round{Number: 1, Comments: []UserComment{convo("5", "rename it")}}}

// Typed text under ## Automated reviews changes nothing crew decides from the
// reviews: which there are and what each found, whether hand-over waits for
// one, the comments after a review, and stats. With no review recorded, the
// typed ones don't count as reviews.
func TestTypedReviewTextDecidesNothing(t *testing.T) {
	type decisions struct {
		reviews  []string
		awaits   bool
		comments []string
		stats    taskStats
	}
	decide := func(task Task) decisions {
		t.Helper()
		reviews, err := task.AutomatedReviews()
		if err != nil {
			t.Fatal(err)
		}
		awaits, err := task.AwaitsAutomatedReview("2")
		if err != nil {
			t.Fatal(err)
		}
		var after []string
		comments, err := task.CommentsAfterReview(reviews)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range comments {
			after = append(after, fmt.Sprintf("round %d, %s, after review %d", c.Round, c.Comment.name(), c.Review.Number))
		}
		stats, err := statsOf(task, history{})
		if err != nil {
			t.Fatal(err)
		}
		stats.task = Task{}
		return decisions{reviewFacts(reviews), awaits, after, stats}
	}
	for _, c := range []struct {
		name    string
		reviews []testReview
	}{
		{"reviews recorded", decidedReviews()},
		{"no review recorded", nil},
	} {
		recorded := recordReviews(t, recordRounds(t, learnTask(t, "---\npr: u\n---\n## Log\n"), roundAfterTypedReview), c.reviews...)
		typed := recordReviews(t, recordRounds(t, learnTask(t, "---\npr: u\n---\n"+typedReviews+"## Log\n"), roundAfterTypedReview), c.reviews...)
		if want, got := decide(recorded), decide(typed); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: with the typed text, crew decides\n%+v\nwant, as without it,\n%+v", c.name, got, want)
		}
	}
}

// A worker step's result takes the words crew records, and no others: the
// enums in worker/results.go copy crew's lists, which package worker can't
// import.
func TestWorkerSchemasTakeCrewsWords(t *testing.T) {
	// The author may give a finding any severity that goes with one of the verdicts.
	var authorSeverities []Severity
	for _, v := range verdicts {
		authorSeverities = append(authorSeverities, v.severities()...)
	}
	// The kinds that fit some severity of the author's: neither withdrawn nor not
	// a defect.
	var authorKinds []Outcome
	for _, kind := range outcomes {
		if slices.ContainsFunc(authorSeverities, func(s Severity) bool {
			return slices.Contains((&FindingOutcome{Severity: s}).fitting(), kind)
		}) {
			authorKinds = append(authorKinds, kind)
		}
	}
	for _, tt := range []struct {
		name   string
		schema []byte
		want   map[string]string // a field's path → its words
	}{
		{"the Claude reviewer's Report", worker.Schema[worker.Report](), map[string]string{
			"/result/findings/*/severity": orList(heldSeverities),
		}},
		{"CodexReport", worker.CodexSchema(), map[string]string{
			"/findings/*/severity": orList(heldSeverities),
		}},
		{"ReviewAddressed", worker.Schema[worker.ReviewAddressed](), map[string]string{
			"/result/outcomes/*/verdict":          orList(verdicts),
			"/result/outcomes/*/severity":         orList(authorSeverities),
			"/result/outcomes/*/kind":             orList(authorKinds),
			"/result/outcomes/*/approach/decided": orList(approaches),
		}},
	} {
		var schema schemaWords
		if err := json.Unmarshal(tt.schema, &schema); err != nil {
			t.Fatal(err)
		}
		if got := schema.byPath(""); !maps.Equal(got, tt.want) {
			t.Errorf("%s's schema takes\n%q\nwant crew's words,\n%q", tt.name, got, tt.want)
		}
	}
}

// schemaWords is as much of a JSON Schema as says which words its fields take.
type schemaWords struct {
	Enum       []string
	Items      *schemaWords
	Properties map[string]schemaWords
}

// byPath is the words of each field with an enum in s, which is at path.
func (s schemaWords) byPath(path string) map[string]string {
	words := map[string]string{}
	if s.Enum != nil {
		words[path] = orList(s.Enum)
	}
	if s.Items != nil {
		maps.Copy(words, s.Items.byPath(path+"/*"))
	}
	for name, field := range s.Properties {
		maps.Copy(words, field.byPath(path+"/"+name))
	}
	return words
}

// A finding that repeats two defects shows they're one, whose findings go oldest
// first.
func TestADefectsFindingsGoOldestFirst(t *testing.T) {
	repeats := func(name string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Title: "again", Repeats: name}, OutcomeFixed, inCommits("abc1234"))
	}
	var rs testRecords
	rs.raised(t,
		[]testFinding{fixed(SeverityMustFix, "a leak")},
		[]testFinding{fixed(SeverityMustFix, "a race")},
		[]testFinding{repeats("1.1")},
		[]testFinding{repeats("1.1"), repeats("2.1").sameAs(1)})

	var got []string
	for _, history := range defectHistories(reviewRecords(rs)) {
		for _, f := range history.findings() {
			got = append(got, f.name())
		}
		got = append(got, "end")
	}
	if want := []string{"1.1", "2.1", "3.1", "4.1", "4.2", "end"}; !slices.Equal(got, want) {
		t.Errorf("the findings of each defect are %q, want %q", got, want)
	}
}

// A defect is open from the last review to raise it, while one of the findings that
// review raised of it is left for the user and undecided.
func TestADefectIsOpenFromTheLastReviewThatLeftIt(t *testing.T) {
	fix := func(repeats string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Title: "a leak", Repeats: repeats}, OutcomeFixed, inCommits("abc1234"))
	}
	left := func(repeats string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Title: "a leak", Repeats: repeats}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"})
	}
	decided := left("")
	decided.decision = "take the fix"
	for name, c := range map[string]struct {
		reviews [][]testFinding // 1.1's defect is the one asked about
		want    int
	}{
		"left":                            {[][]testFinding{{left("")}}, 1},
		"left, then decided":              {[][]testFinding{{decided}}, 0},
		"left, then fixed":                {[][]testFinding{{left("")}, {fix("1.1")}}, 0},
		"fixed, then left":                {[][]testFinding{{fix("")}, {left("1.1")}}, 2},
		"fixed, with some left undone":    {[][]testFinding{{partlyFixed("")}}, 0},
		"repeated twice, the second left": {[][]testFinding{{left("")}, {fix("1.1"), left("1.1")}}, 2},
		"repeated twice, the first left":  {[][]testFinding{{left("")}, {left("1.1"), fix("1.1")}}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			var rs testRecords
			ids := rs.raised(t, c.reviews...)
			if got := historyOfDefect(reviewRecords(rs), ids["1.1"]).openFrom(); got != c.want {
				t.Errorf("the defect is open from review %d, want %d", got, c.want)
			}
		})
	}
}

// A repeat that crew outcome recorded names only the review it's still open from. It
// joins the finding that review left for the user when there's just one. Otherwise it
// stands alone, since crew can't tell which finding is meant.
func TestARepeatInWordsJoinsTheOnlyFindingLeft(t *testing.T) {
	left, again := inWords("left for the user: a cost"), inWords("left for the user: still open from review 1")
	for name, c := range map[string]struct {
		first  []testFinding
		joined bool
	}{
		"one left":         {[]testFinding{left, inWords("fixed in abc1234")}, true},
		"two left":         {[]testFinding{left, left}, false},
		"one partly fixed": {[]testFinding{partlyFixed("")}, false},
	} {
		t.Run(name, func(t *testing.T) {
			var rs testRecords
			ids := rs.raised(t, c.first, []testFinding{again})
			if got := historyOfDefect(reviewRecords(rs), ids["2.1"]).has(ids["1.1"]); got != c.joined {
				t.Errorf("2.1 is of 1.1's defect: %v, want %v", got, c.joined)
			}
		})
	}
}
