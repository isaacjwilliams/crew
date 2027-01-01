package main

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// failsChecks puts on record that the checks of criteria failed on the branch as
// it is, and sends the task to fix them at step.
func (f testCrew) failsChecks(t *testing.T, task Task, step worker.FixingEvidence, criteria ...int) {
	t.Helper()
	head, err := branchHead(task)
	if err != nil {
		t.Fatal(err)
	}
	f.gatheringFails(t, task, step, failedOn(checked(head), criteria...))
}

// gatheringFails puts on record a gathering call that returned evidence with a
// failed check: the call, its result, the evidence records and the SomeFailed
// move, which sends the task to step.
func (f testCrew) gatheringFails(t *testing.T, task Task, step worker.FixingEvidence, evidence []worker.Evidence) {
	t.Helper()
	// A call names the entry into the step that made it, and the task may still be
	// fixing an earlier failure, so it enters GatheringEvidence again.
	f.moves(t, task, "Fixed", worker.GatheringEvidence{})
	at, _, err := stepIn(recordsAfter(t, task, 0))
	if err != nil {
		t.Fatal(err)
	}
	call := add(t, task, Record{Payload: &Called{Step: at.ID, Session: "gathering", Host: f.Host}})
	result := json.RawMessage(returning(worker.Gathered{Evidence: evidence}))
	add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callReturned, Result: result, Exited: true}})
	for _, e := range recorded(evidence) {
		add(t, task, Record{Payload: &e})
	}
	f.moves(t, task, moveSomeFailed, step)
}

// fixingTask is gatheringTask's, sent to fix its second criterion, with a review
// owed or not.
func fixingTask(t *testing.T, owed bool) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, wt := gatheringTask(t)
	f.failsChecks(t, task, worker.FixingEvidence{ReviewOwed: owed}, 2)
	if err := f.commitLedger("a failed check"); err != nil {
		t.Fatal(err)
	}
	return f, task, wt
}

// fixes is a turn that does work in wt, then returns the head it leaves.
func fixes(wt gitRepo, work func(wt gitRepo), summary string) func() string {
	return func() string {
		work(wt)
		return returning(worker.Fixed{Head: worker.Commit(wt.git("rev-parse", "HEAD")), Summary: summary})
	}
}

// What a fixing call can do to the branch.
func commitsNothing(gitRepo)     {}
func commitsAFix(wt gitRepo)     { wt.commit("Sort it", "b.go", "package a\n") }
func commitsNoChange(wt gitRepo) { wt.commit("Nothing") }

// stepsSince are the task's moves after its first n records, each with the step
// it entered and what that step carries, if anything.
func stepsSince(t *testing.T, task Task, n int) (steps []string) {
	t.Helper()
	for _, r := range recordsAfter(t, task, n) {
		if s := r.Stepped(); s != nil {
			step := s.Move + ": " + s.Step
			if len(s.Data) > 0 {
				step += " " + string(s.Data)
			}
			steps = append(steps, step)
		}
	}
	return steps
}

