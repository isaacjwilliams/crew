package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const (
	notADefect    = "not a defect: the lock is freed on a.go:9"
	theirDecision = "take the fix"
)

// leftForThem is what was done about a finding whose fix is too much for the PR.
var leftForThem = worker.Handling{Why: "its fix would cross criterion 2"}

// repeated are the findings of an earlier review that those of a later one repeat:
// one left for the user, one settled as not a defect, then one of each that the
// user has decided since.
var repeated = []testFinding{
	handled(Finding{Severity: SeverityMustFix, Title: "Pages are cached twice"}, OutcomeLeftForUser, leftForThem),
	{Finding{Severity: SeverityShouldFix, Title: "The lock is never freed"}, notADefect, ""},
	handled(Finding{Severity: SeverityMustFix, Title: "Old pages stay"}, OutcomeLeftForUser, leftForThem),
	{Finding{Severity: SeverityShouldFix, Title: "A retry loops"}, notADefect, ""},
}

// addressingTask is a task at AddressingReview with room for one more review:
// gatheringTask, whose newest review read the branch up to its head and raised
// findings. The earlier one, of the pass before, raised repeated. A finding that
// repeats one of those names it by its number.
func addressingTask(t *testing.T, failed []string, findings ...Finding) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, wt := gatheringTask(t)
	fork, head := wt.git("rev-parse", "origin/main"), wt.git("rev-parse", "HEAD")
	var rs testRecords
	earlier := rs.review(t, "2026-12-08 10:00", AutomatedReview{Number: 1, From: fork, Fork: fork, Head: head, Reviewers: reviewers}, repeated...)
	for _, decided := range earlier[2:] {
		rs.add(t, "2026-12-08 11:00", &UserDecided{Finding: decided, Decision: theirDecision})
	}
	if err := task.AddRecords(rs...); err != nil {
		t.Fatal(err)
	}
	f.moves(t, task, moveReviewAsked, worker.Reviewing{Review: 1})
	var raised []testFinding
	for _, finding := range findings {
		if finding.Repeats != "" {
			finding.Repeats = earlier[atoiOr0(finding.Repeats)-1]
		}
		raised = append(raised, testFinding{Finding: finding})
	}
	var newest testRecords
	newest.review(t, time.Now().Format("2006-01-02 15:04"), AutomatedReview{Number: 2, From: head, Fork: fork, Head: head, Reviewers: reviewers, Failed: failed}, raised...)
	if err := task.AddRecords(newest...); err != nil {
		t.Fatal(err)
	}
	return f, f.enter(t, task, worker.AddressingReview{Review: 1}), wt
}

// agrees is the outcome of an author who holds a finding at severity.
func agrees(severity Severity, kind Outcome, h worker.Handling) worker.Outcome {
	return worker.Outcome{Verdict: string(VerdictAgree), Severity: string(severity), Kind: string(kind), Handling: h}
}

// fixedIn is what was done about a finding a commit fixed.
func fixedIn(sha string) worker.Handling {
	return worker.Handling{Commits: []worker.Commit{worker.Commit(sha)}}
}

// settling is a return that gives the findings outcomes, in order.
func settling(outcomes ...worker.Outcome) worker.ReviewAddressed {
	for i := range outcomes {
		outcomes[i].Finding = i + 1
	}
	return worker.ReviewAddressed{Outcomes: outcomes}
}

// everyKind are findings that between them take every verdict, label and outcome.
var everyKind = []Finding{
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: claudeFound.Title, Place: claudeFound.Place, Text: claudeFound.Text},
	{Reviewer: reviewerCodex, Severity: SeverityShouldFix, Title: codexFound.Title, Place: codexFound.Place, Text: codexFound.Text, PreExisting: true},
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "Pages are still cached twice", Repeats: "1"},
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "The lock is held", Repeats: "2", Flipped: true},
	{Reviewer: reviewerCodex, Severity: SeverityMustFix, Title: "Old pages still stay", Repeats: "3"},
	{Reviewer: reviewerCodex, Severity: SeverityMustFix, Title: "A retry still loops", Repeats: "4", Flipped: true, PreExisting: true},
	{Reviewer: reviewerCodex, Severity: SeverityShouldFix, Title: "A new lock leaks", Repeats: "2", Flipped: true},
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "An old crash", PreExisting: true},
	{Reviewer: reviewerClaude, Severity: SeverityShouldFix, Title: "A race"},
	{Reviewer: reviewerClaude, Severity: SeverityShouldFix, Title: "A slow scan"},
	{Reviewer: reviewerClaude, Severity: SeverityNitpick, Title: "A commit's message"},
	{Reviewer: reviewerClaude, Severity: SeverityFixLater, Title: "The PR names no limit"},
}

