package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A round maker makes the task's next review round through one of the four
// commands that write rounds, setting up what that command reads on GitHub
// first.
type roundMaker struct {
	name string
	make func(t *testing.T, f testCrew) (string, error)
}

// roundsOfEveryKind make seven rounds, one of each kind crew writes:
//  1. crew feedback: a review, an inline comment and a conversation comment of
//     the user's;
//  2. crew feedback: only the user's `crew review` comment;
//  3. crew review;
//  4. crew ci-fix: red CI on aaaa111;
//  5. crew catch-up: a conflict with main's tip on origin;
//  6. crew feedback: the user's reply in an inline thread, whose line has gone,
//     beside a collaborator's comment, which is the user's to answer;
//  7. crew ci-fix: red CI on bbbb222, which crew ci-summary then says the
//     branch didn't cause.
var roundsOfEveryKind = []roundMaker{
	{"crew feedback", func(t *testing.T, f testCrew) (string, error) {
		f.fakes.gh.Reviews = []fakeComment{{ID: 900, Login: "me", State: "CHANGES_REQUESTED", Body: "Please split this."}}
		f.fakes.gh.Inline = []fakeComment{{ID: 111, Login: "me", Path: "src/search.ts", Line: 42, Body: "Rename `f`."}}
		f.fakes.gh.Comments = []fakeComment{{ID: 115, Login: "me", Body: "Also keep the cutover dates as they are.\r\nThanks."}}
		return f.feedback(t)
	}},
	{"crew feedback, of a review request alone", func(t *testing.T, f testCrew) (string, error) {
		f.fakes.gh.Reviews, f.fakes.gh.Inline = nil, nil
		f.fakes.gh.Comments = []fakeComment{{ID: 116, Login: "me", Body: "crew review"}}
		return f.feedback(t)
	}},
	{"crew review", func(t *testing.T, f testCrew) (string, error) {
		return f.runs(t, cmdReview, testTask)
	}},
	{"crew ci-fix", func(t *testing.T, f testCrew) (string, error) {
		f.fakes.gh.PRs[0].Head, f.fakes.gh.PRs[0].Failed = "aaaa1111aaaa", []string{"test", "lint"}
		return f.runs(t, cmdCIFix, testTask)
	}},
	{"crew catch-up", func(t *testing.T, f testCrew) (string, error) {
		f.fakes.gh.PRs[0].Mergeable = "CONFLICTING"
		f.pushFromElsewhere(t, "main", "README.md", "moved on\n")
		return f.runs(t, cmdCatchUp, testTask)
	}},
	{"crew feedback, beside a collaborator's comment", func(t *testing.T, f testCrew) (string, error) {
		f.fakes.gh.Reviews = nil
		f.fakes.gh.Inline = []fakeComment{{ID: 132, Login: "me", Path: "src/search.ts", OriginalLine: 40, InReplyTo: 111, Body: "Still `f` here."}}
		f.fakes.gh.Comments = []fakeComment{{ID: 140, Login: "bob", Collaborator: true, Body: "Why not B?"}}
		return f.feedback(t)
	}},
	{"crew ci-fix, then crew ci-summary --not-the-branch", func(t *testing.T, f testCrew) (string, error) {
		f.fakes.gh.PRs[0].Head, f.fakes.gh.PRs[0].Failed = "bbbb2222bbbb", []string{"e2e"}
		said, err := f.runs(t, cmdCIFix, testTask)
		if err != nil {
			return said, err
		}
		summary := filepath.Join(t.TempDir(), "ci.md")
		if err := os.WriteFile(summary, []byte("A flaky test.\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		summarized, err := f.runs(t, cmdCISummary, "--not-the-branch", testTask, "bbbb222", summary)
		return said + summarized, err
	}},
}

// roundsTask is a task whose open PR, #12, its worker has handed over: what
// all four commands write rounds for, under ## Review rounds, as the task
// template has it. Its worker is busy, so crew review leaves its round for
// crew tick to send.
func roundsTask(t *testing.T, f testCrew) Task {
	t.Helper()
	f.fakes.gh.Login = "me"
	f.fakes.gh.PRs = []fakePR{prOpen()}
	f.fakes.claude.Jobs = []fakeJob{{ID: "w1", SessionID: "w1-session", State: "working", Status: "busy", Open: true}}
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	insertSection(t, task, "## Review rounds\n\n")
	return task
}

// insertSection writes text into the task before its Log.
func insertSection(t *testing.T, task Task, text string) {
	t.Helper()
	ls, err := task.read()
	if err != nil {
		t.Fatal(err)
	}
	if err := task.writeLines(insertBefore(ls, "## Log", text)); err != nil {
		t.Fatal(err)
	}
}

// feedback runs crew feedback on the task, reading every comment on the PR.
func (f testCrew) feedback(t *testing.T) (string, error) {
	return f.runs(t, cmdFeedback, testTask, "--since", "2026-09-25T00:00:00Z")
}

// runs runs a crew command as its process would, and gives back what it said
// and its error.
func (f testCrew) runs(t *testing.T, cmd func(*Crew, []string) error, args ...string) (string, error) {
	t.Helper()
	said := watchTerminal(t)
	err := cmd(f.Crew, args)
	out := said()
	f.unlock()
	return out, err
}

// originMain is main's tip on origin, as a round names it.
func (f testCrew) originMain(t *testing.T) string {
	t.Helper()
	sha, err := git(f.repo, "ls-remote", "origin", "refs/heads/main")
	if err != nil {
		t.Fatal(err)
	}
	return shortSHA(sha)
}

// What crew decides from the rounds the four commands write, as main reads
// them from the task file's text: the same when a run stops after it records
// its round, and the next writes it.
func TestRoundsOfEveryKindReadBack(t *testing.T) {
	t.Run("every run finishes", func(t *testing.T) { roundsOfEveryKindReadBack(t, false) })
	t.Run("round 1's run stops after its record", func(t *testing.T) { roundsOfEveryKindReadBack(t, true) })
}

func roundsOfEveryKindReadBack(t *testing.T, stop bool) {
	f := newTestCrew(t, "git")
	f.setting(t, "MAX_REVIEW_ROUNDS=3")
	task := roundsTask(t, f)
	start := time.Now().Truncate(time.Minute)
	var said []string
	for i, r := range roundsOfEveryKind {
		if stop && i == 0 {
			stopAt(t, 2, new(int))
		}
		out, err := r.make(t, f)
		if stop && i == 0 {
			rename = os.Rename
			if task.Get("review_rounds") != "" || len(roundRecords(t, task)) != 1 {
				t.Fatalf("round 1's run wrote review_rounds %q, want it stopped after the round's record", task.Get("review_rounds"))
			}
		} else if err != nil {
			t.Fatalf("%s: %v\n%s", r.name, err, out)
		}
		said = append(said, out)
	}

	if got := task.Get("review_rounds"); got != "7" {
		t.Fatalf("review_rounds is %s, want 7", got)
	}
	rounds := task.ReviewRounds()
	var numbers []int
	for _, r := range rounds {
		numbers = append(numbers, r.Number)
		if r.At.Before(start) || r.At.After(time.Now()) {
			t.Errorf("round %d is at %s, want the minute it was written", r.Number, r.At)
		}
	}
	if want := []int{1, 2, 3, 4, 5, 6, 7}; !slices.Equal(numbers, want) {
		t.Errorf("the rounds are %v, want %v", numbers, want)
	}
	comments := map[int][]RoundComment{
		1: {
			{"review 900 (changes_requested)", "Please split this."},
			{"`src/search.ts:42` — comment 111 — [link](u111)", "Rename `f`."},
			{"comment 115 — [link](u115)", "Also keep the cutover dates as they are.\nThanks."},
		},
		6: {{"`src/search.ts:40` — comment 132 (in thread 111) — [link](u132)", "Still `f` here."}},
	}
	for _, r := range rounds {
		if !slices.Equal(r.Comments, comments[r.Number]) {
			t.Errorf("round %d's comments are %q, want %q", r.Number, r.Comments, comments[r.Number])
		}
	}

	// crew stats, and the MAX_REVIEW_ROUNDS warning: rounds 1, 2, 3 and 6 hold
	// the user's feedback, a request alone among it; 4, 5 and 7 only crew's
	// reports.
	if s := statsOf(task, history{}); s.rounds != 4 || s.comments != 4 {
		t.Errorf("crew stats counts %d rounds of feedback and %d comments, want 4 and 4", s.rounds, s.comments)
	}
	if want := "001-task has had 4 rounds of review (MAX_REVIEW_ROUNDS=3)"; !strings.Contains(said[5], want) {
		t.Errorf("round 6's crew feedback said %q, want the warning %q", said[5], want)
	}

	// crew ci-fix and crew catch-up: what they reported, and the CI rounds that
	// count toward MAX_CI_FIXES.
	if got := task.CIFailures(); !slices.Equal(got, []string{"aaaa111", "bbbb222"}) {
		t.Errorf("the red CI reported is on %v, want aaaa111 and bbbb222", got)
	}
	if got := task.CIFixes(); got != 1 {
		t.Errorf("%d CI rounds count toward MAX_CI_FIXES, want 1: the branch didn't cause bbbb222's", got)
	}
	conflictAt := f.originMain(t)
	if !task.ConflictReported(conflictAt) || task.ConflictReported("0000000") {
		t.Errorf("the conflict at %s is reported: %v; want only it reported", conflictAt, task.ConflictReported(conflictAt))
	}

	// The misses agent and crew review-eval, once the task has merged after an
	// automated review that came before its rounds.
	mergedAfterAReview(t, task)
	var after []string
	for _, cm := range task.CommentsAfterReview() {
		after = append(after, fmt.Sprintf("round %d: %s", cm.Round, cm.Comment.Item))
	}
	want := []string{
		"round 1: review 900 (changes_requested)",
		"round 1: `src/search.ts:42` — comment 111 — [link](u111)",
		"round 1: comment 115 — [link](u115)",
		"round 6: `src/search.ts:40` — comment 132 (in thread 111) — [link](u132)",
	}
	if !slices.Equal(after, want) {
		t.Errorf("the misses agent gets %q, want %q", after, want)
	}
	var cases []string
	for _, c := range evalCases([]Task{task}) {
		cases = append(cases, c.id+": "+c.miss)
	}
	want = []string{
		"001-task/round-1/review-900: Please split this.",
		"001-task/round-1/comment-111: On `src/search.ts:42`: Rename `f`.",
		"001-task/round-1/comment-115: Also keep the cutover dates as they are.\nThanks.",
		"001-task/round-6/comment-132: On `src/search.ts:40`: Still `f` here.",
	}
	if !slices.Equal(cases, want) {
		t.Errorf("crew review-eval's cases are %q, want %q", cases, want)
	}
}

// mergedAfterAReview marks the task merged, with one automated review, of a
// range crew can read, before its rounds.
func mergedAfterAReview(t *testing.T, task Task) {
	t.Helper()
	if err := task.Set("status", "merged"); err != nil {
		t.Fatal(err)
	}
	insertSection(t, task, "## Automated reviews\n\n### Automated review 1 — 2026-09-01 10:00\n\n"+
		"- Range: `aaaaaaa..bbbbbbb`, 2 commits on `b` since `main` (fork point `aaaaaaa`)\n- Reviewers: Claude reviewer\n\nNo findings.\n\n")
}
