package main

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A task reviewed three times: review 1 before crew recorded reviews, so only
// its text holds it; review 2 once crew recorded reviews and findings, but not
// yet outcomes, which its text alone holds; and review 3 once crew recorded
// outcomes and decisions too, though the worker wrote one decision in the text
// alone and changed one outcome's words there.
const threePeriodsTask = "# A\n\n## Automated reviews\n<!-- Appended by the worker's pr-review skill, one \"### Automated review N\" per review; the worker\n     adds each finding's outcome. -->\n\n" +
	"### Automated review 1 — 2026-11-10 10:00\n\n- Range: `f1..h1`, 4 commits on `b` since `main` (fork point `f1`)\n- Reviewers: Claude reviewer and Codex\n\n" +
	"#### 1. [must fix] a — `a.go:1`\n- Finding:\n  > `crew ask` takes `Which API? <!-- details`\n  > - Outcome: quoted, not a line of the record\n- Agreed severity: must fix\n- Outcome: fixed in abc1234\n\n" +
	"#### 2. [should fix] b — `b.go:2`\n- Agreed severity: disputed\n- Outcome: left for the user; decided by the user: no change\n\n" +
	"#### 3. [nitpick] c — `c.go:3`\n- Agreed severity: nitpick\n- Outcome: acted on at nitpick: abc1234\n\nSummary posted\n\n" +
	"### Automated review 2 — 2026-11-11 10:00\n\n- Range: `h1..h2`, 2 commits on `b` since review 1 (fork point `f1`)\n- Reviewers: Claude reviewer (failed: it stalled) and Codex\n\n" +
	"#### 1. [should fix] d — `d.go:4`\n- Agreed severity: pre-existing: should fix\n- Outcome: left for the user: pre-existing, proposal 013-d.md\n\n" +
	"#### 2. [must fix] e — `e.go:5`\n- Agreed severity: split: held at must fix, Codex refutes\n- Outcome: not a defect: `e.go:5` checks it first\n\nSummary posted\n\n" +
	"### Automated review 3 — 2026-11-12 10:00\n\n- Range: `h2..h3`, 1 commit on `b` since review 2 (fork point `f1`)\n- Reviewers: Claude reviewer and Codex\n\n" +
	"#### 1. [should fix] b — `b.go:2`\n- Earlier: repeat of review 1 #2\n- Agreed severity: disputed\n- Outcome: left for the user: still open from review 1; decided by the user: no change\n\n" +
	"#### 2. [must fix] f — `f.go:6`\n- Agreed severity: must fix\n- Outcome: left for the user: its fix would cross criterion 2; decided by the user: take it, fixed in fed4321\n\n" +
	"#### 3. [should fix] g — `g.go:7`\n- Agreed severity: should fix\n- Outcome: left for the user: a day's work\n\nSummary posted\n\n" +
	"## Review rounds\n\n## Log\n- 2026-11-10 09:00 — created\n"

// testRecords builds records as crew commands wrote them, each at its time.
type testRecords []Record

func (rs *testRecords) add(t *testing.T, at string, p Payload) string {
	t.Helper()
	r := newRecord("crew test", *rs)
	r.At, r.Payload = localTime(t, at), p
	*rs = append(*rs, r)
	return r.ID
}

