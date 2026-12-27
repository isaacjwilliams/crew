package main

import (
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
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
	return handled(Finding{Severity: severity, Title: title}, OutcomeFixed, inCommits("abc1234"))
}

func description(severity Severity, title string) testFinding {
	return handled(Finding{Severity: severity, Title: title}, OutcomeFixed, worker.Handling{InDescription: true})
}

// passFrom is the pass of the reviews in records from number first on.
// summarized says whether the PR has an earlier pass's summary.
func passFrom(records []Record, first int, summarized bool) reviewPass {
	reviews := recordedReviews(records)
	return reviewPass{before: reviews[:first-1], reviews: reviews[first-1:], summarized: summarized}
}

const claude, codex = reviewerClaude, reviewerCodex

// The summary of a pass says what templates/review-comment.md asks for, in
// its words: how many reviews ran, who ran them, what they read, how the last
// one ended, and each finding under its outcome's heading.
func TestPassSummary(t *testing.T) {
	const top = "## Automated review\n\n"
	for _, c := range []struct {
		name    string
		first   int // a pass after review 1 follows an earlier summary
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
		}, top + "2 automated reviews ran on this PR. Each was by a Claude reviewer. Review 1 read the whole PR, and the other only the commits since the last finished review. Review didn't settle after 2 reviews. The latest fixes haven't been reviewed again.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [should fix] a slow scan (abc1234)\n"},
		{"clean, with a nitpick fixed", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityNitpick, "a name"))
		}, top + "1 automated review ran before this PR was ready for you. It was by a Claude reviewer. It read the whole PR. It came back clean.\n\n" +
			"**Fixed**\n- [nitpick] a name (abc1234)\n"},
		{"clean, with only a fix to the PR description", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), description(SeverityNitpick, "a stale claim"))
		}, top + "1 automated review ran before this PR was ready for you. It was by a Claude reviewer. It read the whole PR. It came back clean.\n\n" +
			"**Fixed**\n- [nitpick] a stale claim (PR description)\n"},
		{"clean, with small fixes for the last", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"))
			b.review(sinceLast(2, claude), fixed(SeverityNitpick, "a name"), fixed(SeverityFixLater, "a long function"))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [nitpick] a name (abc1234)\n- [fix later] a long function (abc1234)\n"},
		{"the Claude reviewer couldn't finish the last", 1, func(b *summaryRecords) {
			b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"))
			b.review(failing(sinceLast(2, claude, codex), claude))
		}, top + "2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. The Claude reviewer didn't report in review 2, so Codex did that one alone. Review 1 read the whole PR, and the other only the commits since the last finished review. The Claude reviewer couldn't finish the last, so only Codex has seen the latest fixes.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n"},
		{"the Claude reviewer couldn't finish the last, which had a must fix fixed", 1, func(b *summaryRecords) {
			b.review(failing(wholePR(1, claude, codex), claude), fixed(SeverityMustFix, "a nil map"))
		}, top + "1 automated review ran on this PR. It was by a Claude reviewer and Codex. The Claude reviewer didn't report, so Codex did it alone. It read the whole PR. Review didn't settle after 1 review. The latest fixes haven't been reviewed again.\n\n" +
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
				handled(Finding{Severity: SeverityShouldFix, Title: "an unclosed file"}, OutcomeFixed, worker.Handling{
					Commits: inCommits("abc1234", "def5678").Commits, InDescription: true, Instances: 2, LeftUndone: worker.LeftUndone{Proposal: "015-close.md", Why: "its fix would cross criterion 3"}}),
				handled(Finding{Severity: SeverityShouldFix, PreExisting: true, Title: "an old leak"}, OutcomeFixed, worker.Handling{
					Commits: inCommits("fed9876").Commits, LeftUndone: worker.LeftUndone{Why: "also in the importer, which main has"}}),
				handled(Finding{Severity: SeverityNitpick, Title: "a stale claim"}, OutcomeFixed, worker.Handling{InDescription: true}),
				handled(Finding{Severity: SeverityFixLater, Title: "a long function"}, OutcomeProposal, worker.Handling{Proposal: "013-split-it.md", Why: "its fix would take the PR past 1000 lines"}),
				handled(Finding{Severity: SeverityNitpick, Title: "a commit message"}, OutcomeRecorded, worker.Handling{}),
				handled(Finding{Severity: SeverityShouldFix, PreExisting: true, Title: "an old race"}, OutcomeProposal, worker.Handling{Proposal: "014-race.md", Why: "its fix would change db/schema.rb, a sensitive path"}),
				handled(Finding{Severity: SeverityDisputed, Title: "a missing index"}, OutcomeLeftForUser, worker.Handling{}),
				handled(Finding{Severity: SeverityUncertain, Title: "a slow query"}, OutcomeLeftForUser, worker.Handling{}),
				handled(Finding{Severity: SeverityMustFix, Title: "a breaking rename"}, OutcomeLeftForUser, worker.Handling{Why: "its fix would cross criterion 2"}),
				handled(Finding{Severity: SeverityFixLater, Title: "a cache"}, OutcomeLeftForUser, worker.Handling{Why: "a day's work in the store"}),
			)
			b.review(sinceLast(2, claude, codex), handled(Finding{Severity: SeverityShouldFix, Flipped: true, Title: "a stale read"}, OutcomeLeftForUser, worker.Handling{Why: "verdict changed since review 1"}))
			b.review(sinceLast(3, claude, codex), handled(Finding{Severity: SeverityDisputed, Title: "a leak"}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 2}))
		}, top + "3 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. Review 1 read the whole PR, and the others only the commits since the last finished review. The last came back clean.\n\n" +
			"**Fixed**\n- [must fix] a nil map (abc1234)\n- [should fix] an unclosed file (abc1234, def5678, PR description)\n- [should fix] an old leak (fed9876)\n- [nitpick] a stale claim (PR description)\n\n" +
			"**Left for later**\n- a long function — its fix would take the PR past 1000 lines\n\n" +
			"**Already on main**\n- [should fix] an old race — its fix would change db/schema.rb, a sensitive path\n\n" +
			"**Left for you**\n- an old leak — also in the importer, which main has\n- a missing index — disputed\n- a slow query — couldn't be settled\n- a breaking rename — its fix would cross criterion 2\n- a cache — a day's work in the store\n" +
			"- a stale read — reviews disagreed about it\n- a leak — still open from an earlier review\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := &summaryRecords{t: t}
			c.reviews(b)
			got, err := passFrom(b.rs, c.first, c.first > 1).summary("main")
			if err != nil || got != c.want {
				t.Errorf("summary = %v\n%s\nwant\n%s", err, got, c.want)
			}
		})
	}
}

