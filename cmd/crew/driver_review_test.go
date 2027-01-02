package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// taskToReview is a task about to have its first review, with a commit of its
// own that origin has. Codex reviews it too when codex is "yes".
func taskToReview(t *testing.T, codex string) (testCrew, Task) {
	t.Helper()
	f := newTestCrew(t, "git")
	f.fakes.onSleep = time.Sleep // the reviewers take turns at the ledger lock
	f.setting(t, "CODEX_REVIEW="+codex)
	task := f.task(t)
	wt := gitRepo{t, task.Worktree()}
	wt.commit("Add a cache", "cache.go", "package a\n")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	return f, f.enter(t, task, worker.Reviewing{Review: 1})
}

// runReviewers runs the reviewers of a task that's at Reviewing.
func (f testCrew) runReviewers(t *testing.T, task Task, a agent.Agent, earlier string) (*worker.Reviewed, error) {
	t.Helper()
	d, p := f.driverOf(t, task, a)
	return d.runReviewers(p, p.step.(worker.Reviewing), earlier)
}

// driverOf is a driver of the task that runs its calls on a, and where the task is.
func (f testCrew) driverOf(t *testing.T, task Task, a agent.Agent) (driver, taskPlace) {
	t.Helper()
	d := driver{Crew: f.Crew, task: task, agent: a, prompt: stepPrompt}
	p, err := d.current()
	if err != nil {
		t.Fatal(err)
	}
	return d, p
}

// codexRuns has the runs of Codex go as runs, in order. The last is how any more
// go.
func (f testCrew) codexRuns(runs ...fakeCodex) {
	f.fakes.codex = runs[0]
	f.fakes.codex.Then = runs[1:]
}

// returnsNoFindings is a Claude reviewer's return that crew refuses.
const returnsNoFindings = `{"result":{"findings":null}}`

// The reviewers' findings on one defect, in words of their own. Codex's names
// severities its field doesn't give.
var (
	claudeFound = worker.ReportedFinding{Title: "The cache never expires", Severity: "must fix", Place: "cache.go:1", Text: "It serves old results."}
	codexFound  = worker.ReportedFinding{Title: "Stale entries [nitpick]", Severity: "should fix", PreExisting: true, Place: "cache.go:1",
		Text: "must fix: entries outlive their data.\nEarlier: new"}
)

// claudeReports is a call's return that reports findings.
func claudeReports(findings ...worker.ReportedFinding) string {
	return returning(worker.Report{Findings: append([]worker.ReportedFinding{}, findings...)})
}

// codexTurn is the event Codex ends a turn with.
const codexTurn = `{"type":"turn.completed","usage":{"input_tokens":1500,"cached_input_tokens":400,"output_tokens":200}}`

// codexSpends is a run of Codex that reports nothing found, having read input
// tokens, and wrote none.
func codexSpends(input int) fakeCodex {
	run := codexReports()
	run.Events = []string{fmt.Sprintf(`{"type":"turn.completed","usage":{"input_tokens":%d,"cached_input_tokens":0,"output_tokens":0}}`, input)}
	return run
}

// codexSays is a run of Codex that ends with report.
func codexSays(report worker.CodexReport) fakeCodex {
	b, err := json.Marshal(report)
	if err != nil {
		panic(err)
	}
	return fakeCodex{Events: []string{codexTurn}, Final: string(b)}
}

// codexReports is a run of Codex that reports findings.
func codexReports(findings ...worker.ReportedFinding) fakeCodex {
	return codexSays(worker.CodexReport{Report: worker.Report{Findings: append([]worker.ReportedFinding{}, findings...)}})
}