// everyKindAddressed settles everyKind, with the fixes in the commit sha.
func everyKindAddressed(sha string) worker.ReviewAddressed {
	labelled := func(o worker.Outcome, flipped, preExisting, repeat bool) worker.Outcome {
		o.Flipped, o.PreExisting, o.Repeat = flipped, preExisting, repeat
		return o
	}
	matched := agrees(SeverityMustFix, OutcomeFixed, fixedIn(sha))
	matched.SameAs = 1
	r := settling(
		agrees(SeverityMustFix, OutcomeFixed, fixedIn(sha)),
		matched, // drops pre-existing
		labelled(agrees(SeverityMustFix, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}), false, false, true),
		labelled(agrees(SeverityMustFix, OutcomeLeftForUser, worker.Handling{Why: "verdict changed since review 1"}), true, false, true),
		labelled(agrees(SeverityMustFix, OutcomeFixed, fixedIn(sha)), false, false, true),
		labelled(agrees(SeverityMustFix, OutcomeFixed, fixedIn(sha)), true, true, true),
		agrees(SeverityNitpick, OutcomeFixed, fixedIn(sha)), // drops flipped and its repeat mark
		labelled(agrees(SeverityMustFix, OutcomeProposal, worker.Handling{Proposal: "013-h.md", Why: "its fix is large"}), false, true, false),
		worker.Outcome{Verdict: "disagree", Severity: "disputed", Kind: "left for the user", Handling: worker.Handling{Why: "a.go:9 locks it"}},
		worker.Outcome{Verdict: "uncertain", Severity: "uncertain", Kind: "left for the user"},
		agrees(SeverityNitpick, OutcomeRecorded, worker.Handling{}),
		agrees(SeverityFixLater, OutcomeFixed, worker.Handling{InDescription: true}),
	)
	r.PRBody = "Adds paging, 100 rows a page.\n"
	return r
}

// A return goes on record whole, in the move's commit, and reads back as the author
// gave it. Findings matched as one defect are one in crew show and in the pass's
// summary, and a finding the author disputes counts as set aside.
func TestAnAddressedReviewIsRecordedWholeWithItsMove(t *testing.T) {
	f, task, wt := addressingTask(t, nil, everyKind...)
	before, from := len(recordsAfter(t, task, 0)), gitRepo{t, f.Home}.git("rev-parse", "HEAD")
	var r worker.ReviewAddressed
	f.advanceOnce(t, task, takingTurns(t, func() string {
		r = everyKindAddressed(wt.commit("Expire the cache", "cache.go", "package a\n"))
		return returning(r)
	}))

	if got, want := f.recordCommits(t, task, from), []string{"called ", "call_ended " + strings.Repeat("outcome ", len(everyKind)) + "pr_body stepped "}; !slices.Equal(got, want) {
		t.Fatalf("the ledger's commits added %q, want %q", got, want)
	}
	records := recordsAfter(t, task, 0)
	review, err := reviewInHand(records)
	if err != nil {
		t.Fatal(err)
	}
	ids := review.findingIDs()
	for i, record := range recordsAfter(t, task, before+2)[:len(everyKind)] {
		if got, want := record.Outcome(), returnedOutcome(ids, r.Outcomes[i]); !reflect.DeepEqual(got, want) {
			t.Errorf("finding %d's outcome is recorded as\n%+v\nwant\n%+v", i+1, got, want)
		}
	}
	if body, _ := prBodyRecord(records); body.PRBody().Text != r.PRBody {
		t.Errorf("the PR's body is recorded as %q, want %q", body.PRBody().Text, r.PRBody)
	}

	summary, err := passSummary(recordedReviews(records), 2, true, "main")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(summary, claudeFound.Title+", raised by the Claude reviewer and Codex") || strings.Contains(summary, "Stale entries") {
		t.Errorf("the pass's summary doesn't give the matched defect once, naming both reviewers:\n%s", summary)
	}
	wantShown(t, task, "  - 2.1 [must fix; its reviewers said must fix and pre-existing: should fix] The cache never expires: fixed in "+shortSHA(string(r.Outcomes[0].Commits[0]))+`
    - claude, at cache.go:1:
      > It serves old results.
    - codex, at cache.go:1, as 2.2 [pre-existing: should fix] Stale entries [nitpick]:
      > must fix: entries outlive their data.
      > Earlier: new
  - 2.3 [must fix]`)
	if s, err := statsOf(task, history{}); err != nil || s.setAside != 3 {
		t.Errorf("crew stats counts %d findings set aside, %v; want the disputed one and the earlier review's two", s.setAside, err)
	}
}

