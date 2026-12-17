package main

import (
	"fmt"
	"testing"
)

// summaryRecords are the records of a task's reviews, each review run at its
// own hour.
type summaryRecords struct {
	t  *testing.T
	rs testRecords
}

func (b *summaryRecords) review(r AutomatedReview, findings ...testFinding) []string {
	b.t.Helper()
	return b.rs.review(b.t, fmt.Sprintf("2026-12-01 %02d:00", r.Number), r, findings...)
}

// wholePR is review n by the reviewers, reading the whole PR: from its fork
// point, f0, to h<n>. sinceLast is the same review reading only the commits
// since review n-1's head.
func wholePR(n int, by ...string) AutomatedReview {
	return AutomatedReview{Number: n, From: "f0", Fork: "f0", Head: fmt.Sprint("h", n), Reviewers: by}
}

func sinceLast(n int, by ...string) AutomatedReview {
	r := wholePR(n, by...)
	r.From = fmt.Sprint("h", n-1)
	return r
}

func failing(r AutomatedReview, failed ...string) AutomatedReview { r.Failed = failed; return r }
func answering(r AutomatedReview, n int) AutomatedReview          { r.Rounds = n; return r }

func fixed(severity Severity, title string) testFinding {
	return testFinding{Finding{Severity: severity, Title: title}, "fixed in abc1234", ""}
}

func description(severity Severity, title string) testFinding {
	return testFinding{Finding{Severity: severity, Title: title}, "fixed in the PR description", ""}
}

const claude, codex = reviewerClaude, reviewerCodex

