package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// advanceOnce has a driver do the next thing the task needs, and stop there: at
// Reviewing, its whole review, up to the commit of the move the review leads to.
func (f testCrew) advanceOnce(t *testing.T, task Task, a agent.Agent) {
	t.Helper()
	d, p := f.driverOf(t, task, a)
	if _, err := d.advance(p); err != nil {
		t.Fatal(err)
	}
}

// ofReviews are those of records that are a review, a finding or a move, in order.
func ofReviews(records []Record) []Payload {
	var kept []Payload
	for _, r := range records {
		if r.AutomatedReview() != nil || r.Finding() != nil || r.Stepped() != nil {
			kept = append(kept, r.Payload)
		}
	}
	return kept
}

// The review's record, each reviewer's findings and the move go in one commit, with
// everything the review returned. Two reviewers' findings on one defect are two.
func TestAReviewIsRecordedWholeWithItsMove(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(fakeCodex{Exit: 1}, codexReports(codexFound))
	before, from := len(recordsAfter(t, task, 0)), gitRepo{t, f.Home}.git("rev-parse", "HEAD")
	f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(claudeFound))))

	records := recordsAfter(t, task, before)
	got := ofReviews(records)
	if len(got) != 4 {
		t.Fatalf("the review left %+v, want a review, two findings and a move", got)
	}
	wt := gitRepo{t, task.Worktree()}
	fork, head := wt.git("rev-parse", "origin/main"), wt.git("rev-parse", "HEAD")
	review := *got[0].(*AutomatedReview)
	if runs := review.CodexRuns; len(runs) != 2 || !strings.HasPrefix(runs[0].Failed, "codex exited with status 1") || runs[1].Failed != "" || !strings.HasPrefix(runs[1].Cost, "1,700 tokens (1,500 input") {
		t.Errorf("the review holds the runs of Codex %+v, want one that failed, then the one that reported, each with its cost", runs)
	}
	review.CodexRuns = nil
	read, err := patchesOf(wt.repo, fork+".."+head)
	if err != nil || len(read) == 0 {
		t.Fatalf("the branch's patches are %v, %v, want some", read, err)
	}
	if want := (AutomatedReview{Number: 1, From: fork, Fork: fork, Head: head, Read: read, Reviewers: reviewers, FindingCount: 2}); !reflect.DeepEqual(review, want) {
		t.Errorf("the review is recorded as\n%+v\nwant\n%+v", review, want)
	}
	id := newestReview(records).ID
	for i, want := range []Finding{
		{Review: id, Number: 1, Reviewer: reviewerClaude, Title: claudeFound.Title, Severity: SeverityMustFix, Place: claudeFound.Place, Text: claudeFound.Text},
		{Review: id, Number: 2, Reviewer: reviewerCodex, Title: codexFound.Title, Severity: SeverityShouldFix, PreExisting: true, Place: codexFound.Place, Text: codexFound.Text},
	} {
		if finding := *got[i+1].(*Finding); !reflect.DeepEqual(finding, want) {
			t.Errorf("finding %d is recorded as\n%+v\nwant\n%+v", i+1, finding, want)
		}
	}

	commits := f.recordCommits(t, task, from)
	if want := "automated_review finding finding stepped "; commits[len(commits)-1] != want {
		t.Errorf("the ledger's commits added %q, want the last to add %q", commits, want)
	}
}

// Codex may be turned off after a driver that ran it stopped. The review the next
// driver records was made by the Claude reviewer alone, and still says what Codex cost.
func TestAReviewKeepsCodexsRunsOnceCodexIsOff(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexReports())
	a := watched(t, agenttest.EndsWith(limitOver), agenttest.Returns(claudeReports()))
	a.starting = func(agent.Spec) error {
		waitUntil(t, "Codex had reported", func() bool { return codexEnds(t, task) == 1 })
		return nil
	}
	f.runReviewers(t, task, a, "")
	f.setting(t, "CODEX_REVIEW=no")
	f.advanceOnce(t, task, a)
	reviews, err := task.AutomatedReviews()
	if err != nil || len(reviews) != 1 || !slices.Equal(reviews[0].Reviewers, []string{reviewerClaude}) || len(reviews[0].CodexRuns) != 1 {
		t.Errorf("the reviews on record are %+v, %v, want one by claude alone, with the run of Codex before it", reviews, err)
	}
}