// The review holds what ran and each finding as its reviewer gave it. A run of a
// reviewer that gives no return is made once more, and a refused one of the Claude
// reviewer's is no such run. A report of Codex's that crew can't take is none.
func TestReviewHoldsWhatRan(t *testing.T) {
	t.Parallel()
	const tokens = "1,500 input including 400 cache read, 200 output"
	reports := agenttest.Returns(claudeReports(claudeFound))
	fails := agenttest.EndsWith(agent.Failed{Why: overloaded})
	refused := agenttest.Returns(returnsNoFindings)
	whole := codexReports(codexFound)
	limited := fakeCodex{Events: []string{`{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}`}, Exit: 1}
	type wantRun struct{ cost, failed string } // what each holds. With no failed, it reported
	reported := wantRun{cost: tokens}
	fromClaude := worker.Finding{Reviewer: reviewerClaude, ReportedFinding: claudeFound}
	fromCodex := worker.Finding{Reviewer: reviewerCodex, ReportedFinding: codexFound}

	for name, c := range map[string]struct {
		claude   []agenttest.Outcome
		codex    []fakeCodex // none: CODEX_REVIEW is off
		failed   string
		runs     []wantRun
		findings []worker.Finding
	}{
		"Claude alone": {claude: []agenttest.Outcome{reports}, findings: []worker.Finding{fromClaude}},
		"both, on one defect": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{whole},
			runs: []wantRun{reported}, findings: []worker.Finding{fromClaude, fromCodex}},
		"both, with nothing found": {claude: []agenttest.Outcome{agenttest.Returns(claudeReports())}, codex: []fakeCodex{codexReports()},
			runs: []wantRun{reported}, findings: []worker.Finding{}},
		"each reporting the second time": {claude: []agenttest.Outcome{fails, reports}, codex: []fakeCodex{limited, whole},
			runs:     []wantRun{{cost: "tokens not reported", failed: "codex exited with status 1"}, reported},
			findings: []worker.Finding{fromClaude, fromCodex}},
		"Claude failing twice": {claude: []agenttest.Outcome{fails, fails}, codex: []fakeCodex{whole}, failed: reviewerClaude,
			runs: []wantRun{reported}, findings: []worker.Finding{fromCodex}},
		"Claude refused twice, then reporting":      {claude: []agenttest.Outcome{refused, refused, reports}, findings: []worker.Finding{fromClaude}},
		"Claude failing on both sides of a refusal": {claude: []agenttest.Outcome{fails, refused, fails}, failed: reviewerClaude, findings: []worker.Finding{}},
		"Codex at its usage limit": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{limited}, failed: reviewerCodex,
			runs: []wantRun{{cost: "tokens not reported", failed: "codex exited with status 1"}, {cost: "it finished no turn that gave its tokens, by ", failed: "codex exited"}}, findings: []worker.Finding{fromClaude}},
		"Codex giving a report crew can't take, then reporting": {claude: []agenttest.Outcome{reports},
			codex: []fakeCodex{codexReports(worker.ReportedFinding{Title: "t", Severity: "disputed"}), whole},
			runs:  []wantRun{{cost: tokens, failed: "crew can't take its report"}, reported}, findings: []worker.Finding{fromClaude, fromCodex}},
	} {
		t.Run(name, func(t *testing.T) {
			setting, reviewers := "no", reviewerClaude
			if len(c.codex) > 0 {
				setting, reviewers = "yes", reviewerClaude+" "+reviewerCodex
			}
			f, task := taskToReview(t, setting)
			if len(c.codex) > 0 {
				f.codexRuns(c.codex...)
			}
			a := watched(t, c.claude...)
			got, err := f.runReviewers(t, task, a, "")
			if err != nil {
				t.Fatal(err)
			}
			wt := gitRepo{t, task.Worktree()}
			fork, head := worker.Commit(wt.git("rev-parse", "origin/main")), worker.Commit(wt.git("rev-parse", "HEAD"))
			if got.From != fork || got.Fork != fork || got.Head != head {
				t.Errorf("the review read %s..%s from the fork point %s, want %s..%s", got.From, got.Head, got.Fork, fork, head)
			}
			if r, x := strings.Join(got.Reviewers, " "), strings.Join(got.Failed, " "); r != reviewers || x != c.failed {
				t.Errorf("the reviewers are %q, and %q failed, want %q and %q", r, x, reviewers, c.failed)
			}
			if !reflect.DeepEqual(got.Findings, c.findings) {
				t.Errorf("the findings are\n%+v\nwant\n%+v", got.Findings, c.findings)
			}
			if len(a.started) != len(c.claude) || len(f.fakes.codex.Received) != len(c.runs) || len(got.CodexRuns) != len(c.runs) {
				t.Fatalf("Claude ran %d times, and Codex %d, with %d on the return, want %d and %d",
					len(a.started), len(f.fakes.codex.Received), len(got.CodexRuns), len(c.claude), len(c.runs))
			}
			for i, run := range got.CodexRuns {
				want := c.runs[i]
				if !strings.Contains(run.Cost, want.cost) || !strings.Contains(run.Failed, want.failed) || (want.failed == "") != (run.Failed == "") {
					t.Errorf("run %d of Codex is %+v, want one that holds %+v", i+1, run, want)
				}
			}
		})
	}
}

