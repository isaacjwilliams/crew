package main

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestAutomatedReviewRecordRefusals(t *testing.T) {
	const commits = `"from":"1111111","fork":"0000000","head":"2222222"`
	checkPayloadRefusals(t, map[string]string{
		`"automated_review":{"number":0,` + commits + `,"reviewers":["claude"],"finding_count":0}`:                                       "an automated_review record needs its number",
		`"automated_review":{"number":1,"from":"","fork":"0000000","head":"2222222","reviewers":["claude"],"finding_count":0}`:           "an automated_review record needs the commits it read: from, fork point and head",
		`"automated_review":{"number":1,"from":"1111111","fork":"","head":"2222222","reviewers":["claude"],"finding_count":0}`:           "an automated_review record needs the commits it read: from, fork point and head",
		`"automated_review":{"number":1,"from":"1111111","fork":"0000000","head":"","reviewers":["claude"],"finding_count":0}`:           "an automated_review record needs the commits it read: from, fork point and head",
		`"automated_review":{"number":1,` + commits + `,"reviewers":[],"finding_count":0}`:                                               "an automated_review record needs the reviewers that ran it",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude"],"finding_count":-1}`:                                      "an automated_review record can't have fewer than no findings",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","gpt"],"finding_count":0}`:                                 "'gpt' isn't a reviewer crew knows: give claude or codex",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude"],"failed":["codex"],"finding_count":0}`:                    "'codex' failed but isn't among the reviewers that ran it (claude)",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude"],"finding_count":0,"replaces":"aaaaaaaa"}`:                 "it names aaaaaaaa, which no line adds as an automated review",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","codex"],"failed":["gpt"],"finding_count":0}`:              "'gpt' isn't a reviewer crew knows: give claude or codex",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","codex"],"failed":["claude"],"finding_count":0,"x":1}`:     `not a record crew can read: json: unknown field "x"`,
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","codex"],"rounds":-1,"finding_count":0}`:                   "an automated_review record can't have fewer than no rounds",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude"],"rounds":1,"finding_count":0}`:                            "an automated_review record has rounds only when both reviewers ran it and reported",
		`"automated_review":{"number":1,` + commits + `,"reviewers":["claude","codex"],"failed":["codex"],"rounds":1,"finding_count":0}`: "an automated_review record has rounds only when both reviewers ran it and reported",
	})
}

// crew migrate records a review whose Range line it couldn't read with none
// of the commits it read.
func TestAutomatedReviewRecordWithNoRange(t *testing.T) {
	if err := (&AutomatedReview{Number: 1, Reviewers: []string{"claude"}}).check(); err != nil {
		t.Errorf("a review with no range: %v", err)
	}
}

// A review written before crew recorded reviews, and its findings' reasoning.
const textReview = "### Automated review 1 — 2026-11-20 09:00\n" +
	"- Range: `1111111..2222222`, 2 commits on `b` since `main` (fork point `1111111`)\n" +
	"- Reviewers: Claude reviewer\n\n" +
	"#### 1. [should fix] a slow scan — `a.go:3`\n" +
	"It reads every row to find one.\n" +
	"- Agreed severity: should fix\n" +
	"- Outcome: fixed in 3333333\n"