// Crew records nothing from a return that doesn't settle the findings, and tells
// the next call why. Each case spoils a return crew takes, whose every finding is
// settled.
func TestAReturnThatDoesntSettleTheFindingsIsRefused(t *testing.T) {
	type spoil = func(r *worker.ReviewAddressed, head string)
	settle := func(n int, kind Outcome, h worker.Handling) spoil {
		return func(r *worker.ReviewAddressed, _ string) {
			r.Outcomes[n-1].Kind, r.Outcomes[n-1].Handling = string(kind), h
		}
	}
	fixes := func(n int) spoil {
		return func(r *worker.ReviewAddressed, _ string) {
			r.Outcomes[n-1].Kind, r.Outcomes[n-1].Handling = string(OutcomeFixed), r.Outcomes[0].Handling
		}
	}
	for name, c := range map[string]struct {
		spoil spoil
		whys  []string // <head> is the last commit the review read
	}{
		"a must fix is only recorded": {settle(5, OutcomeRecorded, worker.Handling{}), []string{
			"finding 5: with the author's severity must fix, the outcome is fixed or left for the user, not 'recorded'"}},
		"a must fix is proposed": {settle(5, OutcomeProposal, worker.Handling{Proposal: "p.md", Why: "it's large"}), []string{
			"finding 5: with the author's severity must fix, the outcome is fixed or left for the user, not 'proposal'"}},
		"a disputed finding is settled as not a defect": {settle(9, OutcomeNotADefect, worker.Handling{Why: "a.go:9"}), []string{noResult}},
		"a finding is settled as withdrawn":             {settle(9, OutcomeWithdrawn, worker.Handling{}), []string{noResult}},
		"an uncertain finding is only recorded": {settle(10, OutcomeRecorded, worker.Handling{}), []string{
			"finding 10: with the author's severity uncertain, the outcome is left for the user, not 'recorded'"}},
		"a flipped finding is fixed": {fixes(4), []string{
			"finding 4: it's flipped, and the user hasn't decided it, so it's theirs: its kind is 'left for the user'"}},
		"a repeat of one left for the user is fixed": {fixes(3), []string{
			"finding 3: it repeats one that review 1 left for the user, who hasn't decided it, so it's still theirs: its kind is 'left for the user', with still_open_from 1"}},
		"a flipped finding drops that label alone": {func(r *worker.ReviewAddressed, _ string) { r.Outcomes[3].Flipped = false }, []string{
			"finding 4: it drops the label flipped, but keeps the label repeat at must fix, and a repeat held there of a finding that was settled as not a defect is flipped"}},
		"a repeat the user decided is still open": {settle(5, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}), []string{
			"finding 5: it gives still_open_from 1, but it repeats no finding that the user still has to decide"}},
		"the description is fixed with no new body": {func(r *worker.ReviewAddressed, _ string) { r.PRBody = "" }, []string{
			"it fixes a finding in the PR's description (in_description), but doesn't give the PR's new body (pr_body)"}},
		"a new body fixes nothing": {fixes(12), []string{
			"it gives the PR a new body (pr_body), but no outcome says a finding was fixed there (in_description)"}},
		"crew pr-body would refuse the new body": {func(r *worker.ReviewAddressed, _ string) { r.PRBody += "\n## Evidence\n\n1. Mine.\n" }, []string{
			"the PR's new body (pr_body) has an ## Evidence section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence"}},
		"a fix isn't after the review": {func(r *worker.ReviewAddressed, head string) {
			r.Outcomes[4].Handling = fixedIn(head)
		}, []string{
			"finding 5: it names commit <head> as its fix, which doesn't come after <head>, the last commit the review read"}},
		"matched findings are settled apart": {settle(2, OutcomeLeftForUser, leftForThem), []string{
			"findings 1 and 2 are one defect, but their outcomes differ: give both the same verdict, severity and kind, and say the same was done"}},
		"findings are left out, given twice and made up": {func(r *worker.ReviewAddressed, _ string) {
			r.Outcomes[8].Finding, r.Outcomes[10].Finding = 13, 10
		}, []string{
			"it gives an outcome for finding 13, but the review has findings 1 to 12",
			"it gives finding 10 more than one outcome",
			"it has no verdict and outcome for finding 9",
			"it has no verdict and outcome for finding 11"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := addressingTask(t, nil, everyKind...)
			before, head := len(recordsAfter(t, task, 0)), wt.git("rev-parse", "HEAD")

			calls := f.driveTurns(t, task, takingTurns(t, func() string {
				r := everyKindAddressed(wt.commit("Expire the cache", "cache.go", "package a\n"))
				c.spoil(&r, head)
				return returning(r)
			}))

			if len(calls) != 2 {
				t.Fatalf("crew made %d calls, want 2", len(calls))
			}
			for i, why := range c.whys {
				c.whys[i] = strings.ReplaceAll(why, "<head>", head)
				if why = c.whys[i]; !strings.Contains(calls[1].Prompt, why) {
					t.Errorf("the next call isn't told %q:\n%.600s", why, calls[1].Prompt)
				}
			}
			records := recordsAfter(t, task, before)
			if got, want := records[1].CallEnded().Why, strings.Join(c.whys, "\n"); got != want {
				t.Errorf("crew refused the return for\n%s\nwant\n%s", got, want)
			}
			for _, record := range records {
				if record.Called() == nil && record.CallEnded() == nil {
					t.Errorf("crew recorded %+v", record.Payload)
				}
			}
		})
	}
}