// Codex's report is taken only when Codex could review.
// TestParseCodexReportTakesOnlyAWholeReport has what else it must hold.
func TestReadCodexReportRefusals(t *testing.T) {
	for refusal, says := range map[string]worker.CodexReport{
		"":                                  {Report: worker.Report{Findings: []worker.ReportedFinding{codexFound}}},
		"Codex couldn't review: no commits": {Report: worker.Report{Findings: []worker.ReportedFinding{}}, CouldNotReview: "no commits"},
		"Codex couldn't review: some gone":  {Report: worker.Report{Findings: []worker.ReportedFinding{codexFound}}, CouldNotReview: "some gone"},
	} {
		message := filepath.Join(t.TempDir(), "run-1.md")
		if err := os.WriteFile(message, []byte(codexSays(says).Final), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := readCodexReport(message)
		if refusal == "" && (err != nil || !reflect.DeepEqual(*got, says.Report)) || refusal != "" && (got != nil || err == nil || err.Error() != refusal) {
			t.Errorf("the report = %+v, %v, want the refusal %q", got, err, refusal)
		}
	}
}

// crew can record a reviewer's report when each finding has a title, a severity a
// reviewer may give and, for a repeat, a finding on record. It gives every reason
// it can't at once.
func TestCheckReportGivesEveryReason(t *testing.T) {
	f := newTestCrew(t, "git")
	d := driver{Crew: f.Crew, task: f.task(t)}
	rs := testRecords{}
	rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1}, testFinding{Finding: Finding{Severity: SeverityMustFix}})
	rs.add(t, "2026-11-20 11:00", &AutomatedReview{Number: 2, Reviewers: reviewers, FindingCount: 1}) // its finding was never recorded
	held := " isn't a severity: crew takes " + orList(heldSeverities)
	for name, c := range map[string]struct {
		findings []worker.ReportedFinding
		want     []string
	}{
		"none": {},
		"sound ones": {findings: []worker.ReportedFinding{claudeFound, codexFound,
			{Title: "Held again", Severity: "nitpick", PreExisting: true, Repeats: "1.1"}}},
		"severities only crew's own checks give": {
			findings: []worker.ReportedFinding{{Title: "a", Severity: "disputed"}, {Title: "b", Severity: "uncertain"}, {Title: "c", Severity: "withdrawn"}, {Title: "d", Severity: "split: held at must fix"}},
			want: []string{`finding 1, "a": "disputed"` + held, `finding 2, "b": "uncertain"` + held,
				`finding 3, "c": "withdrawn"` + held, `finding 4, "d": "split: held at must fix"` + held}},
		"no title, and repeats of what isn't there": {
			findings: []worker.ReportedFinding{{Title: " ", Severity: "must fix", Repeats: "the first"}, {Title: "b", Severity: "must fix", Repeats: "1.2"}, {Title: "c", Severity: "must fix", Repeats: "2.1"}},
			want: []string{`finding 1, " ": it needs a title`,
				`finding 1, " ": crew can't find the finding it repeats: give the finding as REVIEW.FINDING, 2.1 say, not 'the first'`,
				`finding 2, "b": crew can't find the finding it repeats: review 1 of ` + testTask + ` has no finding 2 recorded: it has 1`,
				`finding 3, "c": crew can't find the finding it repeats: ` + testTask + ` has no automated review 2 recorded`}},
	} {
		t.Run(name, func(t *testing.T) {
			got := ""
			if err := checkReport(d, rs, worker.Report{Findings: c.findings}); err != nil {
				got = err.Error()
			}
			if want := strings.Join(c.want, "\n"); got != want {
				t.Errorf("crew refuses it for\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// Only the reviewer whose report crew can't record is asked again, and it's told
// why: the Claude reviewer in the session that gave it, and Codex, which has none,
// in its next run's prompt. The other's report is kept.
func TestOnlyTheReviewerCrewRefusedIsAskedAgain(t *testing.T) {
	t.Parallel()
	lost := claudeFound
	lost.Repeats = "4.1"
	const why = "finding 1, \"The cache never expires\": crew can't find the finding it repeats: " + testTask + " has no automated review 4 recorded"
	for name, c := range map[string]struct {
		claude []agenttest.Outcome
		codex  []fakeCodex
		again  func(a *watchedAgent, f testCrew) (prompt string, sameSession bool)
	}{
		"the Claude reviewer": {
			[]agenttest.Outcome{agenttest.Returns(claudeReports(lost)), agenttest.Returns(claudeReports(claudeFound))}, []fakeCodex{codexReports(codexFound)},
			func(a *watchedAgent, f testCrew) (string, bool) {
				return a.started[1].Prompt, a.started[1].Resume && a.started[1].Session == a.started[0].Session
			}},
		"Codex": {
			[]agenttest.Outcome{agenttest.Returns(claudeReports(claudeFound))}, []fakeCodex{codexReports(lost), codexReports(codexFound)},
			func(a *watchedAgent, f testCrew) (string, bool) {
				runs := f.fakes.codex.Received
				return runs[1].Prompt, strings.HasPrefix(runs[1].Prompt, runs[0].Prompt)
			}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.codexRuns(c.codex...)
			a := watched(t, c.claude...)
			got, err := f.runReviewers(t, task, a, "")
			if err != nil || len(got.Failed) > 0 || len(got.Findings) != 2 {
				t.Fatalf("the review = %+v, %v, want both reviewers' reports", got, err)
			}
			if len(a.started) != len(c.claude) || len(f.fakes.codex.Received) != len(c.codex) {
				t.Fatalf("Claude ran %d times and Codex %d, want %d and %d", len(a.started), len(f.fakes.codex.Received), len(c.claude), len(c.codex))
			}
			if prompt, follows := c.again(a, f); !follows || !strings.Contains(prompt, why) {
				t.Errorf("the second run was told\n%s\nwant what the first was, or its session, and\n%s", prompt, why)
			}
		})
	}
}

// A run of Codex that gave no report was refused nothing, so the next is asked just
// what it was.
func TestCodexThatGaveNoReportIsAskedTheSameAgain(t *testing.T) {
	t.Parallel()
	for name, first := range map[string]fakeCodex{
		"it couldn't review":            codexSays(worker.CodexReport{Report: worker.Report{Findings: []worker.ReportedFinding{}}, CouldNotReview: "no commits"}),
		"its message was no report":     {Final: "All good."},
		"it exited in an error instead": {Exit: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.codexRuns(first, codexReports(codexFound))
			got, err := f.runReviewers(t, task, watched(t, agenttest.Returns(claudeReports())), "")
			if err != nil || len(got.Failed) > 0 {
				t.Fatalf("the review = %+v, %v, want both reviewers' reports", got, err)
			}
			if runs := f.fakes.codex.Received; len(runs) != 2 || runs[1].Prompt != runs[0].Prompt {
				t.Errorf("Codex's runs were %+v, want two with one prompt", runs)
			}
		})
	}
}

// A report on commits other than the branch's as its call started is refused.
func TestAReviewThatReadOtherCommitsIsRefused(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "no")
	wt := gitRepo{t, task.Worktree()}
	read := wt.git("rev-parse", "HEAD")
	wt.git("checkout", "-q", "--detach")
	wt.git("branch", "-qf", testBranch, "HEAD~1")
	branch := wt.git("rev-parse", testBranch)
	a := watched(t, agenttest.Returns(claudeReports()), agenttest.Returns(claudeReports()))
	a.exit = func(err error) error { wt.git("branch", "-qf", testBranch, read); return err }
	if got, err := f.runReviewers(t, task, a, ""); err != nil || got == nil || len(got.Failed) > 0 || len(a.started) != 2 {
		t.Fatalf("the review = %+v, %v after %d runs, want the second run's report", got, err, len(a.started))
	}
	why := "the review read the change up to " + read + ", but the branch was at " + branch + " when its call started"
	if ends := callEnds(t, task); ends[0].Outcome != callRefused || ends[0].Why != why {
		t.Errorf("the first run ended %+v, want it refused: %s", ends[0], why)
	}
}

// The reviewers run at the same time: each here waits for the other to start
// before it reports. One that waited its turn would fail the test at the limit.
func TestReviewersRunSideBySide(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	claudeStarted, codexStarted := make(chan struct{}), make(chan struct{})
	await := func(who string, started chan struct{}) {
		select {
		case <-started:
		case <-time.After(30 * time.Second):
			t.Errorf("%s hadn't started when the other was about to report", who)
		}
	}
	a := watched(t, agenttest.Returns(claudeReports()))
	a.starting = func(agent.Spec) error {
		close(claudeStarted)
		await(reviewerCodex, codexStarted)
		return nil
	}
	f.fakes.codex = codexReports()
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" {
			close(codexStarted)
			await(reviewerClaude, claudeStarted)
		}
	}
	if got, err := f.runReviewers(t, task, a, ""); err != nil || len(got.Failed) > 0 {
		t.Errorf("the review = %+v, %v, want both reviewers' reports", got, err)
	}
}

