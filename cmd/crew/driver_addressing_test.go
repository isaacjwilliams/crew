package main

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"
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

// inDescription is a fix that the PR's new body, newBody, makes.
var inDescription = worker.Handling{InDescription: true}

// inTests is a fix that a commit made in tests alone.
func inTests(sha string) worker.Handling {
	h := inCommits(sha)
	h.InTests = true
	return h
}

// wantPRBody checks the body on record for the task's PR.
func wantPRBody(t *testing.T, task Task, want string) {
	t.Helper()
	body, ok := prBodyRecord(recordsAfter(t, task, 0))
	if !ok || body.PRBody().Text != want {
		t.Errorf("the PR's body on record is %+v, want %q", body, want)
	}
}

const newBody = "Adds paging, 100 rows a page.\n"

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
	read, err := ownPatches(task, head)
	if err != nil {
		t.Fatal(err)
	}
	var rs testRecords
	earlier := rs.review(t, "2026-12-08 10:00", AutomatedReview{Number: 1, From: fork, Fork: fork, Head: head, Read: read, Reviewers: reviewers}, repeated...)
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
	newest.review(t, time.Now().Format("2006-01-02 15:04"), AutomatedReview{Number: 2, From: head, Fork: fork, Head: head, Read: []Patch{}, Reviewers: reviewers, Failed: failed}, raised...)
	if err := task.AddRecords(newest...); err != nil {
		t.Fatal(err)
	}
	return f, f.enter(t, task, worker.AddressingReview{Review: 1}), wt
}

// agrees is the outcome of an author who holds a finding at severity.
func agrees(severity Severity, kind Outcome, h worker.Handling) worker.Outcome {
	return worker.Outcome{Verdict: string(VerdictAgree), Severity: string(severity), Kind: string(kind), Handling: h}
}

// withOutcomes is a return that settles the findings with outcomes, in order.
func withOutcomes(outcomes ...worker.Outcome) worker.ReviewAddressed {
	for i := range outcomes {
		outcomes[i].Finding = i + 1
	}
	return worker.ReviewAddressed{Outcomes: outcomes}
}

// everyKind are findings that between them take every verdict, label and outcome. The
// tests name them by number, from 1, and each comment says what everyKindAddressed
// makes of its finding.
var everyKind = []Finding{
	// 1: fixed
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: claudeFound.Title, Place: claudeFound.Place, Text: claudeFound.Text},
	// 2: one defect with 1, by the other reviewer
	{Reviewer: reviewerCodex, Severity: SeverityShouldFix, Title: codexFound.Title, Place: codexFound.Place, Text: codexFound.Text, PreExisting: true},
	// 3: repeats one still with the user
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "Pages are still cached twice", Repeats: "1"},
	// 4: flipped
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "The lock is held", Repeats: "2", Flipped: true},
	// 5: repeats one the user has decided since
	{Reviewer: reviewerCodex, Severity: SeverityMustFix, Title: "Old pages still stay", Repeats: "3"},
	// 6: flipped, and decided since
	{Reviewer: reviewerCodex, Severity: SeverityMustFix, Title: "A retry still loops", Repeats: "4", Flipped: true, PreExisting: true},
	// 7: its author holds it at nitpick, so not flipped
	{Reviewer: reviewerCodex, Severity: SeverityShouldFix, Title: "A new lock leaks", Repeats: "2", Flipped: true},
	// 8: proposed
	{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "An old crash", PreExisting: true},
	// 9: disputed
	{Reviewer: reviewerClaude, Severity: SeverityShouldFix, Title: "A race"},
	// 10: uncertain
	{Reviewer: reviewerClaude, Severity: SeverityShouldFix, Title: "A slow scan"},
	// 11: recorded
	{Reviewer: reviewerClaude, Severity: SeverityNitpick, Title: "A commit's message"},
	// 12: fixed in the PR's description
	{Reviewer: reviewerClaude, Severity: SeverityFixLater, Title: "The PR names no limit"},
	// 13: one defect with 3, which the user still has
	{Reviewer: reviewerCodex, Severity: SeverityShouldFix, Title: "Cached pages double up"},
}