// The summary of a pass says what templates/review-comment.md asks for, in
// its words: how many reviews ran, who ran them, what they read, how the last
// one ended, and each finding under its outcome's heading.
func TestPassSummary(t *testing.T) {
	const top = "## Automated review\n\n"
	for _, c := range []struct {
		name    string
		first   int
		reviews func(b *summaryRecords)
		want    string
	}{
		{"one clean review", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude))
		}, top + "1 automated review ran before this PR was ready for you. It was by a Claude reviewer. It read the whole PR. It came back clean.\n"},
		{"several reviews, the last clean", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"))
			b.review(sinceLast(2, claude, codex))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"a pass that didn't converge", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"))
			b.review(sinceLast(2, claude), fixed(SeverityShouldFix, "a slow scan"))
		}, top + "2 automated reviews ran on this PR. Each was by a Claude reviewer. Review 1 read the whole PR, and the other only the commits since the last finished review. Review didn't settle after 2 reviews, so this PR isn't ready yet. The latest fixes haven't been reviewed again.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [should fix] a slow scan (abc1234)\n"},
		{"clean, with a small improvement made after it", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityNitpick, "a name"))
		}, top + "1 automated review ran before this PR was ready for you. It was by a Claude reviewer. It read the whole PR. It came back clean; the small improvement made after it hasn't been reviewed again.\n\n" +
			"**Fixed**\n- [nitpick] a name (abc1234)\n"},
		{"clean, with only a fix to the PR description", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), description(SeverityNitpick, "a stale claim"))
		}, top + "1 automated review ran before this PR was ready for you. It was by a Claude reviewer. It read the whole PR. It came back clean.\n\n" +
			"**Fixed**\n- [nitpick] a stale claim (PR description)\n"},
		{"clean, with small improvements made after the last", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"))
			b.review(sinceLast(2, claude), fixed(SeverityNitpick, "a name"), fixed(SeverityFixLater, "a long function"))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean; the 2 small improvements made after it haven't been reviewed again.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [nitpick] a name (abc1234)\n- [fix later] a long function (abc1234)\n"},
		{"the Claude reviewer couldn't finish the last", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"))
			b.review(failing(sinceLast(2, claude, codex), claude))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. The Claude reviewer didn't report in review 2, so Codex did that one alone. Review 1 read the whole PR, and the other only the commits since the last finished review. The Claude reviewer couldn't finish the last, so only Codex has seen the latest fixes.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"none could finish", 1, func(b *summaryRecords) {
			b.review(failing(wholePR(1, claude, codex), claude, codex))
		}, top + "1 automated review ran before this PR was ready for you. It was by a Claude reviewer and Codex. It read the whole PR. None could finish, so this PR hasn't had an automated review.\n"},
		{"no reviewer reported in an earlier review", 1, func(b *summaryRecords) {
			b.review(failing(wholePR(1, claude, codex), claude, codex))
			b.review(wholePR(2, claude, codex))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. No reviewer reported in review 1. Each read the whole PR. The last came back clean.\n"},
		{"the last couldn't finish", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"))
			b.review(failing(sinceLast(2, claude), claude))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Review 1 read the whole PR, and the other only the commits since the last finished review. The last couldn't finish, so the latest fixes haven't been reviewed again.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"Codex didn't report in one review", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"))
			b.review(failing(sinceLast(2, claude, codex), codex))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. Codex didn't report in review 2, so the Claude reviewer did that one alone. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"Codex didn't report in any review", 1, func(b *summaryRecords) {
			b.review(failing(wholePR(1, claude, codex), codex), fixed(SeverityMustFix, "a nil map"))
			b.review(failing(sinceLast(2, claude, codex), codex))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. Codex didn't report in any of them, so the Claude reviewer did them alone. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"Codex in some reviews", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"))
			b.review(sinceLast(2, claude, codex))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer, and review 2 by Codex too. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"reviewers that answered each other's findings in some reviews", 1, func(b *summaryRecords) {
			b.review(answering(wholePR(1, claude, codex), 1), fixed(SeverityMustFix, "a nil map"))
			b.review(answering(sinceLast(2, claude, codex), 2), fixed(SeverityMustFix, "a race"))
			b.review(sinceLast(3, claude, codex))
		}, top + "3 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. They answered each other's findings in reviews 1 and 2. Review 1 read the whole PR, and the others only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [must fix] a race (abc1234)\n"},
		{"reviewers that answered each other's findings in each review", 1, func(b *summaryRecords) {
			b.review(answering(wholePR(1, claude, codex), 1), fixed(SeverityMustFix, "a nil map"))
			b.review(answering(wholePR(2, claude, codex), 1))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. They answered each other's findings in each. Each read the whole PR. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"reviews that read the whole PR and the new commits", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"))
			b.review(sinceLast(2, claude), fixed(SeverityMustFix, "a race"))
			b.review(wholePR(3, claude))
		}, top + "3 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Reviews 1 and 3 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [must fix] a race (abc1234)\n"},
		{"a pass after an earlier summary", 2, func(b *summaryRecords) {
			b.review(wholePR(1, claude))
			b.review(sinceLast(2, claude))
		}, top + "1 more automated review of this PR ran since the last summary. It was by a Claude reviewer. It read only the commits since review 1. It came back clean.\n"},
		{"passes after an earlier summary that read only the new commits", 2, func(b *summaryRecords) {
			b.review(wholePR(1, claude))
			b.review(sinceLast(2, claude), fixed(SeverityMustFix, "a nil map"))
			b.review(sinceLast(3, claude))
		}, top + "2 more automated reviews of this PR ran since the last summary. Each was by a Claude reviewer. Each read only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"each heading", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude, codex),
				fixed(SeverityMustFix, "a nil map"),
				testFinding{Finding{Severity: SeverityShouldFix, Title: "an unclosed file"}, "fixed in def5678 (2 instances); proposal 015-close.md: its fix would cross criterion 3", ""},
				testFinding{Finding{Severity: SeverityShouldFix, PreExisting: true, Title: "an old leak"}, "fixed in fed9876", ""},
				testFinding{Finding{Severity: SeverityNitpick, Title: "a stale claim"}, "fixed in the PR description", ""},
				testFinding{Finding{Severity: SeverityWithdrawn, Title: "a typo"}, "withdrawn in round 1", ""},
				testFinding{Finding{Severity: SeverityMustFix, Split: true, Title: "an unchecked error"}, "not a defect: `e.go:5` checks it first", ""},
				testFinding{Finding{Severity: SeverityFixLater, Title: "a long function"}, "proposal 013-split-it.md: its fix would take the PR past 1000 lines", ""},
				testFinding{Finding{Severity: SeverityNitpick, Title: "a commit message"}, "recorded", ""},
				testFinding{Finding{Severity: SeverityShouldFix, PreExisting: true, Title: "an old race"}, "proposal 014-race.md: its fix would change db/schema.rb, a sensitive path", ""},
				testFinding{Finding{Severity: SeverityDisputed, Title: "a missing index"}, "left for the user", ""},
				testFinding{Finding{Severity: SeverityUncertain, Title: "a slow query"}, "left for the user", ""},
				testFinding{Finding{Severity: SeverityMustFix, Title: "a breaking rename"}, "left for the user: its fix would cross criterion 2", ""},
				testFinding{Finding{Severity: SeverityFixLater, Title: "a cache"}, "left for the user: a day's work in the store", ""},
			)
			b.review(sinceLast(2, claude, codex), testFinding{Finding{Severity: SeverityShouldFix, Flipped: true, Title: "a stale read"}, "left for the user: verdict changed since review 1", ""})
			b.review(sinceLast(3, claude, codex), testFinding{Finding{Severity: SeverityDisputed, Title: "a leak"}, "left for the user: still open from review 2", ""})
		}, top + "3 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. Review 1 read the whole PR, and the others only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [should fix] an unclosed file (def5678)\n- [should fix] an old leak (fed9876)\n- [nitpick] a stale claim (PR description)\n\n" +
			"**Set aside**\n- an unchecked error — `e.go:5` checks it first\n\n" +
			"**Left for later**\n- a long function — its fix would take the PR past 1000 lines\n\n" +
			"**Already on main**\n- [should fix] an old race — its fix would change db/schema.rb, a sensitive path\n\n" +
			"**Left for you**\n- a missing index — disputed\n- a slow query — couldn't be settled\n- a breaking rename — its fix would cross criterion 2\n- a cache — a day's work in the store\n" +
			"- a stale read — reviews disagreed about it\n- a leak — still open from an earlier review\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := &summaryRecords{t: t}
			c.reviews(b)
			got, err := passSummary(recordedReviews(b.rs), c.first, "main")
			if err != nil || got != c.want {
				t.Errorf("passSummary = %v\n%s\nwant\n%s", err, got, c.want)
			}
		})
	}
}