// An accepted fix has the evidence gathered again. It's owed a review when it
// changed the branch's own work, whatever the review budget says; otherwise it
// has to say what was done instead, and what was owed stays as it was.
func TestAFixIsJudgedByTheBranchsOwnWork(t *testing.T) {
	const (
		owed        = "gathering-evidence {\"review_owed\":true}"
		nothingOwed = "gathering-evidence"
		noSummary   = "the branch's own work is still what the failed checks ran on, and it doesn't say what was done instead of a code change (summary)"
	)
	for name, c := range map[string]struct {
		work    func(wt gitRepo)
		summary string
		owed    bool // before the fix
		budget  string
		move    string // "" when crew refuses the return, for want of a summary
	}{
		"a fix":                               {work: commitsAFix, move: "Fixed: " + owed},
		"a fix with no reviews in the budget": {work: commitsAFix, budget: "no", move: "Fixed: " + owed},
		"no commit":                           {work: commitsNothing, summary: "Restarted it.", move: "FixedOutsideCode: " + nothingOwed},
		"no commit, with a review owed":       {work: commitsNothing, summary: "Restarted it.", owed: true, move: "FixedOutsideCode: " + owed},
		"an empty commit":                     {work: commitsNoChange, summary: "Restarted it.", move: "FixedOutsideCode: " + nothingOwed},
		"a merge of the base":                 {work: gitRepo.mergeNewBase, summary: "Restarted it.", move: "FixedOutsideCode: " + nothingOwed},
		"no commit and no summary":            {work: commitsNothing, summary: " "},
		"an empty commit and no summary":      {work: commitsNoChange},
		"a merge of the base and no summary":  {work: gitRepo.mergeNewBase},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := fixingTask(t, c.owed)
			if c.budget != "" {
				f.set(t, task, "auto_review", c.budget)
				f.unlock()
			}
			before := len(recordsAfter(t, task, 0))
			calls := f.driveTurns(t, task, takingTurns(t, fixes(wt, c.work, c.summary)))
			steps := stepsSince(t, task, before)
			if c.move == "" { // the call after a refused return is told why
				if len(steps) != 0 || !strings.Contains(calls[1].Prompt, noSummary) {
					t.Errorf("the task made the moves %q, and the next call is told\n%s\nwant no move, and it told %s", steps, calls[1].Prompt, noSummary)
				}
				return
			}
			if !slices.Equal(steps, []string{c.move}) {
				t.Errorf("the task made the moves %q, want %q", steps, c.move)
			}
		})
	}
}

// Checks that failed on a commit this clone lacks leave crew nothing to compare
// the fix with, so it counts as a change to the code.
func TestAFixCrewCantCompareIsOwedAReview(t *testing.T) {
	f, task, wt := gatheringTask(t)
	f.gatheringFails(t, task, worker.FixingEvidence{}, failedOn(checked(strings.Repeat("a", 40)), 2))
	before := len(recordsAfter(t, task, 0))
	f.driveTurns(t, task, takingTurns(t, fixes(wt, commitsNothing, "")))
	if got, want := stepsSince(t, task, before), []string{"Fixed: gathering-evidence {\"review_owed\":true}"}; !slices.Equal(got, want) {
		t.Errorf("the task made the moves %q, want %q", got, want)
	}
}

// A fix names the branch's head, so crew and the call mean the same work.
func TestAFixThatNamesACommitBeforeTheHeadIsRefused(t *testing.T) {
	f, task, wt := fixingTask(t, false)
	old := wt.git("rev-parse", "HEAD")
	commitsAFix(wt)
	head := wt.git("rev-parse", "HEAD")
	records := append(recordsAfter(t, task, 0), Record{Payload: &CallEnded{Head: head}})
	got, err := readFixed(worker.FixingEvidence{})([]byte(returning(worker.Fixed{Head: worker.Commit(old), Summary: "Sorted it."})))
	if err != nil {
		t.Fatal(err)
	}
	wantRefusal(t, got.stepCheck(driver{Crew: f.Crew, task: task}, records),
		"it gives "+old+" as the branch's head, which is "+head)
}

// A return's move rests on nothing its check did: a return a driver kept is read
// again and moved on without one (driver.retake).
func TestAFixLeadsToItsMoveWithoutItsCheck(t *testing.T) {
	f, task, wt := fixingTask(t, false)
	got, err := readFixed(worker.FixingEvidence{})([]byte(fixes(wt, commitsAFix, "")()))
	if err != nil {
		t.Fatal(err)
	}
	next, _, err := got.next(driver{Crew: f.Crew, task: task})
	if want := (stepMove{"Fixed", worker.GatheringEvidence{ReviewOwed: true}}); err != nil || next != want {
		t.Errorf("the fix leads to %+v (%v), want %+v", next, err, want)
	}
}