// everyKindAddressed settles everyKind, with the fixes in the commit sha and in the
// PR's new body.
func everyKindAddressed(sha string) worker.ReviewAddressed {
	labelled := func(o worker.Outcome, flipped, preExisting, repeat bool) worker.Outcome {
		o.Flipped, o.PreExisting, o.Repeat = flipped, preExisting, repeat
		return o
	}
	matched := agrees(SeverityMustFix, OutcomeFixed, inCommits(sha))
	matched.SameAs = 1
	matchedRepeat := agrees(SeverityMustFix, OutcomeLeftForUser, leftForThem)
	matchedRepeat.SameAs = 3
	r := withOutcomes(
		agrees(SeverityMustFix, OutcomeFixed, inCommits(sha)),
		matched, // drops pre-existing
		labelled(agrees(SeverityMustFix, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}), false, false, true),
		labelled(agrees(SeverityMustFix, OutcomeLeftForUser, worker.Handling{Why: "verdict changed since review 1"}), true, false, true),
		labelled(agrees(SeverityMustFix, OutcomeFixed, inCommits(sha)), false, false, true),
		labelled(agrees(SeverityMustFix, OutcomeFixed, inCommits(sha)), true, true, true),
		agrees(SeverityNitpick, OutcomeFixed, inCommits(sha)), // drops flipped and its repeat mark
		labelled(agrees(SeverityMustFix, OutcomeProposal, worker.Handling{Proposal: "013-h.md", Why: "its fix is large"}), false, true, false),
		worker.Outcome{Verdict: "disagree", Severity: "disputed", Kind: "left for the user", Handling: worker.Handling{Why: "a.go:9 locks it"}},
		worker.Outcome{Verdict: "uncertain", Severity: "uncertain", Kind: "left for the user"},
		agrees(SeverityNitpick, OutcomeRecorded, worker.Handling{}),
		agrees(SeverityFixLater, OutcomeFixed, inDescription),
		matchedRepeat,
	)
	r.PRBody = newBody
	return r
}

// A return goes on record whole, in the move's commit, and reads back as the author
// gave it.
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
	_, review, err := reviewInHand(recordsAfter(t, task, 0))
	if err != nil {
		t.Fatal(err)
	}
	ids := review.findingIDs()
	for i, record := range recordsAfter(t, task, before+2)[:len(everyKind)] {
		if want, err := returnedOutcome(ids, r.Outcomes[i]); err != nil || !reflect.DeepEqual(record.Outcome(), want) {
			t.Errorf("finding %d's outcome is recorded as\n%+v\nwant\n%+v, %v", i+1, record.Outcome(), want, err)
		}
	}
	wantPRBody(t, task, newBody)
}

// spoiled changes a return whose every finding is settled into one crew refuses. head
// is the last commit the review read.
type spoiled = func(r *worker.ReviewAddressed, head string)

// settledAs settles finding n as kind instead, handled as h.
func settledAs(n int, kind Outcome, h worker.Handling) spoiled {
	return func(r *worker.ReviewAddressed, _ string) {
		r.Outcomes[n-1].Kind, r.Outcomes[n-1].Handling = string(kind), h
	}
}

// Crew records nothing from a return that doesn't settle the findings, and tells the
// next call why. TestCheckReviewAddressed has the rest of the reasons.
func TestAReturnThatDoesntSettleTheFindingsIsRefused(t *testing.T) {
	for name, c := range map[string]struct {
		spoil spoiled
		why   string
	}{
		"a must fix is only recorded": {settledAs(5, OutcomeRecorded, worker.Handling{}),
			"finding 5: with the author's severity must fix, the outcome is fixed or left for the user, not 'recorded'"},
		"a disputed finding is settled as not a defect": {settledAs(9, OutcomeNotADefect, worker.Handling{Why: "a.go:9"}), noResult},
		"a finding is settled as withdrawn":             {settledAs(9, OutcomeWithdrawn, worker.Handling{}), noResult},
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
			if !strings.Contains(calls[1].Prompt, c.why) {
				t.Errorf("the next call isn't told %q:\n%.600s", c.why, calls[1].Prompt)
			}
			records := recordsAfter(t, task, before)
			if got := records[1].CallEnded().Why; got != c.why {
				t.Errorf("crew refused the return for\n%s\nwant\n%s", got, c.why)
			}
			for _, record := range records {
				if record.Called() == nil && record.CallEnded() == nil {
					t.Errorf("crew recorded %+v", record.Payload)
				}
			}
		})
	}
}