// Any finding, whatever its severity, sends the task to AddressingReview. With none
// it goes to the hand-over, by a move that says whether the Claude reviewer
// reported.
func TestReviewMove(t *testing.T) {
	step := worker.Reviewing{Review: 1}
	nitpick := []worker.Finding{{Reviewer: reviewerCodex, ReportedFinding: worker.ReportedFinding{Title: "A typo", Severity: "nitpick"}}}
	for name, c := range map[string]struct {
		findings []worker.Finding
		failed   []string
		move, to string
	}{
		"nothing found":                {nil, nil, "Clean", "handing-over"},
		"only a nitpick":               {nitpick, nil, "Found", "addressing-review"},
		"Claude failed, Codex found":   {nitpick, []string{reviewerClaude}, "Found", "addressing-review"},
		"Claude failed, nothing found": {nil, []string{reviewerClaude}, "Incomplete", "handing-over"},
		"neither reported":             {nil, reviewers, "Incomplete", "handing-over"},
		"Codex failed, nothing found":  {nil, []string{reviewerCodex}, "Clean", "handing-over"},
	} {
		if got := reviewMove(step, worker.Reviewed{Reviewers: reviewers, Failed: c.failed, Findings: c.findings}); got.name != c.move || got.to.Name() != c.to {
			t.Errorf("%s: the review leads to %s, by %s, want %s, by %s", name, got.to.Name(), got.name, c.to, c.move)
		}
	}
}

// Once a review's move is on record, the next driver goes on from there, and runs no
// reviewer.
func TestAReviewOnRecordIsntRunAgain(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	f.codexRuns(codexReports())
	f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(claudeFound))))
	before, codexRan := len(recordsAfter(t, task, 0)), len(f.fakes.codex.Received)
	if to := f.driveOn(t, task); to != "addressing-review" {
		t.Errorf("the next driver came to the work of %q, want addressing-review", to)
	}
	for _, r := range recordsAfter(t, task, before) {
		if r.Called() != nil && r.Called().Role == agent.Reviewer {
			t.Errorf("the next driver ran the Claude reviewer again: %+v", r.Called())
		}
	}
	if n := len(f.fakes.codex.Received); n != codexRan {
		t.Errorf("the next driver ran Codex %d time(s), want none", n-codexRan)
	}
}

