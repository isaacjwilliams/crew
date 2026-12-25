package main

import (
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
	d := driver{Crew: f.Crew, task: task, agent: a, prompt: stepPrompt}
	p, err := d.current()
	if err != nil {
		t.Fatal(err)
	}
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
	f, task := taskToReview(t, "yes")
	f.codexRuns(fakeCodex{Exit: 1}, codexReports(codexFound))
	before := len(recordsAfter(t, task, 0))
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
	if want := (AutomatedReview{Number: 1, From: fork, Fork: fork, Head: head, Reviewers: reviewers, FindingCount: 2}); !reflect.DeepEqual(review, want) {
		t.Errorf("the review is recorded as\n%+v\nwant\n%+v", review, want)
	}
	id := records[slices.IndexFunc(records, func(r Record) bool { return r.AutomatedReview() != nil })].ID
	for i, want := range []Finding{
		{Review: id, Number: 1, Reviewer: reviewerClaude, Title: claudeFound.Title, Severity: SeverityMustFix, Place: claudeFound.Place, Text: claudeFound.Text},
		{Review: id, Number: 2, Reviewer: reviewerCodex, Title: codexFound.Title, Severity: SeverityShouldFix, PreExisting: true, Place: codexFound.Place, Text: codexFound.Text},
	} {
		if finding := *got[i+1].(*Finding); !reflect.DeepEqual(finding, want) {
			t.Errorf("finding %d is recorded as\n%+v\nwant\n%+v", i+1, finding, want)
		}
	}

	path, err := filepath.Rel(f.Home, task.RecordsPath())
	if err != nil {
		t.Fatal(err)
	}
	home := gitRepo{t, f.Home}
	if was := home.git("show", "HEAD~1:"+path); strings.Contains(was, `"automated_review"`) || home.git("status", "--porcelain", path) != "" {
		t.Errorf("the ledger's commit before the last holds\n%s\nwant the review only in the last one, with nothing uncommitted", was)
	}
}

// Any finding, whatever its severity, sends the task to AddressingReview. With none
// it goes to the hand-over, by a move that says whether the Claude reviewer
// reported. The next driver goes on from there, and runs no reviewer.
func TestAReviewsReturnAloneMakesItsMove(t *testing.T) {
	later, nit := claudeFound, claudeFound
	later.Severity, nit.Severity = "fix later", "nitpick"
	exits := []agenttest.Outcome{agenttest.Exits(), agenttest.Exits()}
	for name, c := range map[string]struct {
		claude   []agenttest.Outcome
		codex    fakeCodex
		move, to string
		next     []string // each finding's next step
	}{
		"nothing found":                 {[]agenttest.Outcome{agenttest.Returns(claudeReports())}, codexReports(), "Clean", "handing-over", nil},
		"only small findings":           {[]agenttest.Outcome{agenttest.Returns(claudeReports(later, nit))}, codexReports(), "Found", "addressing-review", []string{"fix later", "nitpick"}},
		"Claude failed, Codex found":    {exits, codexReports(codexFound), "Found", "addressing-review", []string{"should fix"}},
		"Claude failed, nothing found":  {exits, codexReports(), "Incomplete", "handing-over", nil},
		"neither of the two reported":   {exits, fakeCodex{Exit: 1}, "Incomplete", "handing-over", nil},
		"only Codex failed, none found": {[]agenttest.Outcome{agenttest.Returns(claudeReports())}, fakeCodex{Exit: 1}, "Clean", "handing-over", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "yes")
			f.codexRuns(c.codex)
			f.advanceOnce(t, task, watched(t, c.claude...))
			wantMoves(t, task, c.move)
			if to := lastStep(t, task); to != c.to {
				t.Errorf("the task is at %s, want %s", to, c.to)
			}
			reviews, err := task.AutomatedReviews()
			if err != nil || len(reviews) != 1 {
				t.Fatalf("the task's reviews are %+v, %v, want one", reviews, err)
			}
			var open []string
			for _, finding := range reviews[0].Findings {
				if finding.Outcome.Kind == OutcomeOpen {
					open = append(open, string(finding.Severity))
				}
			}
			if !slices.Equal(open, c.next) {
				t.Errorf("the findings with no outcome yet are %q, want %q", open, c.next)
			}

			before, codexRan := len(recordsAfter(t, task, 0)), len(f.fakes.codex.Received)
			if to := f.driveOn(t, task); to != c.to {
				t.Errorf("the next driver came to the work of %q, want %s", to, c.to)
			}
			for _, r := range recordsAfter(t, task, before) {
				if r.Called() != nil && r.Called().Role == agent.Reviewer {
					t.Errorf("the next driver ran the Claude reviewer again: %+v", r.Called())
				}
			}
			if n := len(f.fakes.codex.Received); n != codexRan {
				t.Errorf("the next driver ran Codex %d time(s), want none", n-codexRan)
			}
		})
	}
}