// A pass can start after reviews that never had a summary, so it doesn't say
// it follows one.
func TestPassSummaryAfterReviewsWithNoSummary(t *testing.T) {
	b := &summaryRecords{t: t}
	b.review(wholePR(1, claude))
	b.review(sinceLast(2, claude))
	want := "## Automated review\n\n1 automated review ran before this PR was ready for you. It was by a Claude reviewer. It read only the commits since review 1. It came back clean.\n"
	if got, err := passFrom(b.rs, 2, false).summary("main"); err != nil || got != want {
		t.Errorf("summary = %v\n%s\nwant\n%s", err, got, want)
	}
}

// A reply and the lead's news each say how the pass ended. When another followed it
// before the hand-over, they don't call its fixes unread: that one may have read them.
func TestHowAPassEnded(t *testing.T) {
	const fixedOne = "\n**Fixed**\n- [must fix] a nil map (abc1234)\n"
	stillFixing := func(b *summaryRecords) { b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map")) }
	for name, c := range map[string]struct {
		ran          func(b *summaryRecords) // review 1, the pass
		after        func(b *summaryRecords) // the next pass's reviews, or nil
		answer, news string
	}{
		"clean": {func(b *summaryRecords) { b.review(wholePR(1, claude)) }, nil,
			"1 automated review ran before this PR was ready for you. It came back clean.\n",
			"ended clean"},
		"still fixing": {stillFixing, nil,
			"1 automated review ran on this PR. Review didn't settle after 1 review. The latest fixes haven't been reviewed again.\n" + fixedOne,
			"ended while still fixing, so no review read the last fixes"},
		"still fixing, then a clean pass": {stillFixing, func(b *summaryRecords) { b.review(sinceLast(2, claude)) },
			"1 automated review ran on this PR. Review didn't settle after 1 review. Review 2 ran since. It came back clean.\n" + fixedOne,
			"ended while still fixing, and review 2 ran since"},
		"still fixing, then a pass still fixing": {stillFixing, func(b *summaryRecords) {
			b.review(sinceLast(2, claude), fixed(SeverityMustFix, "a race"))
			b.review(sinceLast(3, claude), fixed(SeverityMustFix, "a leak"))
		},
			"1 automated review ran on this PR. Review didn't settle after 1 review. Reviews 2 and 3 ran since. Review didn't settle after 2 reviews.\n" + fixedOne,
			"ended while still fixing, and reviews 2 and 3 ran since"},
		"the Claude reviewer failing": {func(b *summaryRecords) { b.review(failing(wholePR(1, claude, codex), claude)) }, nil,
			"1 automated review ran before this PR was ready for you. The Claude reviewer couldn't finish it, so only Codex has seen the latest fixes.\n",
			"ended incomplete, since the Claude reviewer couldn't finish the last review"},
		"no reviewer reporting, then a clean pass": {func(b *summaryRecords) { b.review(failing(wholePR(1, claude), claude)) },
			func(b *summaryRecords) { b.review(wholePR(2, claude)) },
			"1 automated review ran before this PR was ready for you. None could finish. Review 2 ran since. It came back clean.\n",
			"ended incomplete, since the Claude reviewer couldn't finish the last review"},
	} {
		t.Run(name, func(t *testing.T) {
			b := &summaryRecords{t: t}
			c.ran(b)
			if c.after != nil {
				c.after(b)
			}
			reviews := recordedReviews(b.rs)
			pass := reviewPass{reviews: reviews[:1], after: reviews[1:]}
			if got, err := pass.answer("main"); err != nil || got != c.answer {
				t.Errorf("answer = %v\n%s\nwant\n%s", err, got, c.answer)
			}
			want := testTask + ": a pass of automated review (review 1) " + c.news + ". " + seeFindings
			if got := pass.news(testTask); got != want {
				t.Errorf("the lead hears %q, want %q", got, want)
			}
		})
	}
}

// The summary of a clean pass counts the commits no review has read, and names those that
// fixed a must fix or should fix in tests alone. It lists them only where the PR's body
// doesn't, and otherwise says that the body does.
func TestPassSummaryTellsOfTheCommitsNoReviewRead(t *testing.T) {
	fix := func(subject string) unreadCommit { return unreadCommit{commit: "abc12345", subject: subject} }
	one, two := unreadWork{review: 1, commits: []unreadCommit{fix("Guard it")}}, unreadWork{review: 1, commits: []unreadCommit{fix("Guard it"), fix("Sort it")}}
	rebased := one
	rebased.rebased = true
	const ran = "## Automated review\n\n1 automated review ran on this PR. It was by a Claude reviewer. It read the whole PR. "
	fixedOne := "\n\n**Fixed**\n- [must fix] a nil map (abc1234)\n"
	inTest := func(severity Severity, title, sha string) testFinding {
		return handled(Finding{Severity: severity, Title: title}, OutcomeFixed, inTests(sha))
	}
	for name, c := range map[string]struct {
		found  []testFinding
		unread unreadWork
		place  unreadPlace
		want   string
	}{
		"one after a clean pass, in the body": {nil, one, inPRBody,
			"It came back clean; one commit hasn't been reviewed as it is now. The PR's description says what automated review may not have read.\n"},
		"two after a clean pass": {nil, two, inSummary,
			"It came back clean; 2 commits haven't been reviewed as they are now.\n\n**What automated review may not have read**\n\n" + two.markdown() + "\n"},
		"a must fix and a should fix fixed in one commit to tests": {[]testFinding{inTest(SeverityMustFix, "a nil map", "abc1234"), inTest(SeverityShouldFix, "a slow scan", "abc1234")}, one, inPRBody,
			"It came back clean; one commit hasn't been reviewed as it is now. Fixes made in tests alone for must fix or should fix findings (abc1234) haven't been reviewed again. The PR's description says what automated review may not have read." +
				fixedOne + "- [should fix] a slow scan (abc1234)\n"},
		"a must fix fixed in tests, then a rebase": {[]testFinding{inTest(SeverityMustFix, "a nil map", "abc1234")}, rebased, inPRBody,
			"It came back clean; one commit hasn't been reviewed as it is now. Fixes made in tests alone for must fix or should fix findings haven't been reviewed again. The PR's description says what automated review may not have read." +
				fixedOne},
		"a nitpick fixed in tests": {[]testFinding{inTest(SeverityNitpick, "a typo", "abc1234")}, one, inPRBody,
			"It came back clean; one commit hasn't been reviewed as it is now. The PR's description says what automated review may not have read.\n\n**Fixed**\n- [nitpick] a typo (abc1234)\n"},
		"a must fix fixed in tests, and a nitpick": {[]testFinding{inTest(SeverityMustFix, "a nil map", "abc1234"), inTest(SeverityNitpick, "a typo", "def5678")}, two, inPRBody,
			"It came back clean; 2 commits haven't been reviewed as they are now. Fixes made in tests alone for must fix or should fix findings (abc1234) haven't been reviewed again. The PR's description says what automated review may not have read." +
				fixedOne + "- [nitpick] a typo (def5678)\n"},
		"a pass that didn't settle, in the body": {[]testFinding{fixed(SeverityMustFix, "a nil map")}, one, inPRBody,
			"Review didn't settle after 1 review. The latest fixes haven't been reviewed again. The PR's description says what automated review may not have read." + fixedOne},
		"a pass that didn't settle": {[]testFinding{fixed(SeverityMustFix, "a nil map")}, one, inSummary,
			"Review didn't settle after 1 review. The latest fixes haven't been reviewed again." + fixedOne + "\n**What automated review may not have read**\n\n" + one.markdown() + "\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var b summaryRecords
			b.t = t
			b.review(wholePR(1, claude), c.found...)
			p := passFrom(b.rs, 1, false)
			p.afterHandOver, p.unread, p.listedIn = true, c.unread, c.place
			if got, err := p.summary("main"); err != nil || got != ran+c.want {
				t.Errorf("summary = %v\n%s\nwant\n%s", err, got, ran+c.want)
			}
		})
	}
}