// Each case spoils a return the check takes, whose every finding is settled.
func TestCheckReviewAddressed(t *testing.T) {
	fixes := func(findings ...int) spoiled {
		return func(r *worker.ReviewAddressed, _ string) {
			for _, n := range findings {
				r.Outcomes[n-1].Kind, r.Outcomes[n-1].Handling = string(OutcomeFixed), r.Outcomes[0].Handling
			}
		}
	}
	gives := func(body string) spoiled {
		return func(r *worker.ReviewAddressed, _ string) { r.PRBody = body }
	}
	f, task, wt := addressingTask(t, nil, everyKind...)
	records, head := recordsAfter(t, task, 0), wt.git("rev-parse", "HEAD")
	fix := wt.commit("Expire the cache", "cache.go", "package a\n")
	for name, c := range map[string]struct {
		spoil spoiled
		whys  []string // <head> is the last commit the review read
	}{
		"a flipped finding is fixed": {fixes(4), []string{
			"finding 4: an earlier review settled it as not a defect, and the user hasn't decided it since, so it's theirs: its kind is 'left for the user'"}},
		"a repeat of one left for the user is fixed": {fixes(3, 13), []string{
			"finding 3: it repeats one that review 1 left for the user, who hasn't decided it, so it's still theirs: its kind is 'left for the user', with still_open_from 1"}},
		"a flipped finding drops that label alone": {func(r *worker.ReviewAddressed, _ string) { r.Outcomes[3].Flipped = false }, []string{
			"finding 4: it drops the label flipped, but keeps the label repeat at must fix, and a repeat held there of a finding that was settled as not a defect is flipped"}},
		"a repeat the user decided is still open": {settledAs(5, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1}), []string{
			"finding 5: it gives still_open_from 1, but it repeats no finding that the user still has to decide"}},
		"the description is fixed with no new body": {gives(" \n"), []string{
			"it fixes a finding in the PR's description (in_description), but doesn't give the PR's new body (pr_body)"}},
		"a new body fixes nothing": {settledAs(12, OutcomeLeftForUser, leftForThem), []string{
			"it gives the PR a new body (pr_body), but no outcome says a finding was fixed there (in_description)"}},
		"the new body is the one on record, but for crew's line": {gives(attributed(bodyOnRecord)), []string{
			"the PR's new body (pr_body) is the one already on record, so it fixes nothing: change it, or settle what it was for without one"}},
		"the new body has an Evidence section": {gives(newBody + "\n## Evidence\n\n- Ran it.\n"), []string{
			"the PR's new body (pr_body) has an ## Evidence section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence"}},
		"a fix isn't after the review": {func(r *worker.ReviewAddressed, head string) {
			r.Outcomes[4].Handling = inCommits(head)
		}, []string{
			"finding 5: it names commit <head> as its fix, which isn't one of the branch's own commits since <head>, the last commit the review read"}},
		"matched findings are settled apart": {settledAs(2, OutcomeLeftForUser, leftForThem), []string{
			"findings 1 and 2 are one defect, but they're settled apart in kind, commits, why: give both the same there, word for word"}},
		"a finding is matched with one the review doesn't have": {func(r *worker.ReviewAddressed, _ string) { r.Outcomes[1].SameAs = 14 }, []string{
			"finding 2 is matched with finding 14, which the review doesn't have"}},
		"findings are left out, one that another is matched with, given twice and made up": {func(r *worker.ReviewAddressed, _ string) {
			r.Outcomes[0].Finding, r.Outcomes[10].Finding = 14, 10
		}, []string{
			"it names finding 14, but the findings are 1 to 13",
			"it names finding 10 more than once",
			"it leaves out findings 1, 11 of 13"}},
		"a commit in other_commits has no why": {func(r *worker.ReviewAddressed, head string) {
			r.OtherCommits = []worker.OtherCommit{{Commit: worker.Commit(head), Why: " "}}
		}, []string{"it names commit <head> in other_commits without saying why"}},
	} {
		t.Run(name, func(t *testing.T) {
			r := everyKindAddressed(fix)
			c.spoil(&r, head)

			err := checkReviewAddressed(driver{Crew: f.Crew, task: task}, records, r)

			for i, why := range c.whys {
				c.whys[i] = strings.ReplaceAll(why, "<head>", head)
			}
			wantRefusal(t, err, c.whys...)
		})
	}
}

