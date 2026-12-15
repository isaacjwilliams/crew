package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// taskIn writes a task file named id in dir.
func taskIn(t *testing.T, dir, id, content string) Task {
	t.Helper()
	p := filepath.Join(dir, id+".md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return Task{Doc{p}}
}

// Round 1 comes before any review, round 2 only reports red CI, round 3
// follows review 1, which read the whole PR, and round 4 review 2, which read
// the commits after it.
const evalTask = "---\nstatus: merged\npr: https://github.com/o/r/pull/12\n---\n## Review rounds\n\n## Log\n"

// evalRounds are evalTask's rounds.
var evalRounds = []testRound{
	{"2026-11-10 09:00", Round{Number: 1, Comments: []UserComment{convo("4", "too early")}}},
	{"2026-11-10 10:30", Round{Number: 2, RedCI: RedCI{Head: "h1", Checks: []string{"test"}}}},
	{"2026-11-10 11:00", Round{Number: 3, Comments: []UserComment{
		{Kind: reviewSummary, ID: "7", State: "changes_requested", Text: "Two things."},
		{Kind: inlineComment, ID: "9", Path: "a.go", Line: 3, Thread: "2", URL: "u9", Text: "why a second reader?"},
	}}},
	{"2026-11-10 13:00", Round{Number: 4, Comments: []UserComment{convo("12", "name it for the domain")}}},
}

// evalReviews are evalTask's two reviews.
var evalReviews = []testReview{{"2026-11-10 10:00", nil, nil}, {"2026-11-10 12:00", nil, nil}}

func TestEvalCases(t *testing.T) {
	dir := filepath.Dir(learnTask(t, "").Path)
	fix := func(status Status) string {
		return "---\nstatus: " + string(status) + "\nkind: fix\nfixes: 010-merged\ntitle: Fix the race\n---\n## Goal\n> it raced\n\n## Log\n"
	}
	// crew migrate recorded 014's reviews from Range lines it couldn't read.
	noRange := recordRounds(t, taskIn(t, dir, "014-no-range", evalTask), evalRounds...)
	var rs testRecords
	rs.add(t, "2026-11-10 10:00", &AutomatedReview{Number: 1, Reviewers: []string{reviewerClaude}})
	rs.add(t, "2026-11-10 12:00", &AutomatedReview{Number: 2, Reviewers: []string{reviewerClaude}})
	if err := noRange.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	tasks := []Task{
		recordReviews(t, recordRounds(t, taskIn(t, dir, "010-merged", evalTask), evalRounds...), evalReviews...),
		taskIn(t, dir, "011-fix", fix(PROpen)),
		taskIn(t, dir, "012-fix-abandoned", fix(Abandoned)),
		recordReviews(t, recordRounds(t, taskIn(t, dir, "013-open", strings.Replace(evalTask, "status: merged", "status: pr-open", 1)), evalRounds...), evalReviews...),
		noRange,
		taskIn(t, dir, "015-fixes-unknown", strings.Replace(fix(Merged), "fixes: 010-merged", "fixes: unknown", 1)),
	}
	cases, err := evalCases(tasks)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cases {
		got = append(got, c.id+" "+c.review.Fork+".."+c.review.Head+": "+c.miss)
	}
	want := []string{
		"010-merged/round-3/review-7 f1..h1: Two things.",
		"010-merged/round-3/comment-9 f1..h1: On `a.go:3`: why a second reader?",
		"010-merged/round-4/comment-12 f1..h2: name it for the domain",
		"010-merged/fix-011-fix f1..h2: Fix the race\n\n> it raced",
	}
	if !slices.Equal(got, want) {
		t.Errorf("evalCases =\n%q\nwant\n%q", got, want)
	}
}

// Before crew migrate, review-eval can't read a merged task's reviews or
// rounds, so it refuses rather than judge fewer cases unsaid. It reads the
// reviews first, so the refusal comes from them; the rounds would fail the
// same way. The test owns SETUP's line that review-eval refuses before crew
// migrate.
func TestReviewEvalRefusesBeforeCrewMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: merged")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	err := cmdReviewEval(f.Crew, []string{"--project", "p"})
	if want := testTask + ": p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("crew review-eval before crew migrate = %v, want %q", err, want)
	}
	if len(f.fakes.claude.Calls) != 0 {
		t.Errorf("claude ran %v; want no review", f.fakes.claude.Calls)
	}
}