// A pass whose last review ran after a hand-over never says it ran before the PR
// was ready.
func TestAPassAfterAHandOverDoesntSayItCameBefore(t *testing.T) {
	b := &summaryRecords{t: t}
	b.review(wholePR(1, claude))
	pass := reviewPass{reviews: recordedReviews(b.rs), afterHandOver: true}
	if got, want := pass.opening(), "1 automated review ran on this PR."; got != want {
		t.Errorf("the pass opens %q, want %q", got, want)
	}
}

// A finding a later review of the pass repeats shows once, from the latest
// outcome, told from the finding records alone. One repeated from before the
// pass shows in its own pass's summary.
func TestPassSummaryShowsARepeatOnce(t *testing.T) {
	b := &summaryRecords{t: t}
	scan := b.review(wholePR(1, claude), handled(Finding{Severity: SeverityFixLater, Title: "a slow scan"}, OutcomeProposal, worker.Handling{Proposal: "013-scan.md", Why: "its fix would take the PR past 1000 lines"}))
	b.review(sinceLast(2, claude), handled(Finding{Severity: SeverityShouldFix, Title: "a slow scan", Repeats: scan[0]}, OutcomeFixed, inCommits("def5678")))
	b.review(sinceLast(3, claude))
	want := "## Automated review\n\n3 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Review 1 read the whole PR, and the others only the commits since the last finished review. The last came back clean.\n\n" +
		"**Fixed**\n- [should fix] a slow scan (def5678)\n"
	if got, err := passFrom(b.rs, 1, false).summary("main"); err != nil || got != want {
		t.Errorf("summary = %v\n%s\nwant\n%s", err, got, want)
	}
	want = "## Automated review\n\n2 more automated reviews of this PR ran since the last summary. Each was by a Claude reviewer. Each read only the commits since the last finished review. The last came back clean.\n\n" +
		"**Fixed**\n- [should fix] a slow scan (def5678)\n"
	if got, err := passFrom(b.rs, 2, true).summary("main"); err != nil || got != want {
		t.Errorf("summary from review 2 = %v\n%s\nwant\n%s", err, got, want)
	}
}