// A repeat of a finding settled as not a defect isn't flipped when its reviewer holds
// it at a nitpick. Once its author raises it to must fix, it's the user's all the same.
func TestARepeatRaisedToMustFixIsTheUsers(t *testing.T) {
	f, task, wt := addressingTask(t, nil, Finding{Reviewer: reviewerCodex, Severity: SeverityNitpick, Title: "The lock is freed late", Repeats: "2"})
	fixed := agrees(SeverityMustFix, OutcomeFixed, inCommits(wt.commit("Free the lock", "lock.go", "package a\n")))
	fixed.Repeat = true

	err := checkReviewAddressed(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), withOutcomes(fixed))

	wantRefusal(t, err, "finding 1: an earlier review settled it as not a defect, and the user hasn't decided it since, so it's theirs: its kind is 'left for the user'")
}

// fixingADecided is a task whose review raised a repeat of a finding the user has
// decided. takeBack takes that decision back, and fix is a call's turn, which fixes
// the repeat all the same.
func fixingADecided(t *testing.T) (f testCrew, task Task, takeBack func(), fix func() string) {
	t.Helper()
	f, task, wt := addressingTask(t, nil, Finding{Reviewer: reviewerCodex, Severity: SeverityMustFix, Title: "Old pages still stay", Repeats: "3"})
	_, review, err := reviewInHand(recordsAfter(t, task, 0))
	if err != nil {
		t.Fatal(err)
	}
	takeBack = func() {
		add(t, task, Record{Payload: &UserDecided{Finding: review.findings[0].Finding().Repeats, Undone: true}})
	}
	fix = func() string {
		fixed := agrees(SeverityMustFix, OutcomeFixed, inCommits(wt.commit("Drop old pages", "pages.go", "package a\n")))
		fixed.Repeat = true
		return returning(withOutcomes(fixed))
	}
	return f, task, takeBack, fix
}

// notTheirsToFix is why crew refuses fix's return once the decision is taken back.
const notTheirsToFix = "finding 1: it repeats one that review 1 left for the user, who hasn't decided it, so it's still theirs: its kind is 'left for the user', with still_open_from 1"

// refusedForTheDecision checks that the task's last record is its call's end, refused
// since the decision was taken back.
func refusedForTheDecision(t *testing.T, task Task) {
	t.Helper()
	records := recordsAfter(t, task, 0)
	if end := records[len(records)-1].CallEnded(); end == nil || end.Why != notTheirsToFix {
		t.Errorf("the task's last record is %+v, want its call's end, refused for %q", records[len(records)-1].Payload, notTheirsToFix)
	}
}

// A decision the user takes back while the call runs counts when crew checks its
// return.
func TestADecisionTakenBackDuringTheCallCounts(t *testing.T) {
	f, task, takeBack, fix := fixingADecided(t)
	f.advanceOnce(t, task, takingTurns(t, func() string { takeBack(); return fix() }))
	refusedForTheDecision(t, task)
}

// afterTheCheck has happens run once, as crew has checked an AddressingReview call's
// return and before it records the move.
func afterTheCheck(t *testing.T, happens func()) {
	t.Helper()
	var once sync.Once
	swapReading(t, func(step worker.AddressingReview) reading {
		return func(b json.RawMessage) (returned, error) {
			got, err := readReviewAddressed(step)(b)
			check, next := got.stepCheck, got.next
			got.stepCheck = func(d driver, records []Record) error {
				defer once.Do(happens)
				return check(d, records)
			}
			got.next = func(d driver) (stepMove, []Payload, error) {
				if d.ledgerLock == nil {
					t.Error("crew checks the return again without the ledger lock, so another change could still land before the move")
				}
				return next(d)
			}
			return got, err
		}
	})
}

