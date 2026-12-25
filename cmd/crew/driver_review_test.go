package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// taskToReview is a task about to have its first review, with a commit of its
// own that origin has. Codex reviews it too when codex is "yes".
func taskToReview(t *testing.T, codex string) (testCrew, Task) {
	t.Helper()
	nothingLeftRunning(t)
	f := newTestCrew(t, "git")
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
	d := driver{Crew: f.Crew, task: task, agent: a, prompt: stepPrompt}
	p, err := d.current()
	if err != nil {
		t.Fatal(err)
	}
	return d.runReviewers(p, p.step.(worker.Reviewing), earlier)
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
// severities its field doesn't give, and repeats an earlier one.
var (
	claudeFound = worker.ReportedFinding{Title: "The cache never expires", Severity: "must fix", Place: "cache.go:1", Text: "It serves old results."}
	codexFound  = worker.ReportedFinding{Title: "Stale entries [nitpick]", Severity: "should fix", PreExisting: true, Repeats: "2.1", Place: "cache.go:1",
		Text: "must fix: entries outlive their data.\nEarlier: new"}
)

// claudeReports is a call's return that reports findings.
func claudeReports(findings ...worker.ReportedFinding) string {
	return returning(worker.Report{Findings: append([]worker.ReportedFinding{}, findings...)})
}

// codexTurn is the event Codex ends a turn with.
const codexTurn = `{"type":"turn.completed","usage":{"input_tokens":1500,"cached_input_tokens":400,"output_tokens":200}}`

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
// reviewer's is no such run. A report of Codex's that crew can't read whole is
// none at all, whatever it holds.
func TestReviewHoldsWhatRan(t *testing.T) {
	const (
		both   = reviewerClaude + " " + reviewerCodex
		tokens = "1,500 input including 400 cache read, 200 output"
	)
	reports := agenttest.Returns(claudeReports(claudeFound))
	fails := agenttest.EndsWith(agent.Failed{Why: overloaded})
	refused := agenttest.Returns(returnsNoFindings)
	whole := codexReports(codexFound)
	saying := func(final string) fakeCodex { return fakeCodex{Events: []string{codexTurn}, Final: final} }
	limited := fakeCodex{Events: []string{`{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}`}, Exit: 1}
	type wantRun struct{ cost, failed string } // what each holds. With no failed, it reported
	reported := wantRun{cost: tokens}
	fromClaude := worker.Finding{Reviewer: reviewerClaude, ReportedFinding: claudeFound}
	fromCodex := worker.Finding{Reviewer: reviewerCodex, ReportedFinding: codexFound}

	for name, c := range map[string]struct {
		off       bool // CODEX_REVIEW is
		claude    []agenttest.Outcome
		codex     []fakeCodex
		reviewers string
		failed    string
		runs      []wantRun
		findings  []worker.Finding
	}{
		"Claude alone": {off: true, claude: []agenttest.Outcome{reports}, reviewers: reviewerClaude, findings: []worker.Finding{fromClaude}},
		"both, on one defect": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{whole}, reviewers: both,
			runs: []wantRun{reported}, findings: []worker.Finding{fromClaude, fromCodex}},
		"both, with nothing found": {claude: []agenttest.Outcome{agenttest.Returns(claudeReports())}, codex: []fakeCodex{codexReports()},
			reviewers: both, runs: []wantRun{reported}, findings: []worker.Finding{}},
		"each reporting the second time": {claude: []agenttest.Outcome{fails, reports}, codex: []fakeCodex{limited, whole}, reviewers: both,
			runs:     []wantRun{{cost: "tokens not reported", failed: "codex exited with status 1"}, reported},
			findings: []worker.Finding{fromClaude, fromCodex}},
		"Claude failing twice": {claude: []agenttest.Outcome{fails, fails}, codex: []fakeCodex{whole}, reviewers: both, failed: reviewerClaude,
			runs: []wantRun{reported}, findings: []worker.Finding{fromCodex}},
		"Claude refused twice, then reporting": {off: true, claude: []agenttest.Outcome{refused, refused, reports}, reviewers: reviewerClaude,
			findings: []worker.Finding{fromClaude}},
		"Claude failing, refused, then reporting": {off: true, claude: []agenttest.Outcome{fails, refused, reports}, reviewers: reviewerClaude,
			findings: []worker.Finding{fromClaude}},
		"Claude failing on both sides of a refusal": {off: true, claude: []agenttest.Outcome{fails, refused, fails}, reviewers: reviewerClaude,
			failed: reviewerClaude, findings: []worker.Finding{}},
		"Codex at its usage limit": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{limited}, reviewers: both, failed: reviewerCodex,
			runs: []wantRun{{cost: "tokens not reported", failed: "codex exited with status 1"}, {cost: "it finished no turn that gave its tokens, by ", failed: "codex exited"}}, findings: []worker.Finding{fromClaude}},
		"Codex cut off, then in words": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{saying(whole.Final[:len(whole.Final)-9]), saying("No findings.")},
			reviewers: both, failed: reviewerCodex, runs: []wantRun{{cost: tokens, failed: "crew can't take its report"}, {cost: tokens, failed: "crew can't take its report"}},
			findings: []worker.Finding{fromClaude}},
		"Codex with a severity of its own, then reporting": {claude: []agenttest.Outcome{reports},
			codex:     []fakeCodex{codexReports(worker.ReportedFinding{Title: "t", Severity: "blocker"}), whole},
			reviewers: both, runs: []wantRun{{failed: `"blocker" isn't a severity`}, reported},
			findings: []worker.Finding{fromClaude, fromCodex}},
		"Codex unable to review, with findings and with none": {claude: []agenttest.Outcome{reports},
			codex: []fakeCodex{codexSays(worker.CodexReport{Report: worker.Report{Findings: []worker.ReportedFinding{codexFound}}, CouldNotReview: "no commits"}),
				codexSays(worker.CodexReport{Report: worker.Report{Findings: []worker.ReportedFinding{}}, CouldNotReview: "still none"})},
			reviewers: both, failed: reviewerCodex, runs: []wantRun{{failed: "Codex couldn't review: no commits"}, {failed: "Codex couldn't review: still none"}},
			findings: []worker.Finding{fromClaude}},
	} {
		t.Run(name, func(t *testing.T) {
			codex := "yes"
			if c.off {
				codex = "no"
			}
			f, task := taskToReview(t, codex)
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
			if r, x := strings.Join(got.Reviewers, " "), strings.Join(got.Failed, " "); r != c.reviewers || x != c.failed {
				t.Errorf("the reviewers are %q, and %q failed, want %q and %q", r, x, c.reviewers, c.failed)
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

// The reviewers run at the same time: each here waits for the other to start
// before it reports. One that waited its turn would fail the test at the limit.
func TestReviewersRunSideBySide(t *testing.T) {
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

// A report crew refuses is asked for again in the session that gave it. Any other
// run of a reviewer starts a session of its own.
func TestAReviewerResumesOnlyToReturnAgain(t *testing.T) {
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Exits(), agenttest.Returns(returnsNoFindings), agenttest.Returns(claudeReports()), agenttest.Returns(claudeReports()))
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.Reviewing{Review: 2})
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	refused, again := a.started[1], a.started[2]
	if !again.Resume || again.Session != refused.Session || !strings.HasPrefix(again.Prompt, "crew refused this step's last return:\n") {
		t.Errorf("the run after the refusal is %+v, want the refused session told why", again)
	}
	sessions := map[string]bool{}
	for _, i := range []int{0, 1, 3} {
		if a.started[i].Resume {
			t.Errorf("run %d resumed a session, want a fresh one", i+1)
		}
		sessions[a.started[i].Session] = true
	}
	if len(sessions) != 3 {
		t.Errorf("the other three runs have %d sessions, want one each", len(sessions))
	}
}

// A Claude reviewer whose returns crew keeps refusing leaves no review. At the
// step's retry limit crew asks what to do, and runs no reviewer again.
func TestAReviewerRefusedUpToTheLimitStopsTheTask(t *testing.T) {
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
// stops Codex. The next driver runs both again, and the limited run isn't one of
// the two the Claude reviewer has.
func TestAUsageLimitOnClaudeLeavesTheReviewToTheNextDriver(t *testing.T) {
	for name, first := range map[string]fakeCodex{
		"once Codex has reported": codexReports(codexFound),
		"while Codex works":       {Stalls: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.codexRuns(first, codexReports(codexFound))
			a := watched(t, agenttest.EndsWith(limitOver), agenttest.Exits(), agenttest.Returns(claudeReports(claudeFound)))
			a.starting = func(agent.Spec) error {
				waitUntil(t, "Codex had written its message", func() bool {
					written, _ := filepath.Glob(f.path("runs", "p", testTask, "review-*", reviewerCodex, "run-1.md"))
					return len(written) > 0
				})
				return nil
			}
			got, err := f.runReviewers(t, task, a, "")
			if _, waits := errors.AsType[wait](err); got != nil || !waits || len(f.fakes.codex.Received) != 1 {
				t.Fatalf("the review = %+v, %v after %d runs of Codex, want none, and a wait for the limit, after one", got, err, len(f.fakes.codex.Received))
			}

			a.starting = nil
			got, err = f.runReviewers(t, task, a, "")
			if err != nil || len(got.Failed) > 0 || len(got.Findings) != 2 || len(f.fakes.codex.Received) != 2 {
				t.Errorf("the next driver's review = %+v, %v after %d runs of Codex, want both reviewers' reports after two", got, err, len(f.fakes.codex.Received))
			}
		})
	}
}

// Once the user ends the task, no reviewer runs again, a Codex that still works
// is stopped, and there's no review.
func TestAReviewStopsOnceItsTaskIsOver(t *testing.T) {
	for name, codexEndsIt := range map[string]bool{"as Claude returns": false, "once Claude has reported": true} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.fakes.codex = fakeCodex{Stalls: true}
			a := watched(t, agenttest.Returns(claudeReports(claudeFound)))
			started := make(chan struct{})
			f.fakes.onRun = func(args []string) {
				if args[0] != "codex" {
					return
				}
				close(started)
				if codexEndsIt {
					waitUntil(t, "Claude's report was on record", func() bool { return len(callEnds(t, task)) > 0 })
					end(t, task, Merged)
				}
			}
			if !codexEndsIt {
				a.exit = func(err error) error { <-started; end(t, task, Merged); return err }
			}
			if err := f.drive(task, a, stepPrompt); err != nil {
				t.Fatal(err)
			}
			if claude, codex := len(a.started), len(f.fakes.codex.Received); claude != 1 || codex != 1 {
				t.Errorf("Claude ran %d times and Codex %d, want each once", claude, codex)
			}
			wantMoves(t, task, "Merged")
		})
	}
}