// What a reviewer edits, commits and pushes stays in a copy of its own, remade for
// each run and gone once the review is over. The task's branch, its worktree and
// origin are as they were.
func TestReviewersChangeNothingOfTheTasks(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	wt, origin := gitRepo{t, task.Worktree()}, gitRepo{t, f.origin}
	work := func() [4]string {
		return [4]string{wt.git("rev-parse", "HEAD"), wt.git("for-each-ref"), wt.git("status", "--porcelain", "--ignored"), origin.git("for-each-ref")}
	}
	before := work()
	meddle := func(root string) {
		copied := gitRepo{t, root}
		if root == task.Worktree() || copied.git("rev-parse", "HEAD") != before[0] || copied.git("status", "--porcelain") != "" {
			t.Errorf("a reviewer runs in %s, want a clean copy of the branch", root)
		}
		copied.commit("Meddle", "cache.go", "package b\n")
		if err := os.WriteFile(filepath.Join(root, "left.txt"), nil, 0o644); err != nil {
			t.Error(err)
		}
		if _, err := git(root, "push", "origin", "HEAD:"+testBranch); err == nil {
			t.Errorf("a reviewer pushed to origin from %s", root)
		}
	}
	a := watched(t, agenttest.Exits(), agenttest.Returns(claudeReports()))
	a.starting = func(spec agent.Spec) error { meddle(spec.Group.Dir); return nil }
	f.fakes.codex = fakeCodex{Exit: 1, Then: []fakeCodex{codexReports()}}
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" {
			meddle(flagValue(args, "-C"))
		}
	}
	if got, err := f.runReviewers(t, task, a, ""); err != nil || len(got.Failed) > 0 {
		t.Fatalf("the review = %+v, %v, want both reviewers' reports", got, err)
	}
	if after := work(); after != before {
		t.Errorf("the task's head, refs, files and origin are\n%q\nwant them as they were:\n%q", after, before)
	}
	if exists(reviewCopies(task)) {
		t.Errorf("the reviewers' copies are still at %s", reviewCopies(task))
	}
}

// A report crew refuses is asked for again in the session that gave it. A run that
// gave no return is made again in a session of its own.
func TestAReviewerResumesOnlyToReturnAgain(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Exits(), agenttest.Returns(returnsNoFindings), agenttest.Returns(claudeReports()))
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	refused, again := a.started[1], a.started[2]
	if refused.Resume || !again.Resume || again.Session != refused.Session || !strings.HasPrefix(again.Prompt, "crew refused this step's last return:\n") {
		t.Errorf("the runs after the first are %+v and %+v, want a fresh session, then the same one told why crew refused it", refused, again)
	}
}

// A reviewer the user stopped left nothing to carry on from, so once they release
// the task, the next is given the brief alone.
func TestAReviewerIsToldNothingOfOneTheUserStopped(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Exits(), agenttest.Returns(claudeReports()))
	f.leaveACall(t, task, a, func() {})
	f.stopAndRelease(t, task, a)
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	if again := a.started[1]; again.Resume || !strings.HasPrefix(again.Prompt, "# Review a change") || strings.Contains(again.Prompt, stoppedTold) {
		t.Errorf("the run after the stop is %+v, want a fresh session with its brief alone", again)
	}
}

// A Claude reviewer whose returns crew keeps refusing leaves no review. At the
// step's retry limit crew asks what to do, and runs no reviewer again.
func TestAReviewerRefusedUpToTheLimitStopsTheTask(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexReports(codexFound))
	a := watched(t, agenttest.Returns(returnsNoFindings))
	got, err := f.runReviewers(t, task, a, "")
	if err != nil || got != nil {
		t.Errorf("the review = %+v, %v, want none", got, err)
	}
	open, err := task.OpenQuestions()
	if err != nil {
		t.Fatal(err)
	}
	if len(a.started) != maxTries || len(open) != 1 || open[0].Question().Kind != QuestionRetryLimit || lastStep(t, task) != "blocked" {
		t.Errorf("the reviewer ran %d times, the open questions are %+v and the task is at %s, want %d runs and crew's one question",
			len(a.started), open, lastStep(t, task), maxTries)
	}
}