// The latest finding of a defect is the last one raised whose repeats lead back to
// the same first finding, leaving out a repeat its author found is none.
func TestLatestOfDefect(t *testing.T) {
	raised := func(repeats string) testFinding {
		return handled(Finding{Severity: SeverityMustFix, Repeats: repeats}, OutcomeFixed, inCommits("abc1234"))
	}
	notARepeat := raised("1.1")
	notARepeat.Outcome.Repeat = false
	matched := func(repeats string) testFinding { return raised(repeats).sameAs(1) }
	for name, c := range map[string]struct {
		since       [][]testFinding // the findings of reviews 2, 3, …, after 1.1
		named, want string
	}{
		"raised once":                                  {nil, "1.1", "1.1"},
		"another defect raised since":                  {[][]testFinding{{raised("")}}, "1.1", "1.1"},
		"raised again":                                 {[][]testFinding{{raised(""), raised("1.1")}}, "1.1", "2.2"},
		"a repeat of a repeat":                         {[][]testFinding{{raised("1.1")}, {raised("2.1")}}, "1.1", "3.1"},
		"two repeats of the first":                     {[][]testFinding{{raised("1.1")}, {raised("1.1")}}, "2.1", "3.1"},
		"a repeat its author found is none":            {[][]testFinding{{notARepeat}}, "1.1", "1.1"},
		"the second of two in one review":              {[][]testFinding{{raised("1.1"), raised("1.1")}}, "1.1", "2.2"},
		"named by the first of those two":              {[][]testFinding{{raised("1.1"), raised("1.1")}}, "2.1", "2.2"},
		"matched with one that repeats it":             {[][]testFinding{{raised("1.1"), matched("")}}, "1.1", "2.1"},
		"a repeat its match alone marks":               {[][]testFinding{{raised(""), matched("1.1")}}, "1.1", "2.1"},
		"a repeat of a matched finding":                {[][]testFinding{{raised(""), matched("")}, {raised("2.2")}}, "2.1", "3.1"},
		"of two that matched ones repeat, the first":   {[][]testFinding{{raised("")}, {raised("1.1"), matched("2.1")}}, "1.1", "3.1"},
		"of two that matched ones repeat, the second":  {[][]testFinding{{raised("")}, {raised("1.1"), matched("2.1")}}, "2.1", "3.1"},
		"raised again since matched ones repeated two": {[][]testFinding{{raised("")}, {raised("1.1"), matched("2.1")}, {raised("3.1")}}, "2.1", "4.1"},
	} {
		t.Run(name, func(t *testing.T) {
			var rs testRecords
			ids := rs.raised(t, append([][]testFinding{{raised("")}}, c.since...)...)
			reviews := reviewRecords(rs)
			named, err := findingRecord(Task{}, reviews, c.named)
			if err != nil {
				t.Fatal(err)
			}
			if got := latestOfDefect(reviews, named.ID).ID; got != ids[c.want] {
				t.Errorf("the latest finding of %s's defect is %s, want %s of %v", c.named, got, c.want, ids)
			}
		})
	}
}

// A repeat is flipped when the finding it repeats was settled as not a defect and
// it's held at must fix or should fix.
func TestARepeatIsFlipped(t *testing.T) {
	notADefect := testFinding{Finding: Finding{Severity: SeverityMustFix}, outcome: "not a defect: `a.go:1` checks it"}
	for name, c := range map[string]struct {
		earlier  testFinding
		severity Severity
		want     bool
	}{
		"not a defect, held at must fix":   {notADefect, SeverityMustFix, true},
		"not a defect, held at should fix": {notADefect, SeverityShouldFix, true},
		"not a defect, held at fix later":  {notADefect, SeverityFixLater, false},
		"withdrawn":                        {testFinding{Finding: Finding{Severity: SeverityWithdrawn}, outcome: "withdrawn in round 1"}, SeverityMustFix, true},
		"left for the user":                {testFinding{Finding: Finding{Severity: SeverityMustFix}, outcome: "left for the user: a cost"}, SeverityMustFix, false},
	} {
		t.Run(name, func(t *testing.T) {
			var rs testRecords
			rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1, Reviewers: reviewers}, c.earlier)
			earlier := recordedReviews(rs)[0].Findings[0]
			if got := (Finding{Severity: c.severity, PreExisting: true}).repeating(earlier); got.Flipped != c.want || got.Repeats != earlier.ID || !got.PreExisting {
				t.Errorf("it's recorded as %+v, want it flipped: %v, a repeat of %s and still pre-existing", got, c.want, earlier.ID)
			}
		})
	}
}

// A finding marked a repeat is recorded as repeating the latest finding of its defect,
// and is flipped by how that one was settled. A review that was never all recorded
// doesn't count: the new review takes its place.
func TestARepeatIsRecordedAgainstTheLatestFinding(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "no")
	raised := func(repeats, outcome string) testFinding {
		return testFinding{Finding: Finding{Title: "Raised before", Severity: SeverityMustFix, Repeats: repeats}, outcome: outcome}
	}
	var rs testRecords
	first := rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1, Reviewers: reviewers}, raised("", "fixed in abc1234"))[0]
	latest := rs.review(t, "2026-11-20 11:00", AutomatedReview{Number: 2, Reviewers: reviewers}, raised(first, "not a defect: `a.go:1` checks it"))[0]
	partial := rs.add(t, "2026-11-20 12:00", &AutomatedReview{Number: 3, Reviewers: reviewers, FindingCount: 2})
	rs.add(t, "2026-11-20 12:00", &Finding{Review: partial, Number: 1, Title: "Raised again", Severity: SeverityMustFix, Repeats: latest})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	before := len(recordsAfter(t, task, 0))
	f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(worker.ReportedFinding{Title: "Held again", Severity: "must fix", Repeats: "1.1"}))))
	if got := ofReviews(recordsAfter(t, task, before))[1].(*Finding); got.Repeats != latest || !got.Flipped {
		t.Errorf("the finding repeats %s, flipped %v, want 2.1, %s, flipped", got.Repeats, got.Flipped, latest)
	}
}