// What's on record of the review and the reviews its pass has left decide the
// move, and nothing else in the return does.
func TestAnAddressedReviewsMove(t *testing.T) {
	bad := Finding{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "A crash"}
	typo := Finding{Reviewer: reviewerCodex, Severity: SeverityNitpick, Title: "A typo"}
	inBody := worker.Handling{InDescription: true}
	for name, c := range map[string]struct {
		failed   []string
		limit    string
		findings []Finding
		returns  func(sha string) worker.ReviewAddressed
		want     stepMove
	}{
		"a must fix fixed, with a review left": {nil, "2", []Finding{bad}, func(sha string) worker.ReviewAddressed {
			return settling(agrees(SeverityMustFix, OutcomeFixed, fixedIn(sha)))
		}, stepMove{"ReviewAgain", worker.Reviewing{Review: 2}}},
		"a must fix fixed, with none left": {nil, "1", []Finding{bad}, func(sha string) worker.ReviewAddressed {
			return settling(agrees(SeverityMustFix, OutcomeFixed, fixedIn(sha)))
		}, stepMove{"OutOfBudget", worker.HandingOver{}}},
		"a must fix the author holds at nitpick, fixed": {nil, "2", []Finding{bad}, func(sha string) worker.ReviewAddressed {
			return settling(agrees(SeverityNitpick, OutcomeFixed, fixedIn(sha)))
		}, stepMove{"Clean", worker.HandingOver{}}},
		"a nitpick and a fix later fixed": {nil, "2", []Finding{typo, typo}, func(sha string) worker.ReviewAddressed {
			return settling(agrees(SeverityNitpick, OutcomeFixed, fixedIn(sha)), agrees(SeverityFixLater, OutcomeFixed, fixedIn(sha)))
		}, stepMove{"Clean", worker.HandingOver{}}},
		"a must fix fixed in the description": {nil, "2", []Finding{bad}, func(string) worker.ReviewAddressed {
			r := settling(agrees(SeverityMustFix, OutcomeFixed, inBody))
			r.PRBody = "Adds paging, 100 rows a page.\n"
			return r
		}, stepMove{"Clean", worker.HandingOver{}}},
		"Claude failed, a nitpick fixed": {[]string{reviewerClaude}, "2", []Finding{typo}, func(sha string) worker.ReviewAddressed {
			return settling(agrees(SeverityNitpick, OutcomeFixed, fixedIn(sha)))
		}, stepMove{"Incomplete", worker.HandingOver{}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := addressingTask(t, c.failed, c.findings...)
			f.setting(t, "AUTO_REVIEWS="+c.limit)
			before := len(recordsAfter(t, task, 0))
			f.advanceOnce(t, task, takingTurns(t, func() string {
				return returning(c.returns(wt.commit("Fix it", "fix.go", "package a\n")))
			}))
			moved := steppedInOrder(recordsAfter(t, task, before))[0].Stepped()
			data, err := worker.Data(c.want.to)
			if err != nil {
				t.Fatal(err)
			}
			if moved.Move != c.want.name || moved.Step != c.want.to.Name() || string(moved.Data) != string(data) {
				t.Errorf("the task made the move %s to %s %s, want %s to %s %s", moved.Move, moved.Step, moved.Data, c.want.name, c.want.to.Name(), data)
			}
		})
	}
}