// A failed check goes round through its fix to a review: the fixing call gets
// what failed, as crew recorded it, and the evidence is gathered again on its fix
// before the review it's owed.
func TestAFailedCheckIsFixedAndGatheredAgainBeforeItsReview(t *testing.T) {
	f, task, wt := gatheringTask(t)
	head := wt.git("rev-parse", "HEAD")
	before := len(recordsAfter(t, task, 0))
	evidence := failedOn(checked(head), 1, 2)
	evidence[1].Shows = "go test -run Sort: FAIL\nwant {{TASK}}, got \"\""
	calls := f.driveTurns(t, task, takingTurns(t,
		gathers(evidence),
		fixes(wt, commitsAFix, "Sorted it."),
		gathersHere(wt)))
	want := []string{
		"SomeFailed: fixing-evidence",
		"Fixed: gathering-evidence {\"review_owed\":true}",
		"AllHeldForReview: reviewing {\"review\":1}",
	}
	if steps := stepsSince(t, task, before); !slices.Equal(steps, want) {
		t.Errorf("the task made the moves %q, want %q", steps, want)
	}
	_, told, _ := strings.Cut(calls[1].Prompt, "# The checks that failed\n")
	failed := fmt.Sprintf("### 1. It pages. (on %s)\n\nthe check of 1: FAIL\n\n### 2. It sorts. (on %[1]s)\n\n%s", head[:12], evidence[1].Shows)
	if !strings.HasSuffix(strings.TrimSpace(told), "\n\n"+failed) || strings.Contains(told, "### 3.") {
		t.Errorf("the fixing call is told of the checks\n%s\nwant\n%s", told, failed)
	}
}

// Which checks failed in a gathering is what its call returned, wherever the
// task's records sit in their file and whatever else is among them.
func TestTheFailedChecksComeFromTheirGatheringsCall(t *testing.T) {
	f, task, wt := gatheringTask(t)
	var turns []func() string
	for _, criteria := range [][]int{{2}, {1}, {1, 2}} {
		turns = append(turns, failsAndIsFixed(wt, criteria...)...)
	}
	f.driveTurns(t, task, takingTurns(t, turns...))
	all := recordsAfter(t, task, 0)
	var moves []int // where each SomeFailed move is in all
	for i, r := range all {
		if s := r.Stepped(); s != nil && s.Move == moveSomeFailed {
			moves = append(moves, i)
		}
	}
	if len(moves) != 3 {
		t.Fatalf("the task made %d SomeFailed moves, want 3", len(moves))
	}

	head := wt.git("rev-parse", "HEAD")[:12]
	want := readsOfFailedChecks{
		told:     "### 1. It pages. (on " + head + ")\n\nthe check of 1: FAIL",
		question: "\nFailed: 2. It sorts.\nFailed: 1. It pages.\nFailed: 1. It pages.; 2. It sorts.",
		move:     "FixedOutsideCode",
	}
	for name, vary := range map[string]func([]Record) []Record{
		"as written": slices.Clone[[]Record],
		"other records between a call and its move": withRecordsBeforeEachSomeFailed,
		"the evidence at the end":                   withEvidenceLast,
		"the lines shuffled":                        shuffled,
	} {
		t.Run(name, func(t *testing.T) {
			if got := f.readsFailedChecks(t, task, wt, all, moves, vary); got != want {
				t.Errorf("crew reads\n%+v\nwant\n%+v", got, want)
			}
		})
	}
}

// readsFailedChecks is what crew makes of the task's records, all as vary has
// them, cut off after one of the SomeFailed moves, which are at moves in all.
func (f testCrew) readsFailedChecks(t *testing.T, task Task, wt gitRepo, all []Record, moves []int, vary func([]Record) []Record) (got readsOfFailedChecks) {
	t.Helper()
	// After two failed gatherings, so there's an earlier one to tell from the last.
	rewriteRecords(t, task, vary(all[:moves[1]+1]))
	told, err := failedChecks(task)
	if err != nil {
		t.Fatal(err)
	}
	got.told = told
	fix, err := readFixed(worker.FixingEvidence{})([]byte(fixes(wt, commitsNothing, "Restarted it.")()))
	if err != nil {
		t.Fatal(err)
	}
	d := driver{Crew: f.Crew, task: task}
	next, _, err := fix.next(d)
	if err != nil {
		t.Fatal(err)
	}
	got.move = next.name

	// After as many as it takes for crew to ask the lead.
	rewriteRecords(t, task, vary(all[:moves[maxFailedGathers-1]+1]))
	if _, err := d.askAboutFailedChecks(recordsAfter(t, task, 0), worker.FixingEvidence{}); err != nil {
		t.Fatal(err)
	}
	q := openQuestion(t, task)
	if q == nil {
		t.Fatal("crew asked nothing")
	}
	_, got.question, _ = strings.Cut(q.Text, "What should that step do?") // what follows lists the failures
	return got
}

