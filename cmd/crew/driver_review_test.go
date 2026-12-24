package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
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

// The reviewers' findings on one defect, in words of their own. Codex's names
// severities its field doesn't give, and repeats an earlier one.
var (
	claudeFound = worker.Reported{Title: "The cache never expires", Severity: "must fix", Place: "cache.go:1", Text: "It serves old results."}
	codexFound  = worker.Reported{Title: "Stale entries [nitpick]", Severity: "should fix", PreExisting: true, Repeats: "2.1", Place: "cache.go:1",
		Text: "must fix: entries outlive their data.\nEarlier: new"}
)

// claudeReports is a call's return that reports findings.
func claudeReports(findings ...worker.Reported) string {
	return returning(worker.Report{Findings: append([]worker.Reported{}, findings...)})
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
func codexReports(findings ...worker.Reported) fakeCodex {
	return codexSays(worker.CodexReport{Report: worker.Report{Findings: append([]worker.Reported{}, findings...)}})
}

// The review holds what ran and each finding as its reviewer gave it, and a
// reviewer that doesn't report runs once more. A report crew can't read whole is
// none at all, whatever it holds.
func TestReviewHoldsWhatRan(t *testing.T) {
	const (
		both   = reviewerClaude + " " + reviewerCodex
		tokens = "1,500 input including 400 cache read, 200 output"
	)
	reports := agenttest.Returns(claudeReports(claudeFound))
	fails := agenttest.EndsWith(agent.Failed{Why: overloaded})
	refused := agenttest.Returns(`{"result":{"findings":null}}`)
	whole := codexReports(codexFound)
	saying := func(final string) fakeCodex { return fakeCodex{Events: []string{codexTurn}, Final: final} }
	limited := fakeCodex{Events: []string{`{"type":"turn.failed","error":{"message":"You've hit your usage limit."}}`}, Exit: 1}
	fromClaude := worker.Finding{Reviewer: reviewerClaude, Reported: claudeFound}
	fromCodex := worker.Finding{Reviewer: reviewerCodex, Reported: codexFound}

	for name, c := range map[string]struct {
		off       bool // CODEX_REVIEW is
		claude    []agenttest.Outcome
		codex     []fakeCodex
		reviewers string
		failed    string
		runs      []string // for each run of Codex, what its cost holds, and after a "|" why it failed
		findings  []worker.Finding
	}{
		"Claude alone": {off: true, claude: []agenttest.Outcome{reports}, reviewers: reviewerClaude, findings: []worker.Finding{fromClaude}},
		"both, on one defect": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{whole}, reviewers: both,
			runs: []string{tokens}, findings: []worker.Finding{fromClaude, fromCodex}},
		"both, with nothing found": {claude: []agenttest.Outcome{agenttest.Returns(claudeReports())}, codex: []fakeCodex{codexReports()},
			reviewers: both, runs: []string{tokens}, findings: []worker.Finding{}},
		"each reporting the second time": {claude: []agenttest.Outcome{fails, reports}, codex: []fakeCodex{limited, whole}, reviewers: both,
			runs:     []string{"tokens not reported|codex exited with status 1", tokens},
			findings: []worker.Finding{fromClaude, fromCodex}},
		"Claude failing twice": {claude: []agenttest.Outcome{fails, fails}, codex: []fakeCodex{whole}, reviewers: both, failed: reviewerClaude,
			runs: []string{tokens}, findings: []worker.Finding{fromCodex}},
		"Claude refused twice": {off: true, claude: []agenttest.Outcome{refused, refused}, reviewers: reviewerClaude, failed: reviewerClaude,
			findings: []worker.Finding{}},
		"Codex at its usage limit": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{limited}, reviewers: both, failed: reviewerCodex,
			runs: []string{"tokens not reported|codex exited with status 1", "it finished no turn that gave its tokens, by |codex exited"}, findings: []worker.Finding{fromClaude}},
		"Codex cut off, then in words": {claude: []agenttest.Outcome{reports}, codex: []fakeCodex{saying(whole.Final[:len(whole.Final)-9]), saying("No findings.")},
			reviewers: both, failed: reviewerCodex, runs: []string{tokens + "|crew can't take its report", tokens + "|crew can't take its report"},
			findings: []worker.Finding{fromClaude}},
		"Codex with a severity of its own, then unable to review": {claude: []agenttest.Outcome{reports},
			codex:     []fakeCodex{codexReports(worker.Reported{Title: "t", Severity: "blocker"}), codexSays(worker.CodexReport{Report: worker.Report{Findings: []worker.Reported{codexFound}}, CouldNotReview: "no commits"})},
			reviewers: both, failed: reviewerCodex, runs: []string{`|"blocker" isn't a severity`, "|Codex couldn't review: no commits"},
			findings: []worker.Finding{fromClaude}},
	} {
		t.Run(name, func(t *testing.T) {
			codex := "yes"
			if c.off {
				codex = "no"
			}
			f, task := taskToReview(t, codex)
			if len(c.codex) > 0 {
				f.fakes.codex = c.codex[0]
				f.fakes.codex.Then = c.codex[1:]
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
				cost, failed, _ := strings.Cut(c.runs[i], "|")
				if !strings.Contains(run.Cost, cost) || !strings.Contains(run.Failed, failed) || (failed == "") != (run.Failed == "") {
					t.Errorf("run %d of Codex is %+v, want a cost with %q and a failure with %q", i+1, run, cost, failed)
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
	a := watched(t, agenttest.Returns(`{"result":{"findings":null}}`), agenttest.Returns(claudeReports()), agenttest.Returns(claudeReports()))
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.Reviewing{Review: 2})
	if _, err := f.runReviewers(t, task, a, ""); err != nil {
		t.Fatal(err)
	}
	first, again, next := a.started[0], a.started[1], a.started[2]
	if first.Resume || !again.Resume || again.Session != first.Session || !strings.HasPrefix(again.Prompt, "crew refused this step's last return:\n") {
		t.Errorf("the second run is %+v, want the first's session told why its report was refused", again)
	}
	if next.Resume || next.Session == first.Session {
		t.Errorf("the next review runs in the session %s, want a fresh one", next.Session)
	}
}

// A usage limit that stops the Claude reviewer ends the review with no return, and
// stops Codex. The next driver runs both again, and the limited run isn't one of
// the Claude reviewer's two.
func TestAUsageLimitOnClaudeLeavesTheReviewToTheNextDriver(t *testing.T) {
	f, task := taskToReview(t, "yes")
	started := make(chan struct{}, 2)
	f.fakes.onRun = func(args []string) {
		if args[0] == "codex" {
			started <- struct{}{}
		}
	}
	f.fakes.codex = fakeCodex{Stalls: true, Then: []fakeCodex{codexReports(codexFound)}}
	a := watched(t, agenttest.EndsWith(limitOver), agenttest.Exits(), agenttest.Returns(claudeReports(claudeFound)))
	a.starting = func(agent.Spec) error { <-started; return nil }

	got, err := f.runReviewers(t, task, a, "")
	if _, waits := errors.AsType[wait](err); got != nil || !waits {
		t.Fatalf("the review = %+v, %v, want none, and a wait for the limit", got, err)
	}
	a.starting = nil
	got, err = f.runReviewers(t, task, a, "")
	if err != nil || len(got.Failed) > 0 || len(got.Findings) != 2 || len(got.CodexRuns) != 1 {
		t.Errorf("the next driver's review = %+v, %v, want both reviewers' reports, and the one run of Codex it made", got, err)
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
				for codexEndsIt && len(callEnds(t, task)) == 0 {
					time.Sleep(10 * time.Millisecond)
				}
				if codexEndsIt {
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
	if err != nil || !reflect.DeepEqual(got.Findings, []worker.Finding{{Reviewer: reviewerClaude, Reported: claudeFound}}) || len(got.Failed) > 0 {
		t.Errorf("the review = %+v, %v, want the report the call left", got, err)
	}
	if len(a.started) != 1 || lastStep(t, task) != "reviewing" {
		t.Errorf("the reviewer ran %d times, and the task is at %s, want once, and at reviewing", len(a.started), lastStep(t, task))
	}
}

// A question from the Claude reviewer stops the task until it's answered. The
// review then starts again, with the answer.
func TestAReviewersQuestionStopsTheTask(t *testing.T) {
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Returns(asks), agenttest.Returns(claudeReports()))
	if err := f.drive(task, a, stepPrompt); err != nil || lastStep(t, task) != "blocked" {
		t.Fatalf("the driver = %v, with the task at %s, want it blocked", err, lastStep(t, task))
	}
	records := recordsAfter(t, task, 0)
	question := records[slices.IndexFunc(records, func(r Record) bool { return r.Question() != nil })]
	add(t, task, Record{Payload: &Answered{Question: question.ID, Text: "Drop it."}})
	if err := f.drive(task, a, stepPrompt); err == nil {
		t.Error("the review was recorded, want the driver to stop once its reviewers are done")
	}
	if len(a.started) != 2 || a.started[1].Resume || !strings.Contains(a.started[1].Prompt, "# Review a change") || !strings.Contains(a.started[1].Prompt, "Drop it.") {
		t.Errorf("the reviewer ran as %+v, want a fresh session with the review's prompt and the answer", a.started)
	}
}

// Each reviewer's prompt names its range, its copy of the branch, 442's briefing
// and the rubric, and the PR's earlier reviews when there are some.
func TestEachReviewerIsGivenTheRangeAndTheBriefing(t *testing.T) {
	inBackticks := regexp.MustCompile("`(/[^`]+)`")
	for name, earlier := range map[string]string{"a first review": "", "a later review": "/runs/earlier-reviews.md"} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.fakes.codex = codexReports()
			a := watched(t, agenttest.Returns(claudeReports()))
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
			rubric, err := prompts.ReadFile("prompts/review-rubric.md")
			if err != nil {
				t.Fatal(err)
			}
			codex := f.fakes.codex.Received[0]
			for reviewer, given := range map[string]struct{ prompt, root string }{
				reviewerClaude: {a.started[0].Prompt, a.started[0].Group.Dir}, reviewerCodex: {codex.Prompt, codex.Root}} {
				if !strings.Contains(given.prompt, "review `"+r.From+"..HEAD` in `"+given.root+"`") || strings.Contains(given.prompt, "{{") {
					t.Errorf("%s's prompt lacks its range and root:\n%s", reviewer, given.prompt)
				}
				var files []string
				for _, named := range inBackticks.FindAllStringSubmatch(given.prompt, -1) {
					if named[1] != given.root {
						files = append(files, named[1])
					}
				}
				want := 2
				if earlier != "" {
					want = 3
				}
				if len(files) != want || want == 3 && files[2] != earlier || want == 2 && strings.Contains(given.prompt, "Earlier reviews of this PR") {
					t.Fatalf("%s's prompt names the files %q, want its rubric, its briefing and %q", reviewer, files, earlier)
				}
				briefing, err := reviewBriefing(project, task, r, given.root)
				if err != nil {
					t.Fatal(err)
				}
				for i, want := range []string{string(rubric), briefing} {
					if got, _ := os.ReadFile(files[i]); string(got) != want {
						t.Errorf("%s holds\n%s\nwant\n%s", files[i], got, want)
					}
				}
			}
		})
	}
}

// Codex refuses a schema that leaves a field optional, so the fake does too.
func TestFakeCodexRefusesASchemaWithAnOptionalField(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.codex = codexReports()
	dir := t.TempDir()
	call := codexCall{root: dir, prompt: filepath.Join(dir, "prompt"), out: filepath.Join(dir, "out"), schema: filepath.Join(dir, "schema")}
	for schema, status := range map[string]int{string(worker.CodexSchema()): 0, string(worker.Schema[worker.Report]()): 1} {
		for path, text := range map[string]string{call.prompt: "Review.", call.schema: schema} {
			if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if run, err := f.tools.runCodex(t.Context(), call); err != nil || run.status != status {
			t.Errorf("Codex held to\n%s\nexits with %d, %v, want %d", schema, run.status, err, status)
		}
	}
}