// The briefing gives the user's recorded decisions from before the review's
// day, and nothing typed under Decisions, whoever it names.
func TestEvalBriefing(t *testing.T) {
	task := learnTask(t, "---\nbase: main\n---\n"+
		"## Goal\n> Make search fast.\n\nRestatement: an assistant's words.\n\n"+
		"## Structure\nA cache package of its own.\n\n"+
		"## Decisions\n"+
		"- 2026-11-08 — Typed by hand (user)\n"+
		"- 2026-11-08 — Criterion 1 is a user check (user)\n\n"+
		"## Review rounds\n\n## Log\n")
	recordRounds(t, task,
		testRound{"2026-11-10 11:00", Round{Number: 1, Comments: []UserComment{convo("5", "an earlier point\non two lines")}}},
		testRound{"2026-11-10 13:00", Round{Number: 2, Comments: []UserComment{convo("6", "the miss itself")}}})
	day := func(d int) time.Time { return time.Date(2026, 11, d, 18, 0, 0, 0, time.Local) }
	if err := task.AddRecords(
		Record{ID: "aaaaaaaa", At: day(9), By: "crew decide", Payload: &Decided{"Cache per user", "user"}},
		Record{ID: "bbbbbbbb", At: day(9), By: "crew decide", Payload: &Decided{"Use Redis", "lead"}},
		Record{ID: "cccccccc", At: day(10), By: "crew decide", Payload: &Decided{"Cache per team after all", "user"}},
	); err != nil {
		t.Fatal(err)
	}
	at, _ := time.ParseInLocation(logTime, "2026-11-10 12:00", time.Local)
	review := AutomatedReview{Number: 1, At: at, Fork: "f1", Head: "h1"}
	got, err := evalBriefing(task, review, "/work/_eval", 2, "----- h1\nAdd a cache\n\n## Why\nIt was slow.\n----- h0\n# Start")
	if err != nil {
		t.Fatal(err)
	}

	if !strings.HasPrefix(got, "Code review\n") {
		t.Errorf("first line: %q", strings.SplitN(got, "\n", 2)[0])
	}
	var headings []string
	for _, l := range strings.Split(got, "\n") {
		if strings.HasPrefix(l, "## ") {
			headings = append(headings, l)
		}
	}
	if !slices.Equal(headings, briefingHeadings) {
		t.Errorf("headings %q, want %q", headings, briefingHeadings)
	}
	for _, in := range []string{
		"`f1..HEAD`, 2 commits from fork point `f1` on `main` to HEAD `h1`", "`/work/_eval`",
		"### The user's request\n\n> Make search fast.\n",
		"### The user's decisions\n\n- 2026-11-09 — Cache per user (user)\n\n",
		"### The user's review comments\n\n#### Round 1\n\n> an earlier point\n> on two lines\n",
		"### Commits\n\n----- h1\nAdd a cache\n\n#### Why\nIt was slow.\n----- h0\n#### Start",
	} {
		if !strings.Contains(got, in) {
			t.Errorf("briefing lacks %q:\n%s", in, got)
		}
	}
	// Nothing from after the review, nobody's words but the user's, and nothing
	// the briefing can't know as it was then.
	for _, out := range []string{"the miss itself", "Round 2", "Cache per team", "Redis", "Typed by hand", "Criterion 1", "Restatement", "A cache package", "### Pull request"} {
		if strings.Contains(got, out) {
			t.Errorf("briefing has %q:\n%s", out, got)
		}
	}
}