// One the user takes back once crew has checked the return counts too: crew records
// nothing of the return, and the next driver refuses it.
func TestADecisionTakenBackAfterTheCheckCounts(t *testing.T) {
	f, task, takeBack, fix := fixingADecided(t)
	afterTheCheck(t, takeBack)
	a := takingTurns(t, fix)

	d, p := f.driverOf(t, task, a)
	if _, err := d.advance(p); err == nil || !strings.HasSuffix(err.Error(), "couldn't record the move from addressing-review: "+notTheirsToFix) {
		t.Errorf("the driver says %v, want that it couldn't record the move, for %q", err, notTheirsToFix)
	}
	records := recordsAfter(t, task, 0)
	if last := records[len(records)-1]; last.UserDecided() == nil {
		t.Errorf("the task's last record is %+v, want the decision taken back", last.Payload)
	}
	f.advanceOnce(t, task, a)
	refusedForTheDecision(t, task)
}

// The same goes for the pass's budget: once it's the last review its pass may run, the
// return owes a diagnosis.
func TestABudgetCutAfterTheCheckCounts(t *testing.T) {
	f, task, wt := addressingTask(t, nil, Finding{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "It crashes"})
	f.setting(t, "AUTO_REVIEWS=2")
	afterTheCheck(t, func() { f.setting(t, "AUTO_REVIEWS=1") })
	a := takingTurns(t, func() string {
		return returning(withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(wt.commit("Fix 1", "fix-1.go", "package a\n")))))
	})

	d, p := f.driverOf(t, task, a)
	if _, err := d.advance(p); err == nil || !strings.HasSuffix(err.Error(), "couldn't record the move from addressing-review: "+owesADiagnosis) {
		t.Errorf("the driver says %v, want that it couldn't record the move, for %q", err, owesADiagnosis)
	}
}

// Two findings of one defect are settled apart in each field whose values differ, but
// for their labels, their commits' order, and the why of one that isn't still open from
// an earlier review when the other is.
func TestSettledApart(t *testing.T) {
	fixed := FindingOutcome{Kind: OutcomeFixed, Verdict: VerdictAgree, Severity: SeverityMustFix, Handling: inCommits("abc1234", "def5678")}
	left := FindingOutcome{Kind: OutcomeLeftForUser, Verdict: VerdictAgree, Severity: SeverityMustFix, Handling: leftForThem}
	stillOpen := func(o *FindingOutcome) { o.Handling = worker.Handling{StillOpenFrom: 1} }
	for name, c := range map[string]struct {
		first  FindingOutcome
		change func(o *FindingOutcome) // makes the other's outcome from the first's
		want   []string
	}{
		"only the labels differ": {fixed, func(o *FindingOutcome) { o.PreExisting = true }, nil},
		"the commits' order":     {fixed, func(o *FindingOutcome) { o.Handling = inCommits("def5678", "abc1234") }, nil},
		"a commit":               {fixed, func(o *FindingOutcome) { o.Handling = inCommits("abc1234") }, []string{"commits"}},
		"the severity":           {fixed, func(o *FindingOutcome) { o.Severity = SeverityShouldFix }, []string{"severity"}},
		"the kind, and all that goes with it": {left, func(o *FindingOutcome) {
			o.Kind, o.Handling = OutcomeProposal, worker.Handling{Proposal: "013-h.md", Why: "it's large"}
		}, []string{"kind", "proposal", "why"}},
		"the verdict":       {left, func(o *FindingOutcome) { o.Verdict = VerdictUncertain }, []string{"verdict"}},
		"one is still open": {left, stillOpen, nil},
		"one is still open, with an approach": {left, func(o *FindingOutcome) {
			stillOpen(o)
			o.Approach = worker.Approach{Decided: "kept", Why: "it's small"}
		}, []string{"approach"}},
	} {
		other := c.first
		c.change(&other)
		if got := settledApart(c.first, other); !slices.Equal(got, c.want) {
			t.Errorf("%s: settled apart in %q, want %q", name, got, c.want)
		}
	}
}