// A usage limit that stops the Claude reviewer ends the review with no return, and
// stops Codex, and the copies go. The next driver runs both again, Codex with files
// of its own, and the limited run isn't one of the two the Claude reviewer has. The
// review lists both runs of Codex, each with the settings it was made with.
func TestAUsageLimitOnClaudeLeavesTheReviewToTheNextDriver(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		first fakeCodex
		cost  string // what the review says of its tokens
	}{
		"once Codex has reported": {codexReports(codexFound), "1,700 tokens"},
		"while Codex works":       {fakeCodex{Stalls: true}, "tokens not reported"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.setting(t, "CODEX_MODEL=gpt-old")
			f.setting(t, "CODEX_MODEL_EFFORT=low")
			f.codexRuns(c.first, codexReports(codexFound))
			a := watched(t, agenttest.EndsWith(limitOver), agenttest.Exits(), agenttest.Returns(claudeReports(claudeFound)))
			firstRuns := func() int { // how many drivers' first run of Codex left its message
				written, _ := filepath.Glob(f.path("runs", "p", testTask, "review-*", reviewerCodex, "run-1.md"))
				return len(written)
			}
			a.starting = func(agent.Spec) error {
				waitUntil(t, "Codex had reported, or was at work", func() bool {
					return codexEnds(t, task) == 1 || c.first.Stalls && firstRuns() == 1
				})
				return nil
			}
			got, err := f.runReviewers(t, task, a, "")
			if _, waits := errors.AsType[wait](err); got != nil || !waits || len(f.fakes.codex.Received) != 1 {
				t.Fatalf("the review = %+v, %v after %d runs of Codex, want none, and a wait for the limit, after one", got, err, len(f.fakes.codex.Received))
			}
			if exists(reviewCopies(task)) {
				t.Errorf("the reviewers' copies are still at %s", reviewCopies(task))
			}

			a.starting = nil
			f.setting(t, "CODEX_MODEL=gpt-new")
			f.setting(t, "CODEX_MODEL_EFFORT=high")
			got, err = f.runReviewers(t, task, a, "")
			if err != nil || len(got.Failed) > 0 || len(got.Findings) != 2 || len(f.fakes.codex.Received) != 2 {
				t.Fatalf("the next driver's review = %+v, %v after %d runs of Codex, want both reviewers' reports after two", got, err, len(f.fakes.codex.Received))
			}
			wantCodexRuns(t, got, worker.CodexRun{Cost: c.cost, Failed: reviewBrokenOff}, worker.CodexRun{Cost: "1,700 tokens"})
			for i, asked := range []string{"gpt-old at low effort", "gpt-new at high effort"} {
				if !strings.Contains(got.CodexRuns[i].Cost, asked) {
					t.Errorf("run %d of Codex cost %q, want it to say %s", i+1, got.CodexRuns[i].Cost, asked)
				}
			}
			if n := firstRuns(); n != 2 {
				t.Errorf("the two drivers' runs of Codex left %d messages, want one each", n)
			}
		})
	}
}

// wantCodexRuns fails the test unless the review lists the runs of Codex want, in
// that order, each with a cost that begins as want's does.
func wantCodexRuns(t *testing.T, got *worker.Reviewed, want ...worker.CodexRun) {
	t.Helper()
	if got == nil || len(got.CodexRuns) != len(want) {
		t.Fatalf("the review is %+v, want one that lists %d runs of Codex", got, len(want))
	}
	for i, run := range got.CodexRuns {
		if !strings.HasPrefix(run.Cost, want[i].Cost) || run.Failed != want[i].Failed {
			t.Errorf("run %d of Codex is %+v, want %+v", i+1, run, want[i])
		}
	}
}

// codexStarts counts the runs of Codex on record.
func codexStarts(t *testing.T, task Task) int {
	t.Helper()
	return len(items(recordsAfter(t, task, 0), kindCodexRun))
}

// codexEnds counts the runs of Codex whose end is on record too.
func codexEnds(t *testing.T, task Task) int {
	t.Helper()
	ended := 0
	for _, i := range items(recordsAfter(t, task, 0), kindCodexRun) {
		ended += len(i.Settled())
	}
	return ended
}

// A review lists the runs of Codex of every driver it took, oldest first, whatever
// stopped the earlier ones and though their files are gone. One that stopped on a
// question and ran again with the answer is one review. The next review lists its
// own runs alone.
func TestAReviewListsEveryDriversRunsOfCodex(t *testing.T) {
	t.Parallel()
	limited, reports := agenttest.EndsWith(limitOver), agenttest.Returns(claudeReports())
	refused := agenttest.Returns(returnsNoFindings)
	// What the Claude reviewer's calls come to. The first driver's end at a limit or a
	// question, the second's at a limit, and the third's with a report.
	for name, claude := range map[string][]agenttest.Outcome{
		"two usage limits":                       {limited, limited, reports},
		"the Claude reviewer's question":         {agenttest.Returns(asks), limited, reports},
		"crew's own question at the retry limit": {refused, refused, refused, limited, reports},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.codexRuns(codexSpends(1), codexSpends(2), codexSpends(3), codexSpends(4))
			a := watched(t, claude...)
			drivers := 0 // how many have driven the review, each running Codex once
			// No driver stops before Codex's run is on record as one that reported. It's the
			// review's list that has to say the report was lost.
			a.starting = func(agent.Spec) error {
				waitUntil(t, "Codex had reported", func() bool { return codexEnds(t, task) == drivers })
				return nil
			}
			drivers++
			f.drive(task, a, stepPrompt)
			if lastStep(t, task) == "blocked" {
				answerOpen(t, task, "Go on.")
			}
			drivers++
			f.drive(task, a, stepPrompt)
			if err := os.RemoveAll(f.path("runs")); err != nil {
				t.Fatal(err)
			}
			drivers++
			got, err := f.runReviewers(t, task, a, "")
			if err != nil {
				t.Fatal(err)
			}
			wantCodexRuns(t, got, worker.CodexRun{Cost: "1 tokens", Failed: reviewBrokenOff},
				worker.CodexRun{Cost: "2 tokens", Failed: reviewBrokenOff}, worker.CodexRun{Cost: "3 tokens"})

			f.enter(t, task, worker.Reviewing{Review: 2})
			drivers++
			if got, err = f.runReviewers(t, task, watched(t, reports), ""); err != nil {
				t.Fatal(err)
			}
			wantCodexRuns(t, got, worker.CodexRun{Cost: "4 tokens"})
		})
	}
}