// A repeat that settled nothing, because it's still open from a review of the
// pass, leaves the finding it repeats its own line.
func TestPassSummaryKeepsTheLineARepeatDidntSettle(t *testing.T) {
	b := &summaryRecords{t: t}
	first := b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"),
		handled(Finding{Severity: SeverityMustFix, Title: "a breaking rename"}, OutcomeLeftForUser, worker.Handling{Why: "its fix would cross criterion 2"}))
	b.review(sinceLast(2, claude, codex),
		handled(Finding{Severity: SeverityMustFix, Title: "a breaking rename", Repeats: first[1]}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}))
	want := "## Automated review\n\n2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer and Codex. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
		"**Fixed**\n- [must fix] a nil map (abc1234)\n\n" +
		"**Left for you**\n- a breaking rename — its fix would cross criterion 2\n"
	if got, err := passFrom(b.rs, 1, false).summary("main"); err != nil || got != want {
		t.Errorf("summary = %v\n%s\nwant\n%s", err, got, want)
	}
}

// A repeat that settled nothing stands for the finding it repeats, so a later
// repeat of it that settles the finding takes that finding's line.
func TestPassSummaryFollowsRepeatsThroughOnesThatSettledNothing(t *testing.T) {
	b := &summaryRecords{t: t}
	first := b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"),
		handled(Finding{Severity: SeverityMustFix, Title: "a breaking rename"}, OutcomeLeftForUser, worker.Handling{Why: "its fix would cross criterion 2"}))
	second := b.review(sinceLast(2, claude, codex),
		handled(Finding{Severity: SeverityMustFix, Title: "a breaking rename", Repeats: first[1]}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}))
	b.review(sinceLast(3, claude, codex),
		handled(Finding{Severity: SeverityMustFix, Title: "a breaking rename", Repeats: second[0]}, OutcomeFixed, inCommits("def5678")))
	want := "## Automated review\n\n3 automated reviews ran on this PR. Each was by a Claude reviewer and Codex. Review 1 read the whole PR, and the others only the commits since the last finished review. Review didn't settle after 3 reviews. The latest fixes haven't been reviewed again.\n\n" +
		"**Fixed**\n- [must fix] a nil map (abc1234)\n- [must fix] a breaking rename (def5678)\n"
	if got, err := passFrom(b.rs, 1, false).summary("main"); err != nil || got != want {
		t.Errorf("summary = %v\n%s\nwant\n%s", err, got, want)
	}
}