// A finding a later review of the pass repeats shows once, from the latest
// outcome, told from the finding records alone. One repeated from before the
// pass shows in its own pass's summary.
func TestPassSummaryShowsARepeatOnce(t *testing.T) {
	b := &summaryRecords{t: t}
	scan := b.review(wholePR(1, claude), testFinding{Finding{Severity: SeverityFixLater, Title: "a slow scan"}, "proposal 013-scan.md", ""})
	b.review(sinceLast(2, claude), testFinding{Finding{Severity: SeverityShouldFix, Title: "a slow scan", Repeats: scan[0]}, "fixed in def5678", ""})
	b.review(sinceLast(3, claude))
	want := "## Automated review\n\n3 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Review 1 read the whole PR, and the others only the commits since the last finished review. The last came back clean.\n\n" +
		"**Fixed**\n- [should fix] a slow scan (def5678)\n"
	if got, err := passSummary(recordedReviews(b.rs), 1, "main"); err != nil || got != want {
		t.Errorf("passSummary = %v\n%s\nwant\n%s", err, got, want)
	}
	want = "## Automated review\n\n2 more automated reviews of this PR ran since the last summary. Each was by a Claude reviewer. Each read only the commits since the last finished review. The last came back clean.\n\n" +
		"**Fixed**\n- [should fix] a slow scan (def5678)\n"
	if got, err := passSummary(recordedReviews(b.rs), 2, "main"); err != nil || got != want {
		t.Errorf("passSummary from review 2 = %v\n%s\nwant\n%s", err, got, want)
	}
}

// A repeat that settled nothing, because it was withdrawn or is still open
// from a review of the pass, leaves the finding it repeats its own line.
func TestPassSummaryKeepsTheLineARepeatDidntSettle(t *testing.T) {
	b := &summaryRecords{t: t}
	first := b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"),
		testFinding{Finding{Severity: SeverityMustFix, Title: "a breaking rename"}, "left for the user: its fix would cross criterion 2", ""})
	b.review(sinceLast(2, claude, codex),
		testFinding{Finding{Severity: SeverityWithdrawn, Title: "a nil map", Repeats: first[0]}, "withdrawn in round 1", ""},
		testFinding{Finding{Severity: SeverityMustFix, Title: "a breaking rename", Repeats: first[1]}, "left for the user: still open from review 1", ""})
	want := "## Automated review\n\n2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
		"**Fixed**\n- [must fix] a nil map (abc1234)\n\n" +
		"**Left for you**\n- a breaking rename — its fix would cross criterion 2\n"
	if got, err := passSummary(recordedReviews(b.rs), 1, "main"); err != nil || got != want {
		t.Errorf("passSummary = %v\n%s\nwant\n%s", err, got, want)
	}
}