// A driver that died while Codex ran recorded no cost, and the review says so.
func TestAReviewListsTheRunOfCodexItsDriverDiedIn(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.fakes.codex = codexReports()
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" && codexStarts(t, task) == 1 {
			runtime.Goexit() // before the run's end goes on record, as when a driver dies
		}
	}
	a := watched(t, agenttest.EndsWith(limitOver), agenttest.Returns(claudeReports()))
	a.starting = func(agent.Spec) error {
		waitUntil(t, "Codex had started", func() bool { return codexStarts(t, task) > 0 })
		return nil
	}
	f.drive(task, a, stepPrompt)
	got, err := f.runReviewers(t, task, a, "")
	if err != nil {
		t.Fatal(err)
	}
	wantCodexRuns(t, got, worker.CodexRun{Cost: "not reported: its driver stopped before crew recorded what it cost", Failed: reviewBrokenOff},
		worker.CodexRun{Cost: "1,700 tokens"})
}

// Once the range to review has moved, both reviewers start over. The review lists
// the run of Codex that read the old range too, though it takes no report from it.
func TestAReviewListsTheRunOfCodexOnTheOldRange(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexSpends(1), codexSpends(2))
	a := watched(t, agenttest.Exits(), agenttest.Returns(claudeReports()))
	a.starting = func(agent.Spec) error {
		waitUntil(t, "Codex had reported", func() bool { return codexEnds(t, task) == 1 })
		return nil
	}
	a.exit = func(err error) error {
		a.exit = nil
		gitRepo{t, task.Worktree()}.commit("Expire the cache", "cache.go", "package b\n")
		return err
	}
	if got, err := f.runReviewers(t, task, a, ""); got != nil || err != nil {
		t.Fatalf("the review of the old range = %+v, %v, want none", got, err)
	}
	a.starting = nil
	got, err := f.runReviewers(t, task, a, "")
	if err != nil {
		t.Fatal(err)
	}
	wantCodexRuns(t, got, worker.CodexRun{Cost: "1 tokens", Failed: reviewBrokenOff}, worker.CodexRun{Cost: "2 tokens"})
}

// A review whose task the user stopped, then released, is still one review: it lists
// the runs of Codex from before the stop and from after it.
func TestAReviewListsTheRunsOfCodexAroundAStop(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexSpends(1), codexSpends(2))
	a := watched(t, agenttest.EndsWith(limitOver), agenttest.Returns(claudeReports()))
	a.starting = func(agent.Spec) error {
		waitUntil(t, "Codex had reported", func() bool { return codexEnds(t, task) == 1 })
		return nil
	}
	f.drive(task, a, stepPrompt)
	a.starting = nil
	f.stopAndRelease(t, task, a)
	got, err := f.runReviewers(t, task, a, "")
	if err != nil {
		t.Fatal(err)
	}
	wantCodexRuns(t, got, worker.CodexRun{Cost: "1 tokens", Failed: reviewBrokenOff}, worker.CodexRun{Cost: "2 tokens"})
}

// There's no review when crew can't record a run of Codex: its list would leave
// that run out, or its cost.
func TestNoReviewWithARunOfCodexCrewCouldntRecord(t *testing.T) {
	for kind, runs := range map[string]int{"codex_started": 0, "codex_ended": 1} {
		t.Run(kind, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.codexRuns(fakeCodex{Exit: 1}, codexReports())
			gitHook(t, f.Home, "pre-commit", `case "$(git diff --cached)" in *`+kind+`*) exit 1;; esac`)
			got, err := f.runReviewers(t, task, watched(t, agenttest.Returns(claudeReports())), "")
			if got != nil || err == nil || !strings.HasPrefix(err.Error(), testTask+" goes no further: crew couldn't record a run of Codex: ") {
				t.Errorf("the review = %+v, %v, want none, since crew couldn't record a run of Codex", got, err)
			}
			if n := len(f.fakes.codex.Received); n != runs {
				t.Errorf("Codex ran %d times, want %d", n, runs)
			}
		})
	}
}

// Neither reviewer is started, or briefed, while the project is paused.
func TestNoReviewerStartsWhileItsProjectIsPaused(t *testing.T) {
	f, task := taskToReview(t, "yes")
	pause(t, f, "p")
	a := watched(t)
	_, err := f.runReviewers(t, task, a, "")
	briefs, _ := filepath.Glob(f.path("runs", "p", testTask, "review-*"))
	if _, waits := errors.AsType[wait](err); !waits || len(a.started) > 0 || len(f.fakes.codex.Received) > 0 || len(briefs) > 0 {
		t.Errorf("the reviewers gave %v after %d runs of Claude and %d of Codex, with briefs in %q, want only a wait for the pause to end",
			err, len(a.started), len(f.fakes.codex.Received), briefs)
	}
}