// crew show lists the reviews recorded through crew at the top of Automated
// reviews, and keeps every review's text below as it's written: one from
// before crew recorded reviews, and the reasoning of one it recorded.
func TestTaskWithRecordsReviews(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	fork, from, head := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	recordedText := "### Automated review 2 — 2026-11-25 10:00\n" +
		"- Range: `bbbbbbb..ccccccc`, 1 commit on `b` since review 1 (fork point `aaaaaaa`)\n" +
		"- Reviewers: Claude reviewer and Codex (failed: timed out)\n\n" +
		"#### 1. [must fix] a nil map — `b.go:7`\n" +
		"It panics on the first write.\n" +
		"- Agreed severity: must fix\n" +
		"- Outcome: fixed in abc1234\n"
	file := "# A\n\n## Automated reviews\n<!-- Reviews. -->\n\n" + textReview + "\n" + recordedText + "\n## Log\n- x\n"
	task := learnTask(t, file)
	if got, _ := taskWithRecords(task.Path); got != file {
		t.Errorf("taskWithRecords of a task with no review records =\n%s\nwant the file as it is", got)
	}
	if err := task.AddRecords(
		Record{ID: "r2", At: at, By: "crew automated-review", Payload: &AutomatedReview{Number: 2, From: from, Fork: fork, Head: head, Reviewers: []string{"claude", "codex"}, Failed: []string{"codex"}, FindingCount: 4}},
		Record{ID: "f1", At: at, By: "crew finding", Payload: &Finding{Review: "r2", Number: 1, Title: "a nil map", Severity: SeverityMustFix}},
		Record{ID: "f2", At: at, By: "crew finding", Payload: &Finding{Review: "r2", Number: 2, Title: "an old race", Severity: SeverityShouldFix, Split: true, PreExisting: true}},
		Record{ID: "f3", At: at, By: "crew finding", Payload: &Finding{Review: "r2", Number: 3, Title: "a name", Severity: SeverityNitpick}},
		Record{ID: "o1", At: at, By: "crew outcome", Payload: &FindingOutcome{Finding: "f1", Kind: OutcomeFixed, Text: "fixed in abc1234"}},
		Record{ID: "o2", At: at, By: "crew outcome", Payload: &FindingOutcome{Finding: "f2", Kind: OutcomeLeftForUser, Text: "left for the user: pre-existing, a day's work"}},
		Record{ID: "d2", At: at, By: "crew user-decided", Payload: &UserDecided{Finding: "f2", Decision: "leave it for now"}},
		Record{ID: "r3", At: at.Add(time.Hour), By: "crew automated-review", Payload: &AutomatedReview{Number: 3, From: head, Fork: fork, Head: head, Reviewers: []string{"claude"}}},
	); err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Automated reviews\n<!-- Reviews. -->\nRecorded through crew:\n" +
		"- Review 2, 2026-11-25 10:00: `bbbbbbbbbbbb..cccccccccccc` (fork point `aaaaaaaaaaaa`), by claude and codex (codex didn't report)\n" +
		"  - 2.1 [must fix] a nil map: fixed in abc1234\n" +
		"  - 2.2 [split: held at pre-existing: should fix] an old race: left for the user: pre-existing, a day's work\n" +
		"    - the user decided: leave it for now\n" +
		"  - 2.3 [nitpick] a name: no outcome yet\n" +
		"  - 1 of its 4 findings not recorded yet\n" +
		"- Review 3, 2026-11-25 11:00: `cccccccccccc..cccccccccccc` (fork point `aaaaaaaaaaaa`), by claude\n" +
		"  - no findings\n\n" +
		textReview + "\n" + recordedText + "\n## Log\n- x\n"
	if got, err := taskWithRecords(task.Path); err != nil || got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}
}