// The next hand-over writes the PR the body that fixed a finding about its
// description.
func TestTheHandOverWritesTheBodyThatFixedAFinding(t *testing.T) {
	f, task, _ := addressingTask(t, nil, Finding{Reviewer: reviewerClaude, Severity: SeverityShouldFix, Title: "The PR names no limit"})
	r := settling(agrees(SeverityShouldFix, OutcomeFixed, worker.Handling{InDescription: true}))
	r.PRBody = "Adds paging, 100 rows a page.\n"
	f.driveTurns(t, task, takingTurns(t, func() string { return returning(r) }))
	if at := lastStep(t, task); at != "with-user" {
		t.Fatalf("the task is at %s, want it handed over", at)
	}
	if body := f.fakes.gh.PRs[0].Body; !strings.Contains(body, "100 rows a page.") {
		t.Errorf("the PR's body is\n%s\nwant the one the call returned", body)
	}
}

// addressingOnly checks that every call on the task's records but the first n is
// one of AddressingReview, so no review ran again, and that there are want.
func addressingOnly(t *testing.T, task Task, n, want int) {
	t.Helper()
	made := 0
	for _, r := range recordsAfter(t, task, n) {
		if c := r.Called(); c != nil {
			made++
			if c.Role != agent.Implementer {
				t.Errorf("crew made a call as %s, want only the worker's", c.Role)
			}
		}
	}
	if made != want {
		t.Errorf("crew made %d calls, want %d", made, want)
	}
}

// A call that stops partway leaves its findings on record and its commit on the
// branch, for the next call to name.
func TestAStoppedAddressingCallIsMadeAgainOnTheSameFindings(t *testing.T) {
	for name, pushes := range map[string]bool{"its commit pushed": true, "its commit here alone": false} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := addressingTask(t, nil, everyKind[0])
			before, fix := len(recordsAfter(t, task, 0)), ""
			a := watched(t, agenttest.Exits())
			a.starting = func(agent.Spec) error {
				if len(a.started) == 0 {
					if fix = wt.commit("Expire the cache", "cache.go", "package a\n"); pushes {
						wt.git("push", "-q", "origin", "HEAD:"+testBranch)
					}
				} else {
					a.Then(agenttest.Returns(returning(settling(agrees(SeverityMustFix, OutcomeFixed, fixedIn(fix))))))
				}
				return nil
			}
			calls := f.driveTurns(t, task, a)
			addressingOnly(t, task, before, 2)
			for i, call := range calls {
				if !strings.Contains(call.Prompt, claudeFound.Text) {
					t.Errorf("call %d isn't told the finding:\n%.600s", i+1, call.Prompt)
				}
			}
			if at := wt.git("rev-parse", "HEAD"); at != fix {
				t.Errorf("the branch is at %s, want the first call's commit, %s", at, fix)
			}
			wantSteps(t, task, "gathering-evidence", "reviewing", "addressing-review", "reviewing")
		})
	}
}