// What a reviewer that reported left running ends before its report goes on
// record, and so before its copy goes.
func TestWhatAReviewerLeftRunningEndsBeforeItsReportIsOnRecord(t *testing.T) {
	f, task := taskToReview(t, "no")
	ended := 0
	restoreGroupCalls(t)
	endCallGroup = func(g proc.Group, _ time.Duration) ([]int, error) {
		ended++
		if g.Dir != reviewCopy(task, reviewerClaude) || !exists(g.Dir) || len(callEnds(t, task)) > 0 {
			t.Errorf("crew ended what ran in %s, want the reviewer's, with its copy there and no report on record", g.Dir)
		}
		return nil, nil
	}
	if _, err := f.runReviewers(t, task, watched(t, agenttest.Returns(claudeReports())), ""); err != nil || ended != 1 {
		t.Errorf("the review = %v, and crew ended a call's processes %d times, want once", err, ended)
	}
}

// While crew can't tell that what a reviewer left running has ended, its copy
// stays.
func TestAReviewersCopyStaysWhileItMayStillRun(t *testing.T) {
	f, task := taskToReview(t, "no")
	restoreGroupCalls(t)
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return nil, errors.New("no answer") }
	if _, err := f.runReviewers(t, task, watched(t, agenttest.Returns(claudeReports())), ""); err == nil || !exists(reviewCopy(task, reviewerClaude)) {
		t.Errorf("the review = %v, want it to fail and leave the reviewer's copy", err)
	}
}

// A report that comes in as the user ends the task makes no review.
func TestAReviewStopsOnceItsTaskIsOver(t *testing.T) {
	t.Parallel()
	untitled := claudeFound
	untitled.Title = ""
	for name, found := range map[string]worker.ReportedFinding{"a sound report": claudeFound, "one crew can't record": untitled} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "no")
			a := watched(t, agenttest.Returns(claudeReports(found)))
			a.exit = func(err error) error { end(t, task, Merged); return err }
			if got, err := f.runReviewers(t, task, a, ""); got != nil || err != nil || len(a.started) != 1 {
				t.Errorf("the review = %+v, %v after %d runs of Claude, want none after one", got, err, len(a.started))
			}
			if ends := callEnds(t, task); len(ends) != 1 || ends[0].Outcome != callCutShort {
				t.Errorf("Claude's run ended %+v, want it cut short", ends)
			}
		})
	}
}

// waitsForCodex is a task whose Claude reviewer has reported. Its next review's run
// of Codex does as codex, after meanwhile, which it calls once the driver only waits.
func waitsForCodex(t *testing.T, codex fakeCodex, meanwhile func(Task)) (testCrew, Task, *watchedAgent) {
	t.Helper()
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Returns(claudeReports(claudeFound)))
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	f.setting(t, "CODEX_REVIEW=yes")
	f.fakes.codex = codex
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" {
			synctest.Wait()
			meanwhile(task)
		}
	}
	return f, task, a
}

// The review holds the report of a Codex that ends after the Claude reviewer.
func TestAReviewWaitsForCodex(t *testing.T) {
	t.Parallel()
	f, task, a := waitsForCodex(t, codexReports(codexFound), func(Task) {})
	synctest.Test(t, func(t *testing.T) {
		if got, err := f.runReviewers(t, task, a, ""); err != nil || len(got.Failed) > 0 || len(got.Findings) != 2 {
			t.Errorf("the review = %+v, %v, want both reviewers' reports", got, err)
		}
	})
}

// Once the user ends the task while the review waits for Codex alone, Codex is
// stopped, the copies go once it has ended, and there's no review.
func TestAReviewStopsWaitingForCodexOnceItsTaskIsOver(t *testing.T) {
	t.Parallel()
	f, task, a := waitsForCodex(t, fakeCodex{Stalls: true}, func(task Task) {
		end(t, task, Merged)
		time.Sleep(10 * readEvery) // the driver has seen it by now
		if !exists(reviewCopies(task)) {
			t.Error("the copies went while Codex still ran")
		}
	})
	d, _ := f.driverOf(t, task, a)
	// Not drive, whose socket would keep the bubble's clock from moving on.
	synctest.Test(t, func(t *testing.T) {
		if _, err := d.takeSteps(); err != nil || len(f.fakes.codex.Received) != 1 {
			t.Errorf("the driver = %v after %d runs of Codex, want it done after one", err, len(f.fakes.codex.Received))
		}
	})
	if exists(reviewCopies(task)) {
		t.Errorf("the reviewers' copies are still at %s", reviewCopies(task))
	}
	wantMoves(t, task, "Merged")
}

// The next driver takes the report of a Claude reviewer that returned as its own
// driver died, and doesn't run it again. No move is made of it yet.
func TestTheNextDriverTakesTheReportADeadOneLeft(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Returns(claudeReports(claudeFound)))
	f.leaveACall(t, task, a, func() { <-a.exited })
	f.advanceOnce(t, task, a) // it takes the call's report
	f.advanceOnce(t, task, a) // it goes on to record the review
	reviews, err := task.AutomatedReviews()
	if err != nil || len(reviews) != 1 || len(reviews[0].Findings) != 1 || reviews[0].Findings[0].Title != claudeFound.Title || len(reviews[0].Failed) > 0 {
		t.Errorf("the reviews on record are %+v, %v, want one, with the report the call left", reviews, err)
	}
	if len(a.started) != 1 {
		t.Errorf("the reviewer ran %d times, want once", len(a.started))
	}
}