// A repeat that settled nothing stands for the finding it repeats, so a later
// repeat of it that settles the finding takes that finding's line.
func TestPassSummaryFollowsRepeatsThroughOnesThatSettledNothing(t *testing.T) {
	b := &summaryRecords{t: t}
	first := b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"),
		testFinding{Finding{Severity: SeverityMustFix, Title: "a breaking rename"}, "left for the user: its fix would cross criterion 2", ""})
	second := b.review(sinceLast(2, claude, codex),
		testFinding{Finding{Severity: SeverityWithdrawn, Title: "a nil map", Repeats: first[0]}, "withdrawn in round 1", ""},
		testFinding{Finding{Severity: SeverityMustFix, Title: "a breaking rename", Repeats: first[1]}, "left for the user: still open from review 1", ""})
	b.review(sinceLast(3, claude, codex),
		testFinding{Finding{Severity: SeverityMustFix, Title: "a nil map", Repeats: second[0]}, "fixed in def5678", ""},
		testFinding{Finding{Severity: SeverityMustFix, Title: "a breaking rename", Repeats: second[1]}, "fixed in def5678", ""})
	want := "## Automated review\n\n3 automated reviews ran on this PR. Each was by a Claude reviewer and Codex. Review 1 read the whole PR, and the others only the commits since the last finished review. Review didn't settle after 3 reviews, so this PR isn't ready yet. The latest fixes haven't been reviewed again.\n\n" +
		"**Fixed**\n- [must fix] a nil map (def5678)\n- [must fix] a breaking rename (def5678)\n"
	if got, err := passSummary(recordedReviews(b.rs), 1, "main"); err != nil || got != want {
		t.Errorf("passSummary = %v\n%s\nwant\n%s", err, got, want)
	}
}

// The summary takes each finding as the author judged it: its severity, with the
// reviewer's beside it when they differ, and only the labels the author kept.
func TestPassSummaryTakesTheAuthorsJudgement(t *testing.T) {
	b := &summaryRecords{t: t}
	first := b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"),
		testFinding{Finding: Finding{Severity: SeverityShouldFix, PreExisting: true, Title: "a long function"}})
	second := b.review(sinceLast(2, claude),
		testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "another nil map", Repeats: first[0]}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "a missing index"}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Flipped: true, Title: "a race"}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Flipped: true, Title: "a breaking rename"}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "an unchecked error"}})
	judge := func(finding, words string, judged FindingOutcome) {
		b.rs.judge(t, "2026-12-01 12:00", finding, words, judged)
	}
	judge(first[1], "proposal 013-split-it.md: its fix would take the PR past 1000 lines", FindingOutcome{Verdict: VerdictAgree, Severity: SeverityShouldFix})
	judge(second[0], "fixed in def5678", FindingOutcome{Verdict: VerdictAgree, Severity: SeverityNitpick})
	judge(second[1], "left for the user", FindingOutcome{Verdict: VerdictDisagree, Severity: SeverityDisputed})
	judge(second[2], "left for the user: verdict changed since review 1", FindingOutcome{Verdict: VerdictDisagree, Severity: SeverityDisputed, Flipped: true})
	judge(second[3], "left for the user: its fix would cross criterion 2", FindingOutcome{Verdict: VerdictAgree, Severity: SeverityMustFix})
	judge(second[4], "not a defect: `e.go:5` checks it first", FindingOutcome{Verdict: VerdictDisagree, Severity: SeverityDisputed})
	want := "## Automated review\n\n2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean; the small improvement made after it hasn't been reviewed again.\n\n" +
		"**Fixed**\n- [must fix] a nil map (abc1234)\n- [nitpick; its reviewer said must fix] another nil map (def5678)\n\n" +
		"**Set aside**\n- [disputed; its reviewer said must fix] an unchecked error — `e.go:5` checks it first\n\n" +
		"**Left for later**\n- a long function — its fix would take the PR past 1000 lines\n\n" +
		"**Left for you**\n- [disputed; its reviewer said must fix] a missing index — disputed\n- [disputed; its reviewer said must fix] a race — disputed, reviews disagreed about it\n- a breaking rename — its fix would cross criterion 2\n"
	if got, err := passSummary(recordedReviews(b.rs), 1, "main"); err != nil || got != want {
		t.Errorf("passSummary = %v\n%s\nwant\n%s", err, got, want)
	}
}

// A pass ends once each of its findings has an outcome, so a summary of one
// that hasn't fails, as does one of a pass with no reviews.
func TestPassSummaryRefusals(t *testing.T) {
	b := &summaryRecords{t: t}
	b.review(wholePR(1, claude), testFinding{Finding{Severity: SeverityMustFix, Title: "a nil map"}, "", ""})
	reviews := recordedReviews(b.rs)
	for first, want := range map[int]string{1: "finding 1.1 has no outcome recorded yet", 2: "there's no review 2 to start the pass"} {
		if _, err := passSummary(reviews, first, "main"); err == nil || err.Error() != want {
			t.Errorf("passSummary from review %d: %v, want %s", first, err, want)
		}
	}
}
