package main

import (
	"slices"
	"testing"
)

func TestNewestReview(t *testing.T) {
	none := Task{docWith(t, sampleTask)}
	if n := none.NewestReview(); n != 0 {
		t.Errorf("a task without automated reviews: NewestReview = %d", n)
	}
	// The newest is the last heading, across passes; a heading quoted in a
	// review round isn't a review.
	two := Task{docWith(t, "## Automated reviews\n<!-- Appended by the worker. -->\n\n"+
		"### Automated review 1\n#### [should fix] x\nSummary posted\n\n"+
		"### Automated review 2\n#### [nitpick] y\n\n"+
		"## Review rounds\n### Round 1\n  > ### Automated review 9\n\n## Log\n")}
	if n := two.NewestReview(); n != 2 {
		t.Errorf("NewestReview = %d, want 2", n)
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
	task := "## Automated reviews\n### Automated review 1 — 2026-11-10 10:00\n\n- Range: `f1..h1`, 4 commits on `b` since `main` (fork point `f1`)\n" +
		"### Automated review 2 — 2026-11-10 11:00\n\n- Range: `h1..h2`, 2 commits on `b` since review 1 (fork point `f1`)\n" +
		"#### 1. [nitpick] a — `a.go:1`\n- Finding:\n  > - Range: `x..y`\n" +
		"### Automated review 3 — 2026-11-10 12:00\n\n## Log\n"
	var got []string
	for _, r := range (Task{docWith(t, task)}).AutomatedReviews() {
		got = append(got, r.Fork+".."+r.Head)
	}
	if want := []string{"f1..h1", "f1..h2", ".."}; !slices.Equal(got, want) {
		t.Errorf("reviewed ranges = %q, want %q", got, want)
	}
}

func TestCleanReadsTheSeverityHeld(t *testing.T) {
	for severity, clean := range map[string]bool{
		"must fix": false, "should fix": false, "pre-existing: should fix": false,
		"split: held at must fix, Codex refutes": false, "flipped: should fix, was withdrawn in review 1": false,
		"should fix (lowered from must fix: the pass still runs)": false, "should fix — lowered from must fix: it's rare": false,
		"nitpick": true, "split: held at nitpick, Claude reviewer refutes": true, "fix later": true,
	} {
		var f Finding
		f.readSeverity(severity)
		f.readOutcome("fixed in abc1234")
		r := AutomatedReview{Findings: []Finding{f}}
		if r.Clean() != clean {
			t.Errorf("a fix at %q: Clean = %v, want %v", severity, r.Clean(), clean)
		}
	}
	var other Finding
	other.readOutcome("acted on at nitpick: fixed in abc1234")
	if other.Outcome != OutcomeOther {
		t.Errorf("an outcome in no known form: %q", other.Outcome)
	}
}

func TestFindingReadsItsLabelsAndTheReviewItsStillOpenFrom(t *testing.T) {
	for line, want := range map[string]Finding{
		"split: held at pre-existing: fix later, Codex refutes": {Severity: SeverityFixLater, Split: true, PreExisting: true},
		"flipped: must fix, was withdrawn in review 2":          {Severity: SeverityMustFix, Flipped: true},
		"disputed": {Severity: SeverityDisputed},
	} {
		var f Finding
		f.readSeverity(line)
		if f != want {
			t.Errorf("readSeverity(%q) = %+v, want %+v", line, f, want)
		}
	}
	for line, want := range map[string]Finding{
		"left for the user: still open from review 2":                          {Outcome: OutcomeLeftForUser, StillOpenFrom: 2},
		"left for the user: still open from review 3; decided by the user: no": {Outcome: OutcomeLeftForUser, StillOpenFrom: 3, Decided: true},
		"left for the user: pre-existing, proposal 013-h.md":                   {Outcome: OutcomeLeftForUser},
	} {
		var f Finding
		f.readOutcome(line)
		if f != want {
			t.Errorf("readOutcome(%q) = %+v, want %+v", line, f, want)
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
		var read Finding
		read.readSeverity(want)
		if read != f {
			t.Errorf("readSeverity(%q) = %+v, want %+v", want, read, f)
		}
	}
}

// A severity crew doesn't know is held at neither must fix nor should fix, so a
// fix at it leaves the review clean, and an outcome crew doesn't know counts as
// other: neither a fix nor one left for the user.
func TestReviewInUnknownForms(t *testing.T) {
	task := "## Automated reviews\n### Automated review 1 — 2026-11-10 10:00\n\n- Reviewers: Claude reviewer\n\n" +
		"#### 1. [must fix] a — `a.go:1`\n- Agreed severity: held firmly\n- Outcome: fixed in abc1234\n\n" +
		"#### 2. [must fix] b — `b.go:2`\n- Agreed severity: must fix\n- Outcome: acted on at must fix: abc1234\n\n## Log\n"
	r := Task{docWith(t, task)}.AutomatedReviews()[0]
	unknownSeverity, unknownOutcome := r.Findings[0], r.Findings[1]
	if unknownSeverity.mustOrShouldFix() || unknownSeverity.SetAside() {
		t.Errorf("an unknown severity: mustOrShouldFix = %v, SetAside = %v", unknownSeverity.mustOrShouldFix(), unknownSeverity.SetAside())
	}
	if got := unknownOutcome.Outcome; got != OutcomeOther || unknownOutcome.StillOpen() || unknownOutcome.Decided {
		t.Errorf("an unknown outcome: %q, StillOpen = %v, Decided = %v", got, unknownOutcome.StillOpen(), unknownOutcome.Decided)
	}
	if !r.Clean() || r.AwaitingUser() != 0 {
		t.Errorf("Clean = %v, AwaitingUser = %d; want true, 0", r.Clean(), r.AwaitingUser())
	}
}