// Once the range to review has moved, no run made for the old one counts: a fresh
// session is given the new range's brief, and the review holds its report alone.
func TestAReviewHoldsOnlyAReportOnItsOwnRange(t *testing.T) {
	t.Parallel()
	reports, refused := agenttest.Returns(claudeReports()), agenttest.Returns(returnsNoFindings)
	move := func(wt gitRepo) { wt.commit("Expire the cache", "cache.go", "package b\n") }
	reviewThenMove := func(t *testing.T, f testCrew, task Task, a *watchedAgent, wt gitRepo) {
		f.runReviewers(t, task, a, "")
		move(wt)
	}
	for name, c := range map[string]struct {
		before []agenttest.Outcome // the runs made for the old range
		first  func(t *testing.T, f testCrew, task Task, a *watchedAgent, wt gitRepo)
	}{
		"the branch moved after a report":                {[]agenttest.Outcome{reports}, reviewThenMove},
		"the branch moved after its runs gave no return": {[]agenttest.Outcome{agenttest.Exits(), agenttest.Exits()}, reviewThenMove},
		"the branch moved after a refused return": {[]agenttest.Outcome{refused}, func(t *testing.T, f testCrew, task Task, a *watchedAgent, wt gitRepo) {
			f.leaveACall(t, task, a, func() { <-a.exited })
			move(wt)
			f.advanceOnce(t, task, a) // it refuses the return
		}},
		"the branch moved between two runs": {[]agenttest.Outcome{agenttest.Exits()}, func(t *testing.T, f testCrew, task Task, a *watchedAgent, wt gitRepo) {
			a.exit = func(err error) error { a.exit = nil; move(wt); return err }
			f.runReviewers(t, task, a, "")
		}},
		"the base moved under the same head": {[]agenttest.Outcome{reports}, func(t *testing.T, f testCrew, task Task, a *watchedAgent, wt gitRepo) {
			move(wt)
			f.runReviewers(t, task, a, "")
			wt.git("push", "-q", "origin", "HEAD~1:main")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "no")
			a := watched(t, append(c.before, agenttest.Returns(claudeReports(claudeFound)))...)
			c.first(t, f, task, a, gitRepo{t, task.Worktree()})
			got, err := f.runReviewers(t, task, a, "")
			if err != nil || len(got.Findings) != 1 || len(a.started) != len(c.before)+1 {
				t.Fatalf("the review = %+v, %v after %d runs, want the report of run %d", got, err, len(a.started), len(c.before)+1)
			}
			if last := a.started[len(c.before)]; last.Resume || !strings.Contains(last.Prompt, "# Review a change") || strings.Contains(last.Prompt, "crew refused") {
				t.Errorf("the run for the new range is %+v, want a fresh session with its brief alone", last)
			}
		})
	}
}

// A question from the Claude reviewer stops the task until it's answered. The
// review then starts again, with the answer.
func TestAReviewersQuestionStopsTheTask(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexReports())
	a := watched(t, agenttest.Returns(asks), agenttest.Returns(claudeReports()))
	if err := f.drive(task, a, stepPrompt); err != nil || lastStep(t, task) != "blocked" {
		t.Fatalf("the driver = %v, with the task at %s, want it blocked", err, lastStep(t, task))
	}
	answerOpen(t, task, "Drop it.")
	f.drive(task, a, stepPrompt)
	if reviews, err := task.AutomatedReviews(); err != nil || len(reviews) != 1 {
		t.Errorf("the reviews on record are %+v, %v, want the one started again", reviews, err)
	}
	if len(a.started) < 2 || a.started[1].Resume || !strings.Contains(a.started[1].Prompt, "# Review a change") || !strings.Contains(a.started[1].Prompt, "Drop it.") {
		t.Errorf("the reviewer ran as %+v, want a fresh session with the review's prompt and the answer", a.started)
	}
}

// Every run of a reviewer is given its brief alone, whatever the other found: the
// prompt for the review's range, with the briefing whole. Codex's is held to
// CodexSchema.
func TestEachReviewerIsGivenItsBrief(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(fakeCodex{Exit: 1}, codexReports(codexFound))
	a := watched(t, agenttest.Exits(), agenttest.Returns(claudeReports(claudeFound)))
	const earlier = "/runs/earlier-reviews.md"
	if _, err := f.runReviewers(t, task, a, earlier); err != nil {
		t.Fatal(err)
	}
	project, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	r, err := nextReviewRange(task)
	if err != nil {
		t.Fatal(err)
	}
	type given struct{ prompt, root string }
	received := map[string][]given{}
	for _, spec := range a.started {
		received[reviewerClaude] = append(received[reviewerClaude], given{spec.Prompt, spec.Group.Dir})
	}
	for _, run := range f.fakes.codex.Received {
		received[reviewerCodex] = append(received[reviewerCodex], given{run.Prompt, run.Root})
		if run.Schema != string(worker.CodexSchema()) {
			t.Errorf("Codex is held to\n%s\nwant CodexSchema's", run.Schema)
		}
	}
	for _, reviewer := range reviewers {
		dirs, _ := filepath.Glob(f.path("runs", "p", testTask, "review-*", reviewer))
		if len(dirs) != 1 {
			t.Fatalf("%s's briefs are in %q, want one directory", reviewer, dirs)
		}
		briefing, _ := os.ReadFile(filepath.Join(dirs[0], "briefing.md"))
		want, err := briefReviewer(project, task, reviewer, r, dirs[0], earlier)
		if err != nil {
			t.Fatal(err)
		}
		if whole, err := reviewBriefing(project, task, r, want.root()); err != nil || string(briefing) != whole {
			t.Errorf("%s's briefing is\n%s\nwant, %v,\n%s", reviewer, briefing, err, whole)
		}
		if brief := (given{want.prompt, want.root()}); !reflect.DeepEqual(received[reviewer], []given{brief, brief}) {
			t.Errorf("%s was given\n%+v\nwant its brief in each of two runs:\n%+v", reviewer, received[reviewer], brief)
		}
	}
}