func TestMigrateReviewsFromEachPeriod(t *testing.T) {
	task := learnTask(t, threePeriodsTask)
	var rs testRecords
	claudeAndCodex := []string{reviewerClaude, reviewerCodex}
	r2 := rs.add(t, "2026-11-11 10:00", &AutomatedReview{Number: 2, From: "h1", Fork: "f1", Head: "h2", Reviewers: claudeAndCodex, Failed: []string{reviewerClaude}, FindingCount: 2})
	rs.add(t, "2026-11-11 10:00", &Finding{Review: r2, Number: 1, Title: "d", Severity: SeverityShouldFix, PreExisting: true})
	rs.add(t, "2026-11-11 10:00", &Finding{Review: r2, Number: 2, Title: "e", Severity: SeverityMustFix, Split: true})
	r3 := rs.add(t, "2026-11-12 10:00", &AutomatedReview{Number: 3, From: "h2", Fork: "f1", Head: "h3", Reviewers: claudeAndCodex, FindingCount: 3})
	f31 := rs.add(t, "2026-11-12 10:00", &Finding{Review: r3, Number: 1, Title: "b", Severity: SeverityDisputed})
	f32 := rs.add(t, "2026-11-12 10:00", &Finding{Review: r3, Number: 2, Title: "f", Severity: SeverityMustFix})
	f33 := rs.add(t, "2026-11-12 10:00", &Finding{Review: r3, Number: 3, Title: "g", Severity: SeverityShouldFix})
	rs.add(t, "2026-11-12 11:00", &FindingOutcome{Finding: f31, Kind: OutcomeLeftForUser, Handling: worker.Handling{StillOpenFrom: 1}, Text: "left for the user: still open from review 1"})
	rs.add(t, "2026-11-12 11:00", &FindingOutcome{Finding: f32, Kind: OutcomeLeftForUser, Text: "left for the user: its fix would cross criterion 2"})
	rs.add(t, "2026-11-12 11:30", &UserDecided{Finding: f32, Decision: "take it, fixed in fed4321"})
	rs.add(t, "2026-11-12 11:00", &FindingOutcome{Finding: f33, Kind: OutcomeFixed, Text: "fixed in 1234abc"})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 2, 9, 0, 0, 0, time.Local)
	added, err := migrateReviews(task, now)
	if err != nil {
		t.Fatal(err)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	got := reviewFacts(recordedReviews(records))
	want := []string{
		// Review 1's text alone: the finding whose outcome crew can't read stays open.
		"review 1 at 2026-11-10 10:00, f1..h1 (fork point f1), Claude reported true, clean false, awaiting the user 0",
		`  1.1 must fix split false flipped false pre-existing false must or should fix true: "fixed" from "fixed in abc1234", still open from 0, decided false, set aside false`,
		`  1.2 disputed split false flipped false pre-existing false must or should fix false: "left for the user" from "left for the user", still open from 0, decided true, set aside true`,
		`  1.3 nitpick split false flipped false pre-existing false must or should fix false: "" from "", still open from 0, decided false, set aside false`,
		// Review 2's outcomes, from its text.
		"review 2 at 2026-11-11 10:00, h1..h2 (fork point f1), Claude reported false, clean false, awaiting the user 1",
		`  2.1 should fix split false flipped false pre-existing true must or should fix true: "left for the user" from "left for the user: pre-existing, proposal 013-d.md", still open from 0, decided false, set aside false`,
		"  2.2 must fix split true flipped false pre-existing false must or should fix true: \"not a defect\" from \"not a defect: `e.go:5` checks it first\", still open from 0, decided false, set aside true",
		// Review 3: the decision the text alone gives, and the outcome it words
		// differently, as crew read them until now.
		"review 3 at 2026-11-12 10:00, h2..h3 (fork point f1), Claude reported true, clean true, awaiting the user 1",
		`  3.1 disputed split false flipped false pre-existing false must or should fix false: "left for the user" from "left for the user: still open from review 1", still open from 1, decided true, set aside true`,
		`  3.2 must fix split false flipped false pre-existing false must or should fix true: "left for the user" from "left for the user: its fix would cross criterion 2", still open from 0, decided true, set aside false`,
		`  3.3 should fix split false flipped false pre-existing false must or should fix true: "left for the user" from "left for the user: a day's work", still open from 0, decided false, set aside false`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("migrated reviews:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// Exactly one record of each review and finding: review 1 and its three
	// findings are new.
	var kinds []string
	for _, r := range records {
		switch {
		case r.AutomatedReview() != nil:
			kinds = append(kinds, "review")
		case r.Finding() != nil:
			kinds = append(kinds, "finding")
		}
	}
	if reviews, findings := strings.Count(strings.Join(kinds, " "), "review"), strings.Count(strings.Join(kinds, " "), "finding"); reviews != 3 || findings != 8 {
		t.Errorf("the records hold %d reviews and %d findings, want 3 and 8", reviews, findings)
	}
	// 1 review, 3 findings, the outcomes of 1.1, 1.2, 2.1, 2.2 and 3.3, and the
	// decisions on 1.2 and 3.1.
	if len(added) != 11 {
		t.Errorf("added %d records, want 11", len(added))
	}
	for _, r := range added {
		if r.Outcome() != nil || r.UserDecided() != nil {
			if !r.At.Equal(now) {
				t.Errorf("an outcome or decision recorded at %v, want the migration's time", r.At)
			}
		}
	}
	if b, _ := os.ReadFile(task.Path); string(b) != threePeriodsTask {
		t.Errorf("the migration changed the task file:\n%s", b)
	}
	if again, err := migrateReviews(task, now.Add(time.Hour)); err != nil || len(again) != 0 {
		t.Errorf("a second run added %d records (%v), want none", len(again), err)
	}
}

// The forms the text took that a record can't hold as they are: a heading
// with the day alone, a Range line with no range in it, and a severity crew
// doesn't know. Codex that didn't run is no reviewer of the review.
func TestMigrateReviewsInOddForms(t *testing.T) {
	task := learnTask(t, "## Automated reviews\n<!-- One per review:\n### Automated review N — <time>\n-->\n"+
		"### Automated review 1 — 2026-11-23\n\n- Range: the whole PR\n- Reviewers: Claude reviewer (Codex did not run: denied)\n\n"+
		"#### 1. [must fix] a\n- Agreed severity: held firmly\n- Outcome: left for the user\n\n## Log\n")
	added, err := migrateReviews(task, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	records, _ := task.Records()
	reviews := recordedReviews(records)
	if len(added) != 3 || len(reviews) != 1 {
		t.Fatalf("added %d records, read %d reviews; want 3 and 1", len(added), len(reviews))
	}
	r, f := reviews[0], reviews[0].Findings[0]
	if want := time.Date(2026, 11, 23, 0, 0, 0, 0, time.Local); !r.At.Equal(want) {
		t.Errorf("a review dated with its day alone is at %v, want the day's start", r.At)
	}
	if r.From+r.Fork+r.Head != "" || !slices.Equal(r.Reviewers, []string{reviewerClaude}) {
		t.Errorf("range %q..%q (fork point %q), reviewers %v; want none, and the Claude reviewer alone", r.From, r.Head, r.Fork, r.Reviewers)
	}
	if f.Title != "a" || f.Severity != SeverityUncertain || f.Outcome.Kind != OutcomeLeftForUser {
		t.Errorf("finding %q at %q, %q; want a at uncertain, left for the user", f.Title, f.Severity, f.Outcome.Kind)
	}

	untimed := learnTask(t, "## Automated reviews\n### Automated review 1\n\n## Log\n")
	_, err = migrateReviews(untimed, time.Now())
	if want := "the heading '### Automated review 1' has no number and time crew can read: write it as '### Automated review N — YYYY-MM-DD HH:MM', then run crew migrate again"; err == nil || err.Error() != want {
		t.Errorf("a review with no time: %v, want %q", err, want)
	}
}

// A task file can say a finding is still open from its own review, which crew
// outcome refuses. crew migrate records it as it's written, and the task still
// reads.
func TestMigrateReviewsKeepsAStillOpenOutcomeOfItsOwnReview(t *testing.T) {
	task := learnTask(t, "## Automated reviews\n### Automated review 1 — 2026-11-23 10:00\n\n- Reviewers: Claude reviewer\n\n"+
		"#### 1. [must fix] a\n- Agreed severity: must fix\n- Outcome: left for the user: still open from review 1\n\n## Log\n")
	if _, err := migrateReviews(task, time.Now()); err != nil {
		t.Fatal(err)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatalf("the task doesn't read after its migration: %v", err)
	}
	if got := recordedReviews(records)[0].Findings[0].Outcome.StillOpenFrom; got != 1 {
		t.Errorf("still open from review %d, want 1", got)
	}
}

func TestReviewedRange(t *testing.T) {
	for line, want := range map[string][3]string{
		// A review of the whole PR, in the record's form before 027 and after.
		"`f1..h1`, 4 commits on `b` since `main` (fork point from the PR's base)": {"f1", "f1", "h1"},
		"`f1..h1`, 4 commits on `b` since `main` (fork point `f1`)":               {"f1", "f1", "h1"},
		// A review of the commits since an earlier one names its fork point.
		"`h1..h2`, 2 commits on `b` since review 1 (fork point `f1`)": {"h1", "f1", "h2"},
		"not a range":     {"", "", ""},
		"`h1`, 2 commits": {"", "", ""},
	} {
		if from, fork, head := reviewedRange(line); [3]string{from, fork, head} != want {
			t.Errorf("reviewedRange(%q) = %q, %q, %q; want %q", line, from, fork, head, want)
		}
	}
}

// The Agreed severity line gives the labels before the severity, and they drop
// with a severity crew doesn't know. The Outcome line gives the user's
// decision after the outcome.
func TestMigrateReadsLabelsAndDecisions(t *testing.T) {
	for line, want := range map[string]Finding{
		"split: held at pre-existing: fix later, Codex refutes":   {Severity: SeverityFixLater, Split: true, PreExisting: true},
		"flipped: must fix, was withdrawn in review 2":            {Severity: SeverityMustFix, Flipped: true},
		"should fix (lowered from must fix: the pass still runs)": {Severity: SeverityShouldFix},
		"disputed":                   {Severity: SeverityDisputed},
		"split: held at held firmly": {Severity: SeverityUncertain},
	} {
		var f proseFinding
		f.readSeverity(line)
		if !reflect.DeepEqual(f.Finding, want) {
			t.Errorf("readSeverity(%q) = %+v, want %+v", line, f.Finding, want)
		}
	}
	for line, want := range map[string][2]string{
		"left for the user: still open from review 3; decided by the user: no change": {"left for the user: still open from review 3", "no change"},
		"left for the user: pre-existing, proposal 013-h.md":                          {"left for the user: pre-existing, proposal 013-h.md", ""},
	} {
		var f proseFinding
		f.readOutcome(line)
		if got := [2]string{f.outcome.Text, f.decision}; got != want {
			t.Errorf("readOutcome(%q) = %q, want %q", line, got, want)
		}
	}
}