// Two findings of a review that each repeat the same earlier one are two findings
// still: each has its own line, and the earlier one has none.
func TestPassSummaryKeepsTwoRepeatsOfOneFinding(t *testing.T) {
	b := &summaryRecords{t: t}
	first := b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map"))
	again := func(title string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Title: title, Repeats: first[0]}, OutcomeFixed, inCommits("def5678"))
	}
	b.review(sinceLast(2, claude, codex), again("a nil map in the importer"), again("a panic on start"))
	want := []summarySection{{"Fixed", []string{"[must fix] a nil map in the importer (def5678)", "[must fix] a panic on start (def5678)"}}}
	got, err := reviewPass{reviews: recordedReviews(b.rs)}.findings("main")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the pass's findings are %q, %v; want %q", got, err, want)
	}
}

// One that a fix settled and one still open both show, whichever comes first.
func TestPassSummaryShowsTheOpenOneOfTwoRepeats(t *testing.T) {
	for _, openFirst := range []bool{true, false} {
		b := &summaryRecords{t: t}
		first := b.review(wholePR(1, claude, codex),
			handled(Finding{Severity: SeverityMustFix, Title: "two races"}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"}))
		second := []testFinding{
			handled(Finding{Severity: SeverityMustFix, Title: "a race on start", Repeats: first[0]}, OutcomeFixed, inCommits("def5678")),
			handled(Finding{Severity: SeverityMustFix, Title: "a race on stop", Repeats: first[0]}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}),
		}
		if openFirst {
			slices.Reverse(second)
		}
		b.review(sinceLast(2, claude, codex), second...)
		want := []summarySection{{"Fixed", []string{"[must fix] a race on start (def5678)"}}, {"Left for you", []string{"a race on stop — still open from an earlier review"}}}
		got, err := reviewPass{reviews: recordedReviews(b.rs)}.findings("main")
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("with the open one first %v, the pass's findings are %q, %v; want %q", openFirst, got, err, want)
		}
	}
}