// Of the fields that say how a finding was handled, only still_open_from may differ
// between two findings of one defect.
func TestSettledApartComparesEachFieldOfHandling(t *testing.T) {
	full := reflect.ValueOf(worker.Handling{
		Commits:       []worker.Commit{"abc1234"},
		InTests:       true,
		InDescription: true,
		Instances:     2,
		LeftUndone:    worker.LeftUndone{Why: "b.go:3"},
		StillOpenFrom: 1,
		Proposal:      "013-h.md",
		Why:           "it's large",
		Approach:      worker.Approach{Decided: "kept", Why: "it's small"},
	})
	for i := range full.NumField() {
		field := full.Type().Field(i)
		if full.Field(i).IsZero() {
			t.Errorf("give %s a value here, so it's compared too", field.Name)
		}
		var other FindingOutcome
		reflect.ValueOf(&other.Handling).Elem().Field(i).Set(full.Field(i))
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		want := []string{name}
		if name == "still_open_from" {
			want = nil
		}
		if got := settledApart(FindingOutcome{}, other); !slices.Equal(got, want) {
			t.Errorf("with only %s given to one, they're settled apart in %q, want %q", name, got, want)
		}
	}
}

// What's on record of the review and the reviews its pass has left decide the
// move, and nothing else in the return does.
func TestAnAddressedReviewsMove(t *testing.T) {
	bad := Finding{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "A crash"}
	typo := Finding{Reviewer: reviewerCodex, Severity: SeverityNitpick, Title: "A typo"}
	for name, c := range map[string]struct {
		failed   []string
		limit    string
		findings []Finding
		returns  func(sha string) worker.ReviewAddressed
		want     string
	}{
		"a must fix fixed, with a review left": {nil, "2", []Finding{bad}, func(sha string) worker.ReviewAddressed {
			return withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(sha)))
		}, `ReviewAgain: reviewing {"review":2}`},
		"a must fix fixed, with none left": {nil, "1", []Finding{bad}, func(sha string) worker.ReviewAddressed {
			return diagnosed(withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(sha))), "Each finding is an empty page.")
		}, "OutOfBudget: handing-over"},
		"a must fix the author holds at nitpick, fixed": {nil, "2", []Finding{bad}, func(sha string) worker.ReviewAddressed {
			return withOutcomes(agrees(SeverityNitpick, OutcomeFixed, inCommits(sha)))
		}, "Clean: handing-over"},
		"a nitpick and a fix later fixed": {nil, "2", []Finding{typo, typo}, func(sha string) worker.ReviewAddressed {
			return withOutcomes(agrees(SeverityNitpick, OutcomeFixed, inCommits(sha)), agrees(SeverityFixLater, OutcomeFixed, inCommits(sha)))
		}, "Clean: handing-over"},
		"Claude failed, a nitpick fixed": {[]string{reviewerClaude}, "2", []Finding{typo}, func(sha string) worker.ReviewAddressed {
			return withOutcomes(agrees(SeverityNitpick, OutcomeFixed, inCommits(sha)))
		}, "Incomplete: handing-over"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := addressingTask(t, c.failed, c.findings...)
			f.setting(t, "AUTO_REVIEWS="+c.limit)
			before := len(recordsAfter(t, task, 0))
			f.advanceOnce(t, task, takingTurns(t, func() string {
				return returning(c.returns(wt.commit("Fix it", "fix.go", "package a\n")))
			}))
			if got := stepsSince(t, task, before); !slices.Equal(got, []string{c.want}) {
				t.Errorf("the task made the moves %q, want %q", got, c.want)
			}
		})
	}
}

// A finding fixed only in the PR's description leaves the review clean, and the
// hand-over that follows writes the new body to the PR, with crew's Evidence list.
func TestTheHandOverWritesTheBodyThatFixedAFinding(t *testing.T) {
	f, task, _ := addressingTask(t, nil, Finding{Reviewer: reviewerClaude, Severity: SeverityShouldFix, Title: "The PR names no limit"})
	before := len(recordsAfter(t, task, 0))
	r := withOutcomes(agrees(SeverityShouldFix, OutcomeFixed, inDescription))
	r.PRBody = newBody

	f.driveTurns(t, task, takingTurns(t, func() string { return returning(r) }))

	if got, want := stepsSince(t, task, before), []string{"Clean: handing-over", "HandedOver: with-user"}; !slices.Equal(got, want) {
		t.Errorf("the task made the moves %q, want %q", got, want)
	}
	if got, want := f.fakes.gh.PRs[0].Body, attribution+"\n\n"+newBody+"\n"+evidenceHeading+"\n"; !strings.HasPrefix(got, want) {
		t.Errorf("the PR's body is\n%s\nwant it to start\n%s", got, want)
	}
}