// A finding's line shows the severity and labels the author gave it, with the
// reviewer's beside them when they differ.
func TestReviewLinesShowTheAuthorsSeverity(t *testing.T) {
	var rs testRecords
	review := AutomatedReview{Number: 1, From: "f0", Fork: "f0", Head: "h1", Reviewers: []string{reviewerClaude}}
	ids := rs.review(t, "2026-12-01 10:00", review,
		testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "a nil map"}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Flipped: true, Title: "a race"}},
		testFinding{Finding: Finding{Severity: SeverityShouldFix, PreExisting: true, Title: "a leak"}},
		testFinding{Finding: Finding{Severity: SeverityNitpick, Title: "a name"}})
	at := "2026-12-01 11:00"
	rs.judge(t, at, ids[0], FindingOutcome{Kind: OutcomeLeftForUser, Verdict: VerdictDisagree, Severity: SeverityDisputed})
	rs.judge(t, at, ids[1], FindingOutcome{Kind: OutcomeLeftForUser, Verdict: VerdictDisagree, Severity: SeverityDisputed, Flipped: true})
	rs.judge(t, at, ids[2], FindingOutcome{Kind: OutcomeFixed, Handling: inCommits("abc1234"), Verdict: VerdictAgree, Severity: SeverityShouldFix})
	rs.judge(t, at, ids[3], FindingOutcome{Kind: OutcomeFixed, Handling: inCommits("abc1234"), Verdict: VerdictAgree, Severity: SeverityNitpick})
	want := []string{
		"  - 1.1 [disputed; its reviewer said must fix] a nil map: left for the user",
		"  - 1.2 [flipped: disputed; its reviewer said flipped: must fix] a race: left for the user",
		"  - 1.3 [should fix; its reviewer said pre-existing: should fix] a leak: fixed in abc1234",
		"  - 1.4 [nitpick] a name: fixed in abc1234",
	}
	if got := reviewLines(reviewRecords(rs))[1:]; !slices.Equal(got, want) {
		t.Errorf("reviewLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A review the driver ran has no text in the task file, so its lines hold what
// Codex's runs cost and each finding as its reviewer wrote it.
func TestReviewLinesShowAReviewersWords(t *testing.T) {
	var rs testRecords
	rs.review(t, "2026-12-01 10:00", AutomatedReview{Number: 1, From: "f0", Fork: "f0", Head: "h1", Reviewers: reviewers,
		CodexRuns: []worker.CodexRun{{Cost: "9 tokens", Failed: "crew can't take it:\nno title"}, {Cost: "12 tokens"}}},
		testFinding{Finding: Finding{Severity: SeverityMustFix, Title: "a nil map", Reviewer: reviewerCodex, Place: "b.go:7", Text: "It panics.\n\n## Fix\nMake it."}},
		testFinding{Finding: Finding{Severity: SeverityNitpick, Title: "a long name", Reviewer: reviewerClaude, Text: "It wraps."}})
	want := []string{
		"  - a run of Codex cost: 9 tokens; its report wasn't taken: crew can't take it: no title",
		"  - a run of Codex cost: 12 tokens",
		"  - 1.1 [must fix] a nil map: no outcome yet",
		"    - codex, at b.go:7:",
		"      > It panics.",
		"      > ",
		"      > ## Fix",
		"      > Make it.",
		"  - 1.2 [nitpick] a long name: no outcome yet",
		"    - claude:",
		"      > It wraps.",
	}
	if got := reviewLines(reviewRecords(rs))[1:]; !slices.Equal(got, want) {
		t.Errorf("reviewLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A defect both reviewers raised is listed once, with what each of them wrote and
// what the user decided on either.
func TestReviewLinesShowAMatchedDefectOnce(t *testing.T) {
	var rs testRecords
	first := fixed(SeverityMustFix, "a nil map")
	first.Reviewer, first.Place, first.Text = reviewerClaude, "b.go:7", "It panics."
	other := fixed(SeverityMustFix, "a panic on start")
	other.Reviewer, other.Text, other.decision = reviewerCodex, "The map is nil.", "fix it"
	other.Finding.Severity = SeverityShouldFix
	rs.review(t, "2026-12-01 10:00", AutomatedReview{Number: 1, Reviewers: reviewers}, first, other.sameAs(1))
	want := []string{
		"  - 1.1 [must fix; its reviewers said must fix and should fix] a nil map: fixed in abc1234",
		"    - claude, at b.go:7:",
		"      > It panics.",
		"    - codex, as 1.2 [should fix] a panic on start:",
		"      > The map is nil.",
		"    - the user decided: fix it",
	}
	if got := reviewLines(reviewRecords(rs))[1:]; !slices.Equal(got, want) {
		t.Errorf("reviewLines =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The driver records a decision on each of the findings matched as one defect. The
// defect shows it once.
func TestReviewLinesShowAMatchedDefectsDecisionOnce(t *testing.T) {
	var rs testRecords
	first, other := fixed(SeverityMustFix, "a nil map"), fixed(SeverityMustFix, "a panic on start")
	first.decision, other.decision = "fix it", "fix it"
	rs.review(t, "2026-12-01 10:00", AutomatedReview{Number: 1, Reviewers: reviewers}, first, other.sameAs(1))
	lines := strings.Join(reviewLines(reviewRecords(rs)), "\n")
	if n := strings.Count(lines, "the user decided: fix it"); n != 1 {
		t.Errorf("reviewLines show the decision %d times, want once:\n%s", n, lines)
	}
}

// When crew can't read a task's records, crew show still prints the whole task,
// and says so under Automated reviews.
func TestTaskWithRecordsUnreadableReviews(t *testing.T) {
	task := learnTask(t, "# A\n\n## Automated reviews\n\n"+textReview+"\n## Log\n- x\n")
	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	got, err := taskWithRecords(task.Path)
	want := "## Automated reviews\ncrew can't read the automated reviews recorded through crew: 001-a.records.jsonl:1: not a record crew can read"
	if err != nil || !strings.Contains(got, want) || !strings.Contains(got, textReview) || !strings.HasSuffix(got, "## Log\n- x\n") {
		t.Errorf("taskWithRecords with an unreadable records file =\n%s\nwant the whole task, saying under Automated reviews\n%s", got, want)
	}
}

// skillTakesClaudeReported is how SKILL.md step 2 tells, from a review's line
// in crew show, whether the Claude reviewer reported. skillReported is that
// rule.
const skillTakesClaudeReported = "its line doesn't end in a `(… didn't report)` that names `claude`"

func skillReported(line string) bool {
	failed, ok := strings.CutSuffix(line[strings.LastIndex(line, " (")+1:], " didn't report)")
	return !ok || !strings.Contains(failed, "claude")
}

// The pr-review skill reads whether the Claude reviewer reported from the
// review's line in crew show, whichever reviewers failed.
func TestSkillReadsWhetherClaudeReported(t *testing.T) {
	b, err := os.ReadFile("../../.claude/skills/pr-review/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), skillTakesClaudeReported) {
		t.Errorf("SKILL.md step 2 doesn't say %q", skillTakesClaudeReported)
	}
	commit := strings.Repeat("a", 40)
	for _, failed := range [][]string{nil, {"claude"}, {"codex"}, {"claude", "codex"}, {"codex", "claude"}} {
		r := &AutomatedReview{Number: 1, From: commit, Fork: commit, Head: commit, Reviewers: []string{"claude", "codex"}, Failed: failed}
		line := reviewLines(reviewRecords([]Record{{ID: "r1", By: "crew automated-review", Payload: r}}))[0]
		if skillReported(line) != r.ClaudeReported() {
			t.Errorf("failed %q: the skill reads %q as Claude reported %v, want %v", failed, line, skillReported(line), r.ClaudeReported())
		}
	}
}

// The misses agent reads each finding in its reviewer's words, where misses.md sends
// it. A review Reviewing and AddressingReview recorded has them under its findings in
// crew show. An older one has them in the task file's text, which crew show prints
// below.
func TestTheMissesAgentReadsEachFindingsWords(t *testing.T) {
	f, task := taskToReview(t, "yes")
	wt := gitRepo{t, task.Worktree()}
	fork := wt.git("rev-parse", "origin/main")
	var older testRecords
	older.review(t, "2026-11-20 09:00", AutomatedReview{Number: 1, From: fork, Fork: fork, Head: fork, Reviewers: []string{reviewerClaude}},
		testFinding{Finding{Severity: SeverityShouldFix, Title: "a slow scan"}, "fixed in 3333333", ""})
	if err := task.AddRecords(older...); err != nil {
		t.Fatal(err)
	}
	if err := task.AppendToSection(reviewsHeading, textReview); err != nil {
		t.Fatal(err)
	}

	hides := worker.ReportedFinding{Title: "A comment hides the page", Severity: "should fix", Place: "page.go:4",
		Text: "An unclosed <!-- hides the rest.\n\n## Fix\nClose it."}
	f.codexRuns(codexReports(codexFound))
	f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(claudeFound, hides))))
	var fix string
	f.advanceOnce(t, task, takingTurns(t, func() string {
		fix = wt.commit("Expire the cache", "cache.go", "package a\n\n// Expires.\n")
		fixed := agrees(SeverityMustFix, OutcomeFixed, inCommits(fix))
		matched := fixed
		matched.SameAs = 1
		disputed := worker.Outcome{Verdict: string(VerdictDisagree), Severity: string(SeverityDisputed), Kind: string(OutcomeLeftForUser),
			Handling: worker.Handling{Why: "page.go:9 closes it"}}
		return returning(withOutcomes(fixed, disputed, matched))
	}))

	got, err := shownTask(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	const claudesLine = "- claude, at cache.go:1:"
	want := "  - 2.1 [must fix; its reviewers said must fix and pre-existing: should fix] The cache never expires: fixed in " + shortSHA(fix) + "\n" +
		"    " + claudesLine + "\n" +
		"      > It serves old results.\n" +
		"    - codex, at cache.go:1, as 2.3 [pre-existing: should fix] Stale entries [nitpick]:\n" +
		"      > must fix: entries outlive their data.\n" +
		"      > Earlier: new\n" +
		"  - 2.2 [disputed; its reviewer said should fix] A comment hides the page: left for the user: page.go:9 closes it\n" +
		"    - claude, at page.go:4:\n" +
		"      > An unclosed <!-- hides the rest.\n" +
		"      > \n" +
		"      > ## Fix\n" +
		"      > Close it.\n\n" +
		textReview
	if !strings.Contains(got, "  - 1.1 [should fix] a slow scan: fixed in 3333333\n- Review 2, ") || !strings.Contains(got, want) {
		t.Errorf("the task shows as\n%s\nwant review 1's finding with no reviewer named, then\n%s", got, want)
	}

	b, err := os.ReadFile("../../agents/misses.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, says := range []string{"as in `" + claudesLine + "`, the words are quoted there", "under `### Automated review <N>`"} {
		if !strings.Contains(string(b), says) {
			t.Errorf("misses.md doesn't say %q, where a finding's words are", says)
		}
	}
}