// Findings still open from an earlier review share the lines of those they repeat,
// in whichever order they were raised. One that repeats a finding another has settled
// has a line of its own.
func TestPassSummaryLinesOfOpenRepeatsDontDependOnOrder(t *testing.T) {
	const large = "its fix is large"
	leak, slow, race := "a leak — "+large, "a slow close — "+large, "a race — "+large
	for name, c := range map[string]struct {
		groups [][]int // review 2's defects still open: the findings of review 1 each repeats
		fixed  bool    // whether review 2 also fixed a repeat of the first one
		want   []string
	}{
		"a pair and a repeat of one of them":            {[][]int{{0, 1}, {0}}, false, []string{slow, race}},
		"pairs that share a finding, and a repeat":      {[][]int{{0, 1}, {1, 2}, {0}}, false, []string{race}},
		"a pair and a repeat, when one is settled":      {[][]int{{0, 1}, {0}}, true, []string{slow, race, "again 0 — still open from an earlier review"}},
		"a repeat of each, which leaves them as before": {[][]int{{0}, {1}, {2}}, false, []string{leak, slow, race}},
	} {
		for _, reversed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, reversed %v", name, reversed), func(t *testing.T) {
				b := &summaryRecords{t: t}
				left := func(title string) testFinding {
					return handled(Finding{Severity: SeverityMustFix, Title: title}, OutcomeLeftForUser, worker.Handling{Why: large})
				}
				first := b.review(wholePR(1, claude, codex), left("a leak"), left("a slow close"), left("a race"))
				groups := slices.Clone(c.groups)
				if reversed {
					slices.Reverse(groups)
				}
				var second []testFinding
				if c.fixed {
					second = append(second, handled(Finding{Severity: SeverityMustFix, Title: "fixed", Repeats: first[0]}, OutcomeFixed, inCommits("def5678")))
				}
				for _, group := range groups {
					number := len(second) + 1 // of the group's first finding
					for n, repeated := range group {
						again := handled(Finding{Severity: SeverityMustFix, Title: fmt.Sprintf("again %d", repeated), Repeats: first[repeated]}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1})
						if n > 0 {
							again = again.sameAs(number)
						}
						second = append(second, again)
					}
				}
				b.review(sinceLast(2, claude, codex), second...)
				sections, err := reviewPass{reviews: recordedReviews(b.rs)}.findings("main")
				if err != nil {
					t.Fatal(err)
				}
				if got := sections[len(sections)-1]; got.heading != "Left for you" || !slices.Equal(got.lines, c.want) {
					t.Errorf("the pass's findings are %q; want %q left for the user", sections, c.want)
				}
			})
		}
	}
}