// A review is numbered on from the newest one, whatever its number in the pass. One
// whose findings were never all recorded has its number and its place taken.
func TestAReviewsNumberFollowsTheNewest(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		count, number int
		replaces      bool
	}{"one that's whole": {0, 4, false}, "one with a finding missing": {1, 3, true}} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "no")
			var rs testRecords
			newest := rs.add(t, "2026-11-20 10:00", &AutomatedReview{Number: 3, Reviewers: reviewers, FindingCount: c.count})
			if err := task.AddRecords(rs...); err != nil {
				t.Fatal(err)
			}
			before := len(recordsAfter(t, task, 0))
			f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports())))
			got := ofReviews(recordsAfter(t, task, before))[0].(*AutomatedReview)
			if got.Number != c.number || (got.Replaces == newest) != c.replaces {
				t.Errorf("the review is number %d, in place of %q, want %d, and that it replaces %s: %v", got.Number, got.Replaces, c.number, newest, c.replaces)
			}
		})
	}
}

// A review of commits the branch no longer holds is never recorded. The task stays
// at its step, for the next driver to review what the branch holds.
func TestAReviewOfCommitsTheBranchDroppedIsntRecorded(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "no")
	wt := gitRepo{t, task.Worktree()}
	head := wt.git("rev-parse", "HEAD")
	a := watched(t, agenttest.Returns(claudeReports(claudeFound)))
	a.exit = func(err error) error { wt.git("commit", "-q", "--amend", "-m", "Add a cache, again"); return err }
	err := f.drive(task, a, stepPrompt)
	if want := head + " isn't on " + testBranch; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the driver = %v, want it to stop since %s", err, want)
	}
	if reviews, err := task.AutomatedReviews(); err != nil || len(reviews) > 0 || lastStep(t, task) != "reviewing" {
		t.Errorf("the task is at %s with the reviews %+v, %v, want it at reviewing with none", lastStep(t, task), reviews, err)
	}
}

// A review's range is commits of the task's branch in order: the fork point, then
// FROM, then HEAD, with a commit between FROM and HEAD.
func TestBranchRangeRefusals(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	wt := gitRepo{t, f.worktree()}
	c := []string{wt.git("rev-parse", "HEAD")}
	for i := range 3 {
		c = append(c, wt.commit(fmt.Sprint("commit ", i+1)))
	}
	elsewhere := gitRepo{t, f.repo}.commit("on main")

	for _, r := range []struct{ branch, from, fork, head, want string }{
		{testBranch, "nope", c[0], c[1], "crew can't find a commit 'nope' in " + f.repo},
		{"gone", c[0], c[0], c[1], "crew can't find the task's branch gone in " + f.repo},
		{testBranch, c[0], c[0], elsewhere, elsewhere + " isn't on " + testBranch},
		{testBranch, c[1], c[0], c[1], c[1] + ".." + c[1] + " holds no commits"},
		{testBranch, c[2], c[0], c[1], c[2] + " doesn't come before " + c[1] + " on " + testBranch},
		{testBranch, c[1], c[2], c[3], "the fork point " + c[2] + " doesn't come before " + c[1] + " on " + testBranch},
	} {
		if _, _, _, err := branchRange(f.repo, r.branch, r.from, r.fork, r.head); err == nil || err.Error() != r.want {
			t.Errorf("branchRange of %s..%s on %s = %v, want %q", r.from, r.head, r.branch, err, r.want)
		}
	}
}