// readsOfFailedChecks is what crew makes of a task's failed gatherings.
type readsOfFailedChecks struct {
	told     string // what the fixing call is told of the checks
	question string // the checks the question to the lead lists
	move     string // the move a fix that commits nothing leads to
}

// withRecordsBeforeEachSomeFailed adds, just before each SomeFailed move, a
// record crew orders, which the move then comes after, and one it doesn't.
func withRecordsBeforeEachSomeFailed(records []Record) []Record {
	var out []Record
	for _, r := range records {
		if s := r.Stepped(); s != nil && s.Move == moveSomeFailed {
			ordered := newRecord("test", records)
			ordered.Payload, ordered.After = &SecurityReview{Findings: "None."}, r.After
			unordered := newRecord("test", records)
			unordered.Payload = &Decided{Call: "worker", Text: "Sort in memory."}
			r.After = []string{ordered.ID}
			out = append(out, ordered, unordered)
		}
		out = append(out, r)
	}
	return out
}

// withEvidenceLast moves the evidence records to the end of the file.
func withEvidenceLast(records []Record) []Record {
	isEvidence := func(r Record) bool { return r.Evidence() != nil }
	others := slices.DeleteFunc(slices.Clone(records), isEvidence)
	evidence := slices.DeleteFunc(slices.Clone(records), func(r Record) bool { return !isEvidence(r) })
	return append(others, evidence...)
}

// shuffled is records in an order unlike the one they were written in.
func shuffled(records []Record) []Record {
	out := slices.Clone(records)
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

// The failed checks ran on the head the task came with, so a fixing call starts
// on that, even when the task's parent has moved since. The base check waits for
// the next gathering.
func TestAFixingCallStartsWithoutABaseCheck(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	wt := gitRepo{t, f.worktree()}
	f.failsChecks(t, task, worker.FixingEvidence{}, 1)
	head := wt.git("rev-parse", "HEAD")
	onto, _ := parentMoves[0].move(t, f) // the parent gets new commits
	before := len(calledHeads(t, task))  // failsChecks put a call on record
	f.driveTurns(t, task, takingTurns(t, fixes(wt, commitsNothing, "Restarted it.")))
	heads := calledHeads(t, task)[before:]
	if len(heads) != 2 || heads[0] != head {
		t.Fatalf("the calls started on %q, want the fix's on %s, then the gathering's", heads, head)
	}
	wt.git("merge-base", "--is-ancestor", onto, heads[1]) // or the gathering's base check didn't rebase it
}

// A fixing call that died is made again for the same failed checks. The next one
// finds the first's commits on the branch, and may return them as the fix.
func TestAFixingCallThatDiedAfterItsFixIsMadeAgain(t *testing.T) {
	f, task, wt := fixingTask(t, false)
	nothingLeftRunning(t)
	before := len(recordsAfter(t, task, 0))
	a := watched(t, agenttest.Exits())
	f.leaveACall(t, task, a, func() {
		<-a.exited
		commitsAFix(wt)
	})
	fix := wt.git("rev-parse", "HEAD")
	a.Then(agenttest.Returns(fixes(wt, commitsNothing, "")()))
	a.Then(agenttest.EndsWith(limitOver))
	calls := f.driveTurns(t, task, a)

	if got, want := stepsSince(t, task, before), []string{"Fixed: gathering-evidence {\"review_owed\":true}"}; !slices.Equal(got, want) {
		t.Errorf("the task made the moves %q, want %q", got, want)
	}
	if !strings.Contains(calls[1].Prompt, "\n\nthe check of 2: FAIL\n") || !strings.Contains(calls[1].Prompt, cutShortTold) {
		t.Errorf("the second fixing call is told\n%s\nwant the failed check, and that the first was cut short", calls[1].Prompt)
	}
	if head := wt.git("rev-parse", "HEAD"); head != fix {
		t.Errorf("the branch is at %s, want it at the first call's fix, %s", head, fix)
	}
	if evidence := evidenceAfter(t, task, before); len(evidence) != 0 {
		t.Errorf("crew recorded the evidence %+v before the fix was in", evidence)
	}
}

// gathersHere is a gathering call's turn on the head it finds, where the checks
// of criteria fail and the others hold.
func gathersHere(wt gitRepo, criteria ...int) func() string {
	return func() string {
		return returning(worker.Gathered{Evidence: failedOn(checked(wt.git("rev-parse", "HEAD")), criteria...)})
	}
}

// failsAndIsFixed are a gathering call's turn whose checks of criteria fail, and
// a fixing call's that restarts something.
func failsAndIsFixed(wt gitRepo, criteria ...int) []func() string {
	return []func() string{
		gathersHere(wt, criteria...),
		fixes(wt, commitsNothing, "Restarted it."),
	}
}

// The third gathering to show a failed check asks the lead, whichever criteria
// failed. The question lists what failed each time.
func TestTheThirdFailedGatheringAsksTheLead(t *testing.T) {
	for name, c := range map[string]struct {
		failed [3][]int
		says   string
	}{
		"one criterion each time": {[3][]int{{2}, {2}, {2}}, "\nFailed: 2. It sorts.\nFailed: 2. It sorts.\nFailed: 2. It sorts."},
		"criteria taking turns":   {[3][]int{{2}, {1}, {1, 2}}, "\nFailed: 2. It sorts.\nFailed: 1. It pages.\nFailed: 1. It pages.; 2. It sorts."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			var turns []func() string
			for _, criteria := range c.failed {
				turns = append(turns, failsAndIsFixed(wt, criteria...)...)
			}
			calls := f.driveTurns(t, task, takingTurns(t, turns...))
			if len(calls) != 5 {
				t.Errorf("crew made %d calls, want 5: no fix after the third gathering", len(calls))
			}
			q := openQuestion(t, task)
			if q == nil || q.Kind != QuestionFailedChecks || q.For != "lead" || !strings.HasSuffix(q.Text, c.says) {
				t.Fatalf("crew asked %+v, want the lead asked, with%s", q, c.says)
			}
			if at := lastStep(t, task); at != "blocked" {
				t.Errorf("the task is at %s, want blocked, on the answer", at)
			}
		})
	}
}