// A merge of the base is the branch's own commit, but the commits it brings in are
// neither fixes nor ones a return has to account for.
func TestCommitsTheBaseBroughtInFixNoFinding(t *testing.T) {
	f, task, wt := addressingTask(t, nil, everyKind[0])
	head := wt.git("rev-parse", "HEAD")
	f.pushFromElsewhere(t, "main", "main.go", "package a // main moved on\n")
	wt.git("fetch", "-q", "origin")
	wt.git("merge", "-q", "--no-edit", "origin/main")
	merge, theirs := wt.git("rev-parse", "HEAD"), wt.git("rev-parse", "origin/main")

	fixed := withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(theirs)))
	wantRefusal(t, driver{Crew: f.Crew, task: task}.checkCommitsSince(head, fixed),
		"finding 1: it names commit "+theirs+" as its fix, which isn't one of the branch's own commits since "+head+", the last commit the review read",
		"it doesn't account for commit "+merge+", made since the review: name it in the outcome of the finding it fixed, or in other_commits")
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
					a.Then(agenttest.Returns(returning(withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(fix))))))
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

// A return has to account for every commit made since the review, whichever of the
// step's calls made it and however that call ended.
func TestAReturnAccountsForEveryCommitSinceTheReview(t *testing.T) {
	for name, earlierCall := range map[string]func(t *testing.T, f testCrew, task Task, a *watchedAgent, commits func()){
		"made by a call the user stopped": func(t *testing.T, f testCrew, task Task, a *watchedAgent, commits func()) {
			a.Then(agenttest.Exits())
			f.leaveACall(t, task, a, func() { <-a.exited; commits() })
			f.stopAndRelease(t, task, a)
		},
		"made by a call that hit a usage limit": func(t *testing.T, f testCrew, task Task, a *watchedAgent, commits func()) {
			a.starting = func(agent.Spec) error { commits(); return nil }
			a.Then(agenttest.EndsWith(limitOver))
			f.driveWith(task, a)
		},
		"made by a call that asked a question": func(t *testing.T, f testCrew, task Task, a *watchedAgent, commits func()) {
			a.starting = func(agent.Spec) error { commits(); return nil }
			a.Then(agenttest.Returns(asks))
			f.driveWith(task, a)
			answerOpen(t, task, "Keep it.")
		},
		"made by the call itself": nil,
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := addressingTask(t, nil, everyKind[0])
			nothingLeftRunning(t)
			before := len(recordsAfter(t, task, 0))
			var other string
			commits := func() { other = wt.commit("Try a lock", "lock.go", "package a\n") }
			a := watched(t)
			if earlierCall != nil {
				earlierCall(t, f, task, a, commits)
				if n := len(a.started); n != 1 {
					t.Fatalf("crew made %d calls before the one that returns, want 1", n)
				}
			}
			var refused, accounts worker.ReviewAddressed
			made := len(a.started)
			a.starting = func(agent.Spec) error {
				switch len(a.started) - made {
				case 0:
					if earlierCall == nil {
						commits()
					}
					refused = withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(wt.commit("Expire the cache", "cache.go", "package a\n"))))
					a.Then(agenttest.Returns(returning(refused)))
				case 1:
					accounts = refused
					accounts.OtherCommits = []worker.OtherCommit{{Commit: worker.Commit(other), Why: "It didn't help."}}
					a.Then(agenttest.Returns(returning(accounts)))
				default:
					t.Error("crew made another call after the return that accounts for the commit")
				}
				return nil
			}
			calls := f.driveTurns(t, task, a)[made:]

			why := "it doesn't account for commit " + other + ", made since the review: name it in the outcome of the finding it fixed, or in other_commits"
			ends := endsOf(t, task, worker.AddressingReview{})
			if got := ends[len(ends)-2:]; got[0].Why != why || got[1].Outcome != callReturned {
				t.Errorf("the two returns ended as %+v, want the first refused for %q and the second taken", got, why)
			}
			if !strings.Contains(calls[1].Prompt, why) {
				t.Errorf("the call after the refusal isn't told %q:\n%.600s", why, calls[1].Prompt)
			}
			addressingOnly(t, task, before, made+2)
			if got := lastStep(t, task); got != "reviewing" {
				t.Errorf("the task is at %s, want its next review", got)
			}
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
		return returning(withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(wt.commit("Expire the cache", "cache.go", "package a\n")))))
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
	f.driveTurns(t, task, takingTurns(t))
	if on := calledHeads(t, task); !slices.Equal(on, []string{head}) {
		t.Errorf("the call started on %q, want the review's head, %s", on, head)
	}
	if n := restacks(t, task); n != 0 {
		t.Errorf("crew restacked the branch %d time(s), want none", n)
	}
}