// The next review's reviewers get a file of the earlier ones, told from the records
// alone: a finding the driver recorded in its reviewer's words, and an older one,
// with no reviewer, with no more than its record holds.
func TestTheNextReviewIsGivenTheEarlierOnes(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "yes")
	var rs testRecords
	rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1, From: "f1", Head: "h1", Fork: "f1", Reviewers: reviewers},
		testFinding{Finding: Finding{Title: "The key is wrong", Severity: SeverityMustFix, PreExisting: true}, outcome: "left for the user: a cost", decision: "Take the fix"})
	rs.review(t, "2026-11-20 11:00", AutomatedReview{Number: 2, From: "h1", Head: "h2", Fork: "f1", Reviewers: reviewers})
	rs.add(t, "2026-11-20 12:00", &AutomatedReview{Number: 3, Reviewers: reviewers, FindingCount: 1}) // its finding was never recorded
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	// The driver's review takes review 3's place. One of its two findings gets an outcome.
	f.codexRuns(codexReports(codexFound))
	f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(claudeFound))))
	records := recordsAfter(t, task, 0)
	review := newestReview(records)
	add(t, task, Record{Payload: &FindingOutcome{Finding: review.findings[0].ID, Kind: OutcomeLeftForUser, Verdict: VerdictDisagree, Severity: SeverityDisputed}})

	// The next review, whose reviewers are given the file.
	f.enter(t, task, worker.Reviewing{Review: 2})
	wt := gitRepo{t, task.Worktree()}
	wt.commit("Expire the cache", "cache.go", "package b\n")
	a := watched(t, agenttest.Returns(claudeReports()))
	f.advanceOnce(t, task, a)

	at := review.AutomatedReview()
	want := "### Automated review 1\n- Range: `f1..h1` (fork point `f1`)\n\n" +
		"#### 1. [must fix] The key is wrong\n- Agreed severity: pre-existing: must fix\n- Outcome: left for the user: a cost\n- The user decided: Take the fix\n\n" +
		"### Automated review 2\n- Range: `h1..h2` (fork point `f1`)\n\nNo findings.\n\n" +
		"### Automated review 3\n- Range: `" + at.From + ".." + at.Head + "` (fork point `" + at.Fork + "`)\n\n" +
		"#### 1. [must fix] The cache never expires — `cache.go:1`\n- Finding:\n  > It serves old results.\n- Agreed severity: disputed\n- Outcome: left for the user\n\n" +
		"#### 2. [should fix] Stale entries [nitpick] — `cache.go:1`\n- Finding:\n  > must fix: entries outlive their data.\n  > Earlier: new\n- Agreed severity: pre-existing: should fix\n- Outcome: none yet\n"
	files, _ := filepath.Glob(f.path("runs", "p", testTask, "earlier-reviews-*.md"))
	runs := f.fakes.codex.Received
	path := ""
	for _, file := range files {
		if strings.Contains(a.started[0].Prompt, file) && strings.Contains(runs[len(runs)-1].Prompt, file) {
			path = file
		}
	}
	got, _ := os.ReadFile(path)
	if string(got) != want {
		t.Errorf("both reviewers were given %q, one of %q, which holds\n%s\nwant\n%s", path, files, got, want)
	}
}

// The first review's reviewers are told of no earlier ones.
func TestTheFirstReviewIsGivenNoEarlierOnes(t *testing.T) {
	t.Parallel()
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Returns(claudeReports()))
	f.advanceOnce(t, task, a)
	if files, _ := filepath.Glob(f.path("runs", "p", testTask, "earlier-reviews-*")); len(files) > 0 || strings.Contains(a.started[0].Prompt, "Earlier reviews") {
		t.Errorf("the reviewer was given %q and the prompt\n%s\nwant nothing of earlier reviews", files, a.started[0].Prompt)
	}
}