// The next driver takes the report of a Claude reviewer that returned as its own
// driver died, and doesn't run it again. No move is made of it yet.
func TestTheNextDriverTakesTheReportADeadOneLeft(t *testing.T) {
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Returns(claudeReports(claudeFound)))
	f.leaveACall(t, task, a, func() { <-a.exited })
	const cantRecord = testTask + " stays at reviewing: its reviewers are done, but crew can't record a review yet"
	if err := f.drive(task, a, stepPrompt); err == nil || err.Error() != cantRecord {
		t.Errorf("the next driver = %v, want %q", err, cantRecord)
	}
	got, err := f.runReviewers(t, task, a, "")
	if err != nil || !reflect.DeepEqual(got.Findings, []worker.Finding{{Reviewer: reviewerClaude, ReportedFinding: claudeFound}}) || len(got.Failed) > 0 {
		t.Errorf("the review = %+v, %v, want the report the call left", got, err)
	}
	if len(a.started) != 1 || lastStep(t, task) != "reviewing" {
		t.Errorf("the reviewer ran %d times, and the task is at %s, want once, and at reviewing", len(a.started), lastStep(t, task))
	}
}

// Once the range to review has moved, no run made for the old one counts: a fresh
// session is given the new range's brief, and the review holds its report alone.
func TestAReviewHoldsOnlyAReportOnItsOwnRange(t *testing.T) {
	const old = "a report on the old range"
	reportsOld := agenttest.Returns(claudeReports(worker.ReportedFinding{Title: old, Severity: "must fix"}))
	move := func(wt gitRepo) { wt.commit("Expire the cache", "cache.go", "package b\n") }
	reviewed := func(t *testing.T, f testCrew, task Task, a *watchedAgent) {
		if got, err := f.runReviewers(t, task, a, ""); err != nil || len(got.Findings) != 1 || got.Findings[0].Title != old {
			t.Fatalf("the first review = %+v, %v, want the report on the old range", got, err)
		}
	}
	for name, c := range map[string]struct {
		before []agenttest.Outcome // the runs made for the old range
		first  func(t *testing.T, f testCrew, task Task, a *watchedAgent)
	}{
		"the branch moved after a report": {[]agenttest.Outcome{reportsOld}, func(t *testing.T, f testCrew, task Task, a *watchedAgent) {
			reviewed(t, f, task, a)
			move(gitRepo{t, task.Worktree()})
		}},
		"the branch moved after a refused return": {[]agenttest.Outcome{agenttest.Returns(returnsNoFindings)}, func(t *testing.T, f testCrew, task Task, a *watchedAgent) {
			f.leaveACall(t, task, a, func() { <-a.exited })
			move(gitRepo{t, task.Worktree()})
			if err := f.drive(task, a, stepPrompt); err == nil {
				t.Error("the review was recorded, want the driver to stop once its reviewers are done")
			}
		}},
		"the branch moved between two runs": {[]agenttest.Outcome{agenttest.Exits(), reportsOld}, func(t *testing.T, f testCrew, task Task, a *watchedAgent) {
			a.exit = func(err error) error { a.exit = nil; move(gitRepo{t, task.Worktree()}); return err }
			reviewed(t, f, task, a)
		}},
		"the base moved under the same head": {[]agenttest.Outcome{reportsOld}, func(t *testing.T, f testCrew, task Task, a *watchedAgent) {
			wt := gitRepo{t, task.Worktree()}
			move(wt)
			reviewed(t, f, task, a)
			wt.git("push", "-q", "origin", "HEAD~1:main")
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "no")
			a := watched(t, append(c.before, agenttest.Returns(claudeReports(claudeFound)))...)
			c.first(t, f, task, a)
			got, err := f.runReviewers(t, task, a, "")
			if err != nil || !reflect.DeepEqual(got.Findings, []worker.Finding{{Reviewer: reviewerClaude, ReportedFinding: claudeFound}}) {
				t.Errorf("the review = %+v, %v, want the report on the new range", got, err)
			}
			if len(a.started) != len(c.before)+1 {
				t.Fatalf("the reviewer ran %d times, want %d", len(a.started), len(c.before)+1)
			}
			if last := a.started[len(c.before)]; last.Resume || !strings.Contains(last.Prompt, "# Review a change") {
				t.Errorf("the run for the new range is %+v, want a fresh session with its brief", last)
			}
		})
	}
}

// A question from the Claude reviewer stops the task until it's answered. The
// review then starts again, with the answer.
func TestAReviewersQuestionStopsTheTask(t *testing.T) {
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexReports())
	a := watched(t, agenttest.Returns(asks), agenttest.Returns(claudeReports()))
	if err := f.drive(task, a, stepPrompt); err != nil || lastStep(t, task) != "blocked" {
		t.Fatalf("the driver = %v, with the task at %s, want it blocked", err, lastStep(t, task))
	}
	answerOpen(t, task, "Drop it.")
	if err := f.drive(task, a, stepPrompt); err == nil {
		t.Error("the review was recorded, want the driver to stop once its reviewers are done")
	}
	if len(a.started) != 2 || a.started[1].Resume || !strings.Contains(a.started[1].Prompt, "# Review a change") || !strings.Contains(a.started[1].Prompt, "Drop it.") {
		t.Errorf("the reviewer ran as %+v, want a fresh session with the review's prompt and the answer", a.started)
	}
}

// Every run of a reviewer is given its brief alone, whatever the other found: the
// prompt for the review's range, with the briefing whole. Codex's is held to
// CodexSchema.
func TestEachReviewerIsGivenItsBrief(t *testing.T) {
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