// A body GitHub wouldn't take is refused, as is one that drops the sentence crew wrote
// on the task's risk tier. The tier may have changed since the call was told of it, so
// crew takes a body that gives the old one.
func TestCheckNewBody(t *testing.T) {
	f, task, _ := addressingTask(t, nil, everyKind...)
	add(t, task, Record{Payload: &PRBody{Text: "Pages.\n\n## Risk\n\nLow risk: approve from the evidence.", TierLine: RiskLow.PRLine()}})
	f.set(t, task, "risk", "high") // raised since
	lowRisk := "Pages, 50 at a time.\n\n## Risk\n\nLow risk: approve from the evidence."
	for name, c := range map[string]struct{ body, why string }{
		"the tier it was told": {lowRisk, ""},
		"no tier in its Risk section": {"High risk: read the diff; security review ran.\n\n## Risk\n\nNone.",
			`the PR's new body (pr_body) leaves out crew's sentence on the task's risk tier: open its Risk section with "High risk: read the diff; security review ran."`},
		"blank":                  {" \n", "the PR's new body (pr_body) is blank: give the whole body, or leave it out"},
		"more than GitHub takes": {lowRisk + strings.Repeat("é", 65536), "and GitHub takes 65536: shorten it"},
	} {
		err := driver{Crew: f.Crew, task: task}.checkNewBody(recordsAfter(t, task, 0), c.body)
		if (err == nil) != (c.why == "") || err != nil && !strings.Contains(err.Error(), c.why) {
			t.Errorf("%s: checkNewBody = %v, want %q", name, err, c.why)
		}
	}
}

// With no body on record, the call is told what to start a new one from.
func TestPRBodyToldWithNoneOnRecord(t *testing.T) {
	told, err := prBodyTold(newTestCrew(t, "git").task(t, "pr: "+testPR))
	if err != nil {
		t.Fatal(err)
	}
	if want := "None is on record. Start from the PR's own, without the parts named below."; !strings.Contains(told, want) {
		t.Errorf("the call is told %q, want it to hold %q", told, want)
	}
}

// The call hears that the Claude reviewer didn't report, since a fix in tests alone needs
// another review then.
func TestTheCallIsToldThatTheClaudeReviewerDidntReport(t *testing.T) {
	_, task, _ := addressingTask(t, []string{reviewerClaude}, Finding{Reviewer: reviewerCodex, Severity: SeverityMustFix, Title: "A crash"})
	told, err := reviewFindingsTold(task)
	if want := "\nThe Claude reviewer didn't report in it.\n"; err != nil || !strings.Contains(told, want) {
		t.Errorf("the call is told, %v,\n%s\nwant %q in it", err, told, want)
	}
}

// The call reads each finding in its reviewer's words, and of a repeat, how the
// earlier finding was settled and whether the user has decided it since.
func TestFindingsAreToldInTheirReviewersWords(t *testing.T) {
	_, task, wt := addressingTask(t, nil, everyKind[1], everyKind[2], everyKind[3], everyKind[4])
	told, err := reviewFindingsTold(task)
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
- Repeats: finding 1.1, "Pages are cached twice", held at must fix. Its outcome: left for the user: its fix would cross criterion 2.
- Still with the user, who hasn't decided it: ` + "`still_open_from`" + ` is 1.

#### 3. [must fix] The lock is held
- Raised by: claude
- Labels: flipped, repeat
- Repeats: finding 1.2, "The lock is never freed", held at should fix. Its outcome: not a defect: the lock is freed on a.go:9.

#### 4. [must fix] Old pages still stay
- Raised by: codex
- Labels: repeat
- Repeats: finding 1.3, "Old pages stay", held at must fix. Its outcome: left for the user: its fix would cross criterion 2. The user decided: take the fix.`
	if told != want {
		t.Errorf("the call is told\n%s\nwant\n%s", told, want)
	}
}