// The summary takes each finding as the author judged it: its severity, with the
// reviewer's beside it when they differ, and only the labels the author kept.
func TestPassSummaryTakesTheAuthorsJudgement(t *testing.T) {
	b := &summaryRecords{t: t}
	first := b.review(wholePR(1, claude), fixed(SeverityMustFix, "a nil map"),
		testFinding{Finding: Finding{Severity: SeverityFixLater, PreExisting: true, Title: "a long function"}})
	second := b.review(sinceLast(2, claude),
		testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "another nil map", Repeats: first[0]}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "a missing index"}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Flipped: true, Title: "a race"}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Flipped: true, Title: "a breaking rename"}})
	judge := func(finding string, judged FindingOutcome) {
		b.rs.judge(t, "2026-12-01 12:00", finding, judged)
	}
	judge(first[1], FindingOutcome{Kind: OutcomeProposal, Handling: worker.Handling{Proposal: "013-split-it.md", Why: "its fix would take the PR past 1000 lines"}, Verdict: VerdictAgree, Severity: SeverityFixLater})
	judge(second[0], FindingOutcome{Kind: OutcomeFixed, Handling: worker.Handling{Commits: inCommits("def5678").Commits, LeftUndone: worker.LeftUndone{Why: "also in the importer"}}, Verdict: VerdictAgree, Severity: SeverityNitpick})
	judge(second[1], FindingOutcome{Kind: OutcomeLeftForUser, Verdict: VerdictDisagree, Severity: SeverityDisputed})
	judge(second[2], FindingOutcome{Kind: OutcomeLeftForUser, Handling: worker.Handling{Why: "verdict changed since review 1"}, Verdict: VerdictDisagree, Severity: SeverityDisputed, Flipped: true})
	judge(second[3], FindingOutcome{Kind: OutcomeLeftForUser, Handling: worker.Handling{Why: "its fix would cross criterion 2"}, Verdict: VerdictAgree, Severity: SeverityMustFix})
	want := "## Automated review\n\n2 automated reviews ran before this PR was ready for you. Each was by a Claude reviewer. Review 1 read the whole PR, and the other only the commits since the last finished review. The last came back clean.\n\n" +
		"**Fixed**\n- [must fix] a nil map (abc1234)\n- [nitpick; its reviewer said must fix] another nil map (def5678)\n\n" +
		"**Left for later**\n- a long function — its fix would take the PR past 1000 lines\n\n" +
		"**Left for you**\n- [nitpick; its reviewer said must fix] another nil map — also in the importer\n- [disputed; its reviewer said must fix] a missing index — disputed\n- [disputed; its reviewer said must fix] a race — disputed, reviews disagreed about it\n- a breaking rename — its fix would cross criterion 2\n"
	if got, err := passFrom(b.rs, 1, false).summary("main"); err != nil || got != want {
		t.Errorf("summary = %v\n%s\nwant\n%s", err, got, want)
	}
}

// A defect both reviewers raised is one line, which names them both, with the
// severities they gave when the author's differs from either.
func TestPassSummaryShowsAMatchedDefectOnce(t *testing.T) {
	b := &summaryRecords{t: t}
	lower := fixed(SeverityNitpick, "a slow scan").by(claude)
	lower.Finding.Severity = SeverityShouldFix
	rename := func(reviewer string, given Severity) testFinding {
		f := handled(Finding{Severity: SeverityMustFix, Title: "a rename"}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"}).by(reviewer)
		f.Finding.Severity = given
		return f
	}
	b.review(wholePR(1, claude, codex), fixed(SeverityMustFix, "a nil map").by(claude), lower,
		fixed(SeverityMustFix, "a panic on start").by(codex).sameAs(1), fixed(SeverityNitpick, "a full scan").by(codex).sameAs(2),
		fixed(SeverityNitpick, "a name").by(codex), fixed(SeverityNitpick, "that name again").by(codex).sameAs(5),
		rename(claude, SeverityMustFix), rename(codex, SeverityShouldFix).sameAs(7))
	want := []summarySection{{"Fixed", []string{
		"[must fix] a nil map, raised by the Claude reviewer and Codex (abc1234)",
		"[nitpick; its reviewers said nitpick and should fix] a slow scan, raised by the Claude reviewer and Codex (abc1234)",
		"[nitpick] a name (abc1234)",
	}}, {"Left for you", []string{
		"[must fix; its reviewers said must fix and should fix] a rename, raised by the Claude reviewer and Codex — its fix is large",
	}}}
	got, err := reviewPass{reviews: recordedReviews(b.rs)}.findings("main")
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the pass's findings are %q, %v; want %q", got, err, want)
	}
}