// The next driver makes the move from a return that came before the last one
// stopped, with no call of its own.
func TestAReturnedAddressingCallIsRecordedByTheNextDriver(t *testing.T) {
	f, task, wt := addressingTask(t, nil, everyKind[0])
	nothingLeftRunning(t)
	stopsAtReviewing(t)
	before := len(recordsAfter(t, task, 0))
	a := takingTurns(t, func() string {
		return returning(settling(agrees(SeverityMustFix, OutcomeFixed, fixedIn(wt.commit("Expire the cache", "cache.go", "package a\n")))))
	})
	f.leaveAReturnedCall(t, task, a, false)
	f.driveWith(task, a)
	addressingOnly(t, task, before, 1)
	if s := lastStep(t, task); s != "reviewing" {
		t.Errorf("the task is at %s, want its next review", s)
	}
}

// The findings are about the commits the review read, so the call starts on those,
// with the branch behind its base and left there.
func TestAddressingStartsOnTheCommitReviewed(t *testing.T) {
	f, task, wt := addressingTask(t, nil, everyKind[0])
	head := wt.git("rev-parse", "HEAD")
	f.pushFromElsewhere(t, "main", "main.go", "package a // main moved on\n")
	if to := f.driveOn(t, task); to != "addressing-review" {
		t.Fatalf("the driver came to the work of %q, want addressing-review", to)
	}
	if on := calledHeads(t, task); !slices.Equal(on, []string{head}) {
		t.Errorf("the call started on %q, want the review's head, %s", on, head)
	}
	if n := restacks(t, task); n != 0 {
		t.Errorf("crew restacked the branch %d time(s), want none", n)
	}
}

// The call reads each finding in its reviewer's words, and of a repeat, how the
// earlier finding was settled and whether the user has decided it since.
func TestFindingsAreToldInTheirReviewersWords(t *testing.T) {
	_, task, wt := addressingTask(t, nil, everyKind[1], everyKind[2], everyKind[3], everyKind[4])
	told, err := findingsTold(recordsAfter(t, task, 0))
	if err != nil {
		t.Fatal(err)
	}
	fork, head := wt.git("rev-parse", "origin/main"), wt.git("rev-parse", "HEAD")
	want := "Automated review 2 read `" + head + ".." + head + "`. The PR's fork point is `" + fork + "`.\n" + `
#### 1. [should fix] Stale entries [nitpick] — ` + "`cache.go:1`" + `
- Finding:
  > must fix: entries outlive their data.
  > Earlier: new
- Raised by: codex
- Labels: pre-existing

#### 2. [must fix] Pages are still cached twice
- Raised by: claude
- Labels: repeat
- Repeats: finding 1 of review 1, "Pages are cached twice", held at must fix. Its outcome: left for the user: its fix would cross criterion 2. The user hasn't decided it, so this one is still theirs: ` + "`still_open_from`" + ` is 1.

#### 3. [must fix] The lock is held
- Raised by: claude
- Labels: flipped, repeat
- Repeats: finding 2 of review 1, "The lock is never freed", held at should fix. Its outcome: not a defect: the lock is freed on a.go:9.

#### 4. [must fix] Old pages still stay
- Raised by: codex
- Labels: repeat
- Repeats: finding 3 of review 1, "Old pages stay", held at must fix. Its outcome: left for the user: its fix would cross criterion 2. The user decided: take the fix. The user has decided it.`
	if told != want {
		t.Errorf("the call is told\n%s\nwant\n%s", told, want)
	}
}