func TestParseJudgement(t *testing.T) {
	for answer, want := range map[string][2]string{
		"found\n#### 2. [should fix] A second reader of rounds — `a.go:3`": {"found", "#### 2. [should fix] A second reader of rounds — `a.go:3`"},
		"**Found.**\n\n> #### 1. [nitpick] Name — `b.go:1`\n":              {"found", "#### 1. [nitpick] Name — `b.go:1`"},
		"found: #### 1. [nitpick] Name":                                    {"found", "#### 1. [nitpick] Name"},
		"found—#### 1. [nitpick] Name":                                     {"found", "#### 1. [nitpick] Name"},
		"Missed\nnone":                                                     {"missed", ""},
		"missed":                                                           {"missed", ""},
		"not a review finding\nNone.":                                      {"not a review finding", ""},
	} {
		v, finding, ok := parseJudgement(answer)
		if !ok || string(v) != want[0] || finding != want[1] {
			t.Errorf("parseJudgement(%q) = %q, %q, %v; want %q, %q", answer, v, finding, ok, want[0], want[1])
		}
	}
	for _, answer := range []string{"", "foundation work", "I think it was found", "maybe"} {
		if v, _, ok := parseJudgement(answer); ok {
			t.Errorf("parseJudgement(%q) = %q, want no verdict", answer, v)
		}
	}
}

// The judge's not-a-finding list is the misses agent's not-a-miss list, in
// its words.
func TestNotAFindingIsTheMissesAgentsList(t *testing.T) {
	b, err := os.ReadFile("../../agents/misses.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, kind := range notAFinding {
		if !strings.Contains(string(b), "- "+kind+";") {
			t.Errorf("agents/misses.md has no not-a-miss item %q", kind)
		}
	}
}

func TestEvalReportAndComparison(t *testing.T) {
	result := func(id string, v verdict, detail string) evalResult {
		return evalResult{evalCase{id: id, review: AutomatedReview{Fork: "f1f1f1f1f1", Head: "h1h1h1h1h1"}, miss: "> " + id + "'s miss\n> more"}, v, detail}
	}
	before := []evalResult{
		result("1/round-1/comment-5", verdictMissed, ""),
		result("1/round-1/comment-6", verdictFound, "#### 1. [nitpick] x"),
		result("1/fix-2", verdictMissed, ""),
		result("3/round-2/review-8", verdictNotRun, "the reviewer exited with 1; see r.log"),
	}
	tested := evalSetup{rubric: "/h/rubric.md", rubricHash: "aaaa1111", reviewer: "/a/reviewer.md", reviewerHash: "bbbb2222", claude: "2.1.290"}
	at, _ := time.ParseInLocation(logTime, "2026-11-15 14:30", time.Local)
	report := evalReport("webapp", at, tested, "/h/logs/x", before, "")
	for _, line := range []string{
		"# Review eval of webapp, 2026-11-15 14:30\n",
		"- Rubric: `/h/rubric.md` (aaaa1111)\n- Reviewer: `/a/reviewer.md` (bbbb2222)\n- Claude Code: 2.1.290\n- Cases: all\n",
		"Found 1 of 3 misses. Not run: 1.\n",
		"- `1/round-1/comment-6` **found** — `f1f1f1f..h1h1h1h` — 1/round-1/comment-6's miss — #### 1. [nitpick] x\n",
		"- `1/fix-2` **missed** — `f1f1f1f..h1h1h1h` — 1/fix-2's miss\n",
	} {
		if !strings.Contains(report, line) {
			t.Errorf("report lacks %q:\n%s", line, report)
		}
	}

	prev, verdicts := parseEvalReport(report)
	if prev.rubricHash != "aaaa1111" || prev.reviewerHash != "bbbb2222" || prev.claude != "2.1.290" || len(verdicts) != 4 || verdicts["1/fix-2"] != verdictMissed {
		t.Fatalf("parseEvalReport = %+v, %q", prev, verdicts)
	}
	after := []evalResult{
		result("1/round-1/comment-5", verdictFound, "#### 2. [should fix] y"), // now found
		result("1/round-1/comment-6", verdictMissed, ""),                      // now missed
		result("1/fix-2", verdictMissed, ""),
		result("3/round-2/review-8", verdictFound, "z"), // didn't run before: not shared
		result("4/fix-5", verdictFound, "w"),            // new
	}
	now := tested
	now.rubricHash = "cccc3333"
	want := "Compared with the last full run, `2026-11-15-143000.md`: 1 now found, 1 now missed, of 3 shared case(s); 1 new case(s). " +
		"Since then: the rubric changed (aaaa1111 → cccc3333); the reviewer's prompt is the same; Claude Code is the same."
	if got := compareEvals("2026-11-15-143000.md", prev, verdicts, now, after); got != want {
		t.Errorf("compareEvals =\n%s\nwant\n%s", got, want)
	}
}