// A defect whose findings repeat two earlier ones of the pass has one line. It's the
// line of the latest finding that settled something, for a later repeat of any of
// them too.
func TestPassSummaryShowsADefectThatRepeatsTwoOnce(t *testing.T) {
	const crossing = "its fix would cross criterion 2"
	left := func(title string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Title: title}, OutcomeLeftForUser, worker.Handling{Why: crossing})
	}
	again := func(title, repeats string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Title: title, Repeats: repeats}, OutcomeFixed, inCommits("def5678"))
	}
	stillOpen := func(title, repeats string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Title: title, Repeats: repeats}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1})
	}
	for name, c := range map[string]struct {
		first  []testFinding                        // review 1
		second func(earlier []string) []testFinding // review 2, whose two findings are matched
		third  func(second []string) []testFinding  // review 3, or nil
		want   []summarySection
	}{
		"fixed": {[]testFinding{fixed(SeverityMustFix, "a leak"), left("a slow close")},
			func(earlier []string) []testFinding {
				return []testFinding{again("the leak", earlier[0]), again("the close", earlier[1])}
			}, nil,
			[]summarySection{{"Fixed", []string{"[must fix] the leak (def5678)"}}}},
		"still open from both": {[]testFinding{left("a leak"), left("a slow close")},
			func(earlier []string) []testFinding {
				return []testFinding{stillOpen("the leak", earlier[0]), stillOpen("the close", earlier[1])}
			}, nil,
			[]summarySection{{"Left for you", []string{"a slow close — " + crossing}}}},
		"still open from one, when the other was fixed": {[]testFinding{left("a slow close"), fixed(SeverityMustFix, "a leak")},
			func(earlier []string) []testFinding {
				return []testFinding{stillOpen("the close", earlier[0]), stillOpen("the leak", earlier[1])}
			}, nil,
			[]summarySection{{"Left for you", []string{"a slow close — " + crossing}}}},
		"still open, then fixed": {[]testFinding{left("a leak"), left("a slow close")},
			func(earlier []string) []testFinding {
				return []testFinding{stillOpen("the leak", earlier[0]), stillOpen("the close", earlier[1])}
			},
			func(second []string) []testFinding { return []testFinding{again("that leak", second[1])} },
			[]summarySection{{"Fixed", []string{"[must fix] that leak (def5678)"}}}},
	} {
		t.Run(name, func(t *testing.T) {
			b := &summaryRecords{t: t}
			second := c.second(b.review(wholePR(1, claude, codex), c.first...))
			second[1] = second[1].sameAs(1)
			ids := b.review(sinceLast(2, claude, codex), second...)
			if c.third != nil {
				b.review(sinceLast(3, claude, codex), c.third(ids)...)
			}
			got, err := reviewPass{reviews: recordedReviews(b.rs)}.findings("main")
			if err != nil || !reflect.DeepEqual(got, c.want) {
				t.Errorf("the pass's findings are %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

// A pass ends once each of its findings has an outcome, so a summary of one
// that hasn't fails. So does one of an outcome recorded in words, whose parts
// crew can't tell.
func TestPassSummaryRefusals(t *testing.T) {
	b := &summaryRecords{t: t}
	b.review(wholePR(1, claude), testFinding{Finding{Severity: SeverityMustFix, Title: "a nil map"}, "", ""})
	b.review(sinceLast(2, claude), testFinding{Finding{Severity: SeverityMustFix, Title: "a race"}, "fixed in abc1234", ""})
	for first, want := range map[int]string{
		1: "finding 1.1 has no outcome recorded yet",
		2: "finding 2.1 has its outcome recorded only in words",
	} {
		if _, err := passFrom(b.rs, first, false).summary("main"); err == nil || err.Error() != want {
			t.Errorf("summary from review %d: %v, want %s", first, err, want)
		}
	}
}