// The lead's answer resumes the step and starts the count again. A review owed
// when crew asked is still owed after a fix that changed no code.
func TestAnAnswerRestartsTheCountOfFailedGatherings(t *testing.T) {
	f, task, wt := gatheringTask(t)
	for range 3 {
		f.failsChecks(t, task, worker.FixingEvidence{ReviewOwed: true}, 2)
	}
	f.driveTurns(t, task, takingTurns(t))
	answerOpen(t, task, "Start the database first.")
	before := len(recordsAfter(t, task, 0))

	turns := []func() string{fixes(wt, commitsNothing, "Started it.")}
	turns = append(turns, failsAndIsFixed(wt, 2)...)
	calls := f.driveTurns(t, task, takingTurns(t, turns...))

	if !strings.Contains(calls[0].Prompt, "Start the database first.") || !strings.Contains(calls[0].Prompt, "\n\nthe check of 2: FAIL\n") {
		t.Errorf("the call after the answer is told\n%s\nwant the answer and the failed check", calls[0].Prompt)
	}
	fixing, gathering := "fixing-evidence {\"review_owed\":true}", "gathering-evidence {\"review_owed\":true}"
	want := []string{"Answered: " + fixing, "FixedOutsideCode: " + gathering,
		"SomeFailed: " + fixing, "FixedOutsideCode: " + gathering}
	if steps := stepsSince(t, task, before); !slices.Equal(steps, want) {
		t.Errorf("the task made the moves %q, want %q", steps, want)
	}
}

// Failures in an earlier round don't count in this one.
func TestAHandOverRestartsTheCountOfFailedGatherings(t *testing.T) {
	f, task, wt := gatheringTask(t)
	f.failsChecks(t, task, worker.FixingEvidence{}, 2)
	f.failsChecks(t, task, worker.FixingEvidence{}, 2)
	f.moves(t, task, moveHandedOver, worker.WithUser{})
	f.enter(t, task, worker.GatheringEvidence{})
	calls := f.driveTurns(t, task, takingTurns(t, failsAndIsFixed(wt, 2)...))
	if q := openQuestion(t, task); q != nil {
		t.Errorf("crew asked %q, want no question", q.Text)
	}
	if len(calls) < 2 {
		t.Errorf("crew made %d calls, want the failed check fixed", len(calls))
	}
}