// A run narrowed by --task or --limit is a trial: the next run compares with
// the last run over every case instead.
func TestLastFullEvalSkipsPartialRuns(t *testing.T) {
	dir := t.TempDir()
	at, _ := time.ParseInLocation(logTime, "2026-11-15 14:30", time.Local)
	judged := []evalResult{{evalCase{id: "1/fix-2"}, verdictFound, "x"}}
	failed := []evalResult{{evalCase{id: "1/fix-2"}, verdictNotRun, "the reviewer exited with 1"}}
	full := evalSetup{rubricHash: "aaaa1111", reviewerHash: "bbbb2222", claude: "2.1.290"}
	trial, cut := full, full
	trial.selection = "--limit 1"
	cut.selection = "all, cut short: the project was paused"
	for name, run := range map[string]struct {
		setup   evalSetup
		results []evalResult
	}{
		"2026-11-14-090000.md": {full, judged},
		"2026-11-15-100000.md": {trial, judged},
		"2026-11-15-110000.md": {cut, judged},
		"2026-11-15-120000.md": {full, failed},
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(evalReport("webapp", at, run.setup, "/l", run.results, "")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	file, setup, verdicts, ok := lastFullEval(dir)
	if !ok || filepath.Base(file) != "2026-11-14-090000.md" || setup.selection != "" || verdicts["1/fix-2"] != verdictFound {
		t.Errorf("lastFullEval = %s, %+v, %v, %v", file, setup, verdicts, ok)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "2026-11-15-100000.md")); !strings.Contains(string(b), "- Cases: --limit 1\n") {
		t.Errorf("a trial's report doesn't say how it was narrowed:\n%s", b)
	}
	if _, _, _, ok := lastFullEval(t.TempDir()); ok {
		t.Error("lastFullEval found a report in an empty directory")
	}
}

func briefOrFail(t *testing.T, task Task, r AutomatedReview) []string {
	t.Helper()
	brief, err := briefBefore(task, r)
	if err != nil {
		t.Fatal(err)
	}
	return brief
}

// The judge gets the brief and what the user had said before the review, to
// tell a change of mind or a settled point from a miss.
func TestJudgePromptHasTheBrief(t *testing.T) {
	task := learnTask(t, "---\nbase: main\n---\n"+
		"## Goal\n> Make search fast.\n\n"+
		"## Structure\n<!-- a template's note -->\nA cache package of its own.\n\n"+
		"## Plan\n1. Add the cache.\n\n"+
		"## Constraints and conventions\n\n"+
		"## Out of scope\nEviction.\n\n"+
		"## Log\n")
	at, _ := time.ParseInLocation(logTime, "2026-11-10 12:00", time.Local)
	got := judgePrompt("On `a.go:3`: why?", briefOrFail(t, task, AutomatedReview{Number: 1, At: at}), "#### 1. [nitpick] x")
	for _, in := range []string{
		"## The miss\n\nOn `a.go:3`: why?\n",
		"## The brief, and what the user had said before the review\n\n### Structure\n\nA cache package of its own.\n\n### Plan\n\n1. Add the cache.\n\n### Out of scope\n\nEviction.\n\n### The user's request\n\n> Make search fast.\n",
		"## The report\n\n#### 1. [nitpick] x",
	} {
		if !strings.Contains(got, in) {
			t.Errorf("judge prompt lacks %q:\n%s", in, got)
		}
	}
	for _, out := range []string{"template's note", "### Constraints"} {
		if strings.Contains(got, out) {
			t.Errorf("judge prompt has %q:\n%s", out, got)
		}
	}
}

// A brief that says nothing about how settles points in its objective, its
// Context and its gates, so the judge gets those.
func TestJudgePromptHasTheObjectiveAndGates(t *testing.T) {
	task := learnTask(t, "---\nbase: main\n---\n"+
		"## Goal\n> Make search fast.\n\nObjective: search answers in under 50ms.\n\n"+
		"## Context\n- The user decided results may be a minute stale.\n\n"+
		"## Acceptance criteria\n- p95 under 50ms on the seed data.\n\n"+
		"## Size\nAbout 200 lines: search.\n\n"+
		"## Log\n")
	at, _ := time.ParseInLocation(logTime, "2026-11-10 12:00", time.Local)
	got := judgePrompt("On `a.go:3`: why?", briefOrFail(t, task, AutomatedReview{Number: 1, At: at}), "#### 1. [nitpick] x")
	want := "## The brief, and what the user had said before the review\n\n" +
		"### Objective\n\nObjective: search answers in under 50ms.\n\n" +
		"### Context\n\n- The user decided results may be a minute stale.\n\n" +
		"### Acceptance criteria\n\n- p95 under 50ms on the seed data.\n\n" +
		"### The user's request\n\n> Make search fast.\n"
	if !strings.Contains(got, want) {
		t.Errorf("judge prompt lacks %q:\n%s", want, got)
	}
}

// A review-eval call that exits non-zero is reported with its exit status and
// log.
func TestKeptAnswerNamesTheExitOfAFailedCall(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.claude.CallExit = 3
	out := filepath.Join(t.TempDir(), "reviewer.md")
	_, err := f.keptAnswer(f.claudeAgent(sessionLimit), agent.Spec{Prompt: "Review.", Group: proc.Group{Dir: t.TempDir()}}, out, "the reviewer")
	if want := "the reviewer exited with 3; see reviewer.log"; err == nil || err.Error() != want {
		t.Errorf("error = %v; want %q", err, want)
	}
}

// A review-eval call that runs past its limit is reported as timed out.
func TestKeptAnswerSaysACallTimedOut(t *testing.T) {
	f := newTestCrew(t, "git")
	shorten(t, &sessionLimit, 50*time.Millisecond)
	f.fakes.hang("claude", "-p")
	defer quietStops()()
	out := filepath.Join(t.TempDir(), "reviewer.md")
	_, err := f.keptAnswer(f.claudeAgent(sessionLimit), agent.Spec{Prompt: "Review.", Group: proc.Group{Dir: t.TempDir()}}, out, "the reviewer")
	if want := "the reviewer timed out after 50ms; see reviewer.log"; err == nil || err.Error() != want {
		t.Errorf("error = %v; want %q", err, want)
	}
}

// testEvalRun is a run over project p, with f.repo as its checkout, and a
// rubric and a logs directory of its own.
func testEvalRun(t *testing.T, f testCrew) *evalRun {
	t.Helper()
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	rubric := filepath.Join(t.TempDir(), "rubric.md")
	if err := os.WriteFile(rubric, []byte("Look closely.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &evalRun{c: f.Crew, p: p, tested: evalSetup{rubric, shortHash(rubric), "", shortHash(""), "", ""},
		checkout: f.repo, logs: t.TempDir()}
}

// A case's review runs the reviewer, read-only, in the checkout at the
// review's head, with the logs and the rubric's directory to read.
func TestRerunRunsTheReviewerInTheCheckout(t *testing.T) {
	f := newTestCrew(t, "git")
	e := testEvalRun(t, f)
	head := gitOut(t, f.repo, "rev-parse", "HEAD")
	task := learnTask(t, "---\nbase: main\n---\n## Goal\n\n## Review rounds\n\n## Log\n")
	inALeadsSession(t)
	e.rerun(task, AutomatedReview{Number: 1, At: time.Now(), Fork: head, Head: head}, filepath.Join(e.logs, "case")) // the tools' fake claude answers nothing: the fake agent answers

	call := theCall(t, f.Crew)
	want := []string{"--agent", "reviewer", "--add-dir", e.logs, filepath.Dir(e.tested.rubric),
		"--permission-mode", "auto", "--permission-prompts", "none", "--settings", f.path("config/readonly-settings.json")}
	if !slices.Equal(call.Args, want) {
		t.Errorf("claude ran with %q, want %q", call.Args, want)
	}
	if call.Dir != f.repo || !strings.HasPrefix(call.Prompt, "Review `"+head+"..HEAD`") {
		t.Errorf("the reviewer ran in %q, asked %q; want the checkout, %q, asked to review from %s", call.Dir, call.Prompt, f.repo, head)
	}
}

// A case's review keeps the reviewer's report, and gives it back.
func TestRerunKeepsTheReviewersReport(t *testing.T) {
	f := newTestCrew(t, "git")
	e := testEvalRun(t, f)
	head := gitOut(t, f.repo, "rev-parse", "HEAD")
	task := learnTask(t, "---\nbase: main\n---\n## Goal\n\n## Review rounds\n\n## Log\n")
	agentAnswering(f.Crew, "#### 1. [should fix] A finding")
	base := filepath.Join(e.logs, "case")
	report, err := e.rerun(task, AutomatedReview{Number: 1, At: time.Now(), Fork: head, Head: head}, base)
	if err != nil {
		t.Fatal(err)
	}
	if kept, _ := os.ReadFile(base + ".report.md"); report != "#### 1. [should fix] A finding" || string(kept) != report {
		t.Errorf("rerun returned %q and kept %q, want the reviewer's report in both", report, kept)
	}
}

// The judge runs with no tools, away from any repo.
func TestJudgeRunsWithNoToolsAwayFromAnyRepo(t *testing.T) {
	f := newTestCrew(t, "git")
	e := testEvalRun(t, f)
	task := learnTask(t, "---\nbase: main\n---\n## Goal\n\n## Review rounds\n\n## Log\n")
	ec := evalCase{id: "1/round-1/comment-5", task: task, review: AutomatedReview{Number: 1, At: time.Now()}, miss: "b.go has no test"}
	inALeadsSession(t)
	e.judge(ec, "#### 1. [should fix] b.go has no test\n") // the tools' fake claude answers nothing: the fake agent answers

	call := theCall(t, f.Crew)
	if want := []string{"--tools", "", "--permission-prompts", "none"}; !slices.Equal(call.Args, want) {
		t.Errorf("claude ran with %q, want %q", call.Args, want)
	}
	if call.Dir != os.TempDir() || call.Prompt != judgePrompt(ec.miss, nil, "#### 1. [should fix] b.go has no test\n") {
		t.Errorf("the judge ran in %q, asked %q; want %q, away from any repo, asked to judge the case", call.Dir, call.Prompt, os.TempDir())
	}
}

// The judge's answer is kept beside the case's other files, and read for its
// verdict and the finding it quotes.
func TestJudgeKeepsItsAnswer(t *testing.T) {
	f := newTestCrew(t, "git")
	e := testEvalRun(t, f)
	task := learnTask(t, "---\nbase: main\n---\n## Goal\n\n## Review rounds\n\n## Log\n")
	ec := evalCase{id: "1/round-1/comment-5", task: task, review: AutomatedReview{Number: 1, At: time.Now()}, miss: "b.go has no test"}
	agentAnswering(f.Crew, "found\n#### 1. [should fix] b.go has no test")
	v, finding, err := e.judge(ec, "#### 1. [should fix] b.go has no test\n")
	if err != nil || v != verdictFound || finding != "#### 1. [should fix] b.go has no test" {
		t.Fatalf("judge = %q, %q, %v; want found, with the finding", v, finding, err)
	}
	if kept, _ := os.ReadFile(filepath.Join(e.logs, "1-round-1-comment-5.judge.md")); string(kept) != "found\n#### 1. [should fix] b.go has no test" {
		t.Errorf("the judgement kept is %q, want the judge's answer", kept)
	}
}