// A finding marked a repeat names the latest finding of its defect. It's flipped
// when that one was settled as not a defect and this one is held at must fix or
// should fix.
func TestARepeatNamesTheLatestFindingOfItsDefect(t *testing.T) {
	notADefect := testFinding{Finding: Finding{Title: "Raised before", Severity: SeverityMustFix}, outcome: "not a defect: `a.go:1` checks it"}
	left := testFinding{Finding: Finding{Title: "Raised before", Severity: SeverityMustFix}, outcome: "left for the user: a cost"}
	fixed := testFinding{Finding: Finding{Title: "Raised before", Severity: SeverityMustFix}, outcome: "fixed in abc1234"}
	unlike := fixed
	unlike.outcome, unlike.Outcome = "", FindingOutcome{Kind: OutcomeFixed, Handling: worker.Handling{Commits: []worker.Commit{worker.Commit(strings.Repeat("a", 40))}},
		Verdict: VerdictAgree, Severity: SeverityMustFix} // the author didn't keep its mark as a repeat
	for name, c := range map[string]struct {
		first       testFinding   // 1.1
		later       []testFinding // 2.1, 2.2, …, each marked a repeat of 1.1
		marks       string        // "" is 1.1
		severity    Severity
		preExisting bool
		repeats     string
		flipped     bool
	}{
		"not a defect, then fixed":                  {first: notADefect, later: []testFinding{fixed}, severity: SeverityMustFix, repeats: "2.1"},
		"not a defect, held at must fix":            {first: notADefect, severity: SeverityMustFix, repeats: "1.1", flipped: true},
		"not a defect, held at should fix":          {first: notADefect, severity: SeverityShouldFix, repeats: "1.1", flipped: true},
		"not a defect, held at fix later":           {first: notADefect, severity: SeverityFixLater, repeats: "1.1"},
		"not a defect, held as pre-existing":        {first: notADefect, severity: SeverityMustFix, preExisting: true, repeats: "1.1", flipped: true},
		"withdrawn, held at must fix":               {first: testFinding{Finding: Finding{Title: "Raised before", Severity: SeverityWithdrawn}, outcome: "withdrawn in round 1"}, severity: SeverityMustFix, repeats: "1.1", flipped: true},
		"left for the user":                         {first: left, severity: SeverityMustFix, repeats: "1.1"},
		"fixed, then not a defect":                  {first: fixed, later: []testFinding{notADefect}, severity: SeverityMustFix, repeats: "2.1", flipped: true},
		"a later one its author found is no repeat": {first: notADefect, later: []testFinding{unlike}, severity: SeverityMustFix, repeats: "1.1", flipped: true},
		"the second of two in the latest review":    {first: notADefect, later: []testFinding{notADefect, fixed}, marks: "2.2", severity: SeverityMustFix, repeats: "2.2"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := taskToReview(t, "no")
			var rs testRecords
			first := rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1, Reviewers: reviewers}, c.first)[0]
			ids := map[string]string{first: "1.1"}
			if len(c.later) > 0 {
				for i := range c.later {
					c.later[i].Repeats = first
				}
				for i, id := range rs.review(t, "2026-11-20 11:00", AutomatedReview{Number: 2, Reviewers: reviewers}, c.later...) {
					ids[id] = "2." + string(rune('1'+i))
				}
			}
			if err := task.AddRecords(rs...); err != nil {
				t.Fatal(err)
			}
			mark := c.marks
			if mark == "" {
				mark = "1.1"
			}
			before := len(recordsAfter(t, task, 0))
			f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(worker.ReportedFinding{Title: "Held again", Severity: string(c.severity), PreExisting: c.preExisting, Repeats: mark}))))
			got := *ofReviews(recordsAfter(t, task, before))[1].(*Finding)
			if ids[got.Repeats] != c.repeats || got.Flipped != c.flipped || got.PreExisting != c.preExisting || got.Severity != c.severity {
				t.Errorf("the finding repeats %s, flipped %v, pre-existing %v, at %s; want %s, %v, %v, %s",
					ids[got.Repeats], got.Flipped, got.PreExisting, got.Severity, c.repeats, c.flipped, c.preExisting, c.severity)
			}
		})
	}
}

// A finding of a review that was never all recorded isn't one a repeat names: the
// new review takes that one's place.
func TestARepeatNamesNoFindingOfAReviewThatIsntWhole(t *testing.T) {
	f, task := taskToReview(t, "no")
	raised := testFinding{Finding: Finding{Title: "Raised before", Severity: SeverityMustFix}, outcome: "fixed in abc1234"}
	var rs testRecords
	first := rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1, Reviewers: reviewers}, raised)[0]
	partial := rs.add(t, "2026-11-20 11:00", &AutomatedReview{Number: 2, Reviewers: reviewers, FindingCount: 2})
	rs.add(t, "2026-11-20 11:00", &Finding{Review: partial, Number: 1, Title: "Raised again", Severity: SeverityMustFix, Repeats: first})
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	before := len(recordsAfter(t, task, 0))
	f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(worker.ReportedFinding{Title: "Held again", Severity: "must fix", Repeats: "1.1"}))))
	if got := ofReviews(recordsAfter(t, task, before))[1].(*Finding); got.Repeats != first {
		t.Errorf("the finding repeats %s, want 1.1, %s", got.Repeats, first)
	}
}

// A review is numbered on from the newest one, whatever its number in the pass. One
// whose findings were never all recorded has its number and its place taken.
func TestAReviewsNumberFollowsTheNewest(t *testing.T) {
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

// The next review's reviewers get a file of the earlier ones, told from the records
// alone: a finding the driver recorded in its reviewer's words, and one crew finding
// recorded with no more than its record holds.
func TestTheNextReviewIsGivenTheEarlierOnes(t *testing.T) {
	f, task := taskToReview(t, "yes")
	var rs testRecords
	rs.review(t, "2026-11-20 10:00", AutomatedReview{Number: 1, From: "f1", Head: "h1", Fork: "f1", Reviewers: reviewers},
		testFinding{Finding: Finding{Title: "The key is wrong", Severity: SeverityMustFix, PreExisting: true}, outcome: "left for the user: a cost", decision: "Take the fix"})
	rs.review(t, "2026-11-20 11:00", AutomatedReview{Number: 2, From: "h1", Head: "h2", Fork: "f1", Reviewers: reviewers})
	rs.add(t, "2026-11-20 12:00", &AutomatedReview{Number: 3, Reviewers: reviewers, FindingCount: 1}) // its finding was never recorded
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	f.codexRuns(codexReports(codexFound))
	f.advanceOnce(t, task, watched(t, agenttest.Returns(claudeReports(claudeFound))))
	records := recordsAfter(t, task, 0)
	review := newestReview(records)
	add(t, task, Record{Payload: &FindingOutcome{Finding: review.findings[0].ID, Kind: OutcomeLeftForUser, Verdict: VerdictDisagree, Severity: SeverityDisputed}})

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
	f, task := taskToReview(t, "no")
	a := watched(t, agenttest.Returns(claudeReports()))
	f.advanceOnce(t, task, a)
	if files, _ := filepath.Glob(f.path("runs", "p", testTask, "earlier-reviews-*")); len(files) > 0 || strings.Contains(a.started[0].Prompt, "Earlier reviews") {
		t.Errorf("the reviewer was given %q and the prompt\n%s\nwant nothing of earlier reviews", files, a.started[0].Prompt)
	}
}
