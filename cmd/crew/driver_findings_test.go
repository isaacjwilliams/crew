package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// foundTwo is what a judging call returns that found two things.
const foundTwo = `{"result":{"findings":["a.go:1: a name that lies","a.go:9: an odd loop"]}}`

// fixing is a turn that commits a fix and returns that it took finding 1 in it,
// and declined finding 2.
func fixing(wt gitRepo) func() string {
	return func() string { return tookOne(worker.Commit(wt.commit("fix", "a.go", "package fixed\n"))) }
}

// tookOne is the return of a call that took finding 1 in commit, and declined
// finding 2.
func tookOne(commit worker.Commit) string {
	return returning(worker.Addressed{
		Taken:    []worker.Taken{{Finding: 1, Commit: commit}},
		Declined: []worker.Declined{{Finding: 2, Why: "It reads each row once."}},
	})
}

// replies is a turn that does nothing and returns ret.
func replies(ret string) func() string { return func() string { return ret } }

func TestCheckFindingsRefusesAnEmptyOne(t *testing.T) {
	wantRefusal(t, checkFindings([]string{"a", " ", "b"}), "its finding 2 is empty")
}

// Each way a return can leave a finding unaccounted for is a reason to refuse
// it.
func TestCheckAddressed(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.enter(t, task, worker.AddressingObserver{})
	wt := gitRepo{t, task.Worktree()}
	earlier := worker.Commit(wt.commit("work"))
	declined := func(findings ...int) (all []worker.Declined) {
		for _, n := range findings {
			all = append(all, worker.Declined{Finding: n, Why: "It holds."})
		}
		return all
	}
	for name, c := range map[string]struct {
		addressed worker.Addressed
		whys      []string
	}{
		"each declined":          {worker.Addressed{Declined: declined(2, 1)}, nil},
		"one that isn't there":   {worker.Addressed{Declined: declined(0, 1, 2, 3)}, []string{"it names finding 0, but the findings are 1 to 2", "it names finding 3, but the findings are 1 to 2"}},
		"one named twice":        {worker.Addressed{Declined: declined(1, 2, 1)}, []string{"it names finding 1 more than once"}},
		"none named":             {worker.Addressed{}, []string{"it leaves out findings 1, 2 of 2"}},
		"no reason":              {worker.Addressed{Declined: []worker.Declined{{Finding: 1, Why: " "}, {Finding: 2, Why: "It holds."}}}, []string{"it declines finding 1 without saying why"}},
		"taken in an older one":  {worker.Addressed{Taken: []worker.Taken{{Finding: 1, Commit: earlier}}, Declined: declined(2)}, []string{"it says it took finding 1 in " + string(earlier) + ", which no call of this step made"}},
		"taken and declined too": {worker.Addressed{Taken: []worker.Taken{{Finding: 1, Commit: earlier}}, Declined: declined(1, 2)}, []string{"it says it took finding 1 in " + string(earlier) + ", which no call of this step made", "it names finding 1 more than once"}},
	} {
		t.Run(name, func(t *testing.T) {
			wantRefusal(t, checkAddressed(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), []string{"a", "b"}, c.addressed), c.whys...)
		})
	}
}

// What the observer found goes to the worker's session, numbered. A fix has to
// be a commit made at that step, by any of its calls.
func TestAddressingTheObserversFindings(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
	wt := gitRepo{t, task.Worktree()}
	earlier := worker.Commit(wt.commit("work", "a.go", "package a\n"))
	var fixed worker.Commit
	calls := f.driveTurns(t, task, takingTurns(t,
		replies(foundTwo),
		replies(tookOne(earlier)),
		func() string {
			fixed = worker.Commit(wt.commit("fix", "a.go", "package fixed\n"))
			wt.write("left.txt", "")
			return tookOne(fixed)
		},
		func() string {
			wt.git("rm", "-qf", "left.txt")
			return tookOne(fixed)
		}))

	if want := "1. a.go:1: a name that lies\n2. a.go:9: an odd loop"; !strings.Contains(calls[1].Prompt, want) {
		t.Errorf("the addressing call's prompt lacks\n%s\nit is\n%s", want, calls[1].Prompt)
	}
	var whys []string
	for _, end := range endsOf(t, task, worker.AddressingObserver{}) {
		whys = append(whys, end.Why)
	}
	want := []string{"it says it took finding 1 in " + string(earlier) + ", which no call of this step made", "the worktree has uncommitted changes", ""}
	if !slices.Equal(whys, want) {
		t.Errorf("the addressing calls' returns were refused for %q, want %q", whys, want)
	}
	if got := movesOf(t, task); !slices.Equal(got[len(got)-3:], []string{"Found", "Addressed", "Skipped"}) {
		t.Errorf("the task moved by %q, want Found, Addressed, Skipped last", got)
	}
}

// A fix has to be the call's own work, not a commit it merged in from the base.
func TestABaseCommitTheCallMergedInFixesNothing(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
	gitRepo{t, task.Worktree()}.commit("work", "a.go", "package a\n")
	var merged string
	f.driveTurns(t, task, takingTurns(t,
		replies(foundTwo),
		func() string {
			f.pushFromElsewhere(t, "main", "b.go", "package b\n")
			f.mergeMainIn(t)
			merged = gitRepo{t, f.origin}.git("rev-parse", "main")
			return tookOne(worker.Commit(merged))
		}))
	want := "it says it took finding 1 in " + merged + ", which no call of this step made"
	if ends := endsOf(t, task, worker.AddressingObserver{}); len(ends) == 0 || ends[0].Why != want {
		t.Errorf("the addressing calls ended with %+v, want the first refused: %s", ends, want)
	}
}

// crew show lists what the worker did about the observer's findings, from the
// records: each one it declined, whole, with its reason.
func TestShowListsTheFindingsAWorkerDeclined(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false)
	returnedCall(t, task, worker.Observing{}, worker.Return[worker.Observed]{Result: &worker.Observed{
		Findings: []string{"a.go:1: a name that lies", "a.go:9: an odd loop\nSuggestion: a map"}}})
	if got := withDeclinedFindings(task, []string{"## Log"}); !slices.Equal(got, []string{"## Log"}) {
		t.Errorf("before the worker has dealt with them, crew show prints %q", got)
	}
	returnedCall(t, task, worker.AddressingObserver{}, worker.Return[worker.Addressed]{Result: &worker.Addressed{
		Taken:    []worker.Taken{{Finding: 1, Commit: "abc1234"}},
		Declined: []worker.Declined{{Finding: 2, Why: "It reads each row once."}},
	}})
	want := `## Pre-PR review
The observer raised 2, and the worker took 1 and declined 1.
- a.go:9: an odd loop
  Suggestion: a map
  Declined: It reads each row once.

## Log`
	if got := strings.Join(withDeclinedFindings(task, []string{"## Log"}), "\n"); got != want {
		t.Errorf("crew show prints\n%s\nwant\n%s", got, want)
	}
}

// A raise to high risk can bring the observer back after the worker has dealt
// with its first findings. What the worker did still belongs to those.
func TestShowKeepsTheFindingsAWorkerDeclinedWhenTheObserverRunsAgain(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false)
	returnedCall(t, task, worker.Observing{}, worker.Return[worker.Observed]{Result: &worker.Observed{Findings: []string{"a.go:9: an odd loop"}}})
	returnedCall(t, task, worker.AddressingObserver{}, worker.Return[worker.Addressed]{Result: &worker.Addressed{
		Declined: []worker.Declined{{Finding: 1, Why: "It reads each row once."}},
	}})
	want := withDeclinedFindings(task, []string{"## Log"})
	returnedCall(t, task, worker.Observing{}, worker.Return[worker.Observed]{Result: &worker.Observed{Findings: []string{}}})
	if got := withDeclinedFindings(task, []string{"## Log"}); !slices.Equal(got, want) {
		t.Errorf("once the observer has run again, crew show prints %q, want %q still", got, want)
	}
}

// securityTask is prTask's at high risk, with its PR open and all a hand-over
// asks for on record but the security review, which it's about to have.
func securityTask(t *testing.T) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.set(t, task, "risk", "high")
	f.setting(t, "AUTO_REVIEWS=0")
	f.enter(t, task, worker.SecurityReviewing{})
	return f, task, gitRepo{t, f.worktree()}
}

// A review that finds nothing needs no fixing call, and is one the hand-over
// accepts.
func TestACleanSecurityReviewIsEnoughToHandOver(t *testing.T) {
	t.Parallel()
	f, task, _ := securityTask(t)
	before := len(recordsAfter(t, task, 0))
	f.driveTurns(t, task, takingTurns(t, replies(foundNone)))
	if got := stepsSince(t, task, before); !slices.Equal(got, []string{"Nothing: gathering-evidence"}) {
		t.Fatalf("the task moved by %q, want Nothing to gathering-evidence", got)
	}
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s: %s; want %s", moved.Move, moved.Why, moveHandedOver)
	}
}

// What the review found is on record as it returns, with what the review thinks
// is wrong. A stop before the fixing call loses none of it, and has nothing
// reviewed again. Once each finding is dealt with, the task's security review
// says what was done about it.
func TestSecurityFindingsAreKeptUntilTheyreDealtWith(t *testing.T) {
	t.Parallel()
	f, task, wt := securityTask(t)
	found := []string{"a.go:1: a token in a log line", "a.go:9: a path from the request. I think it's wrong: a.go:3 checks it."}
	f.driveTurns(t, task, takingTurns(t, replies(returning(worker.SecurityReviewed{Findings: found})))) // the fixing call ends at a usage limit
	if open, _ := openSecurityFindings(recordsAfter(t, task, 0)); open.Payload == nil || !slices.Equal(open.SecurityFindings().Findings, found) {
		t.Fatalf("the open findings are %+v, want %q", open.Payload, found)
	}

	calls := f.driveTurns(t, task, takingTurns(t, fixing(wt)))
	fixed := wt.git("rev-parse", "HEAD")
	if want := numbered(found); calls[0].Role != agent.Implementer || !strings.Contains(calls[0].Prompt, want) {
		t.Errorf("the first call after the stop is %s's, asked\n%s\nwant the implementer told\n%s", calls[0].Role, calls[0].Prompt, want)
	}
	if n := len(endsOf(t, task, worker.SecurityReviewing{})); n != 1 {
		t.Errorf("the security review ran %d times, want once", n)
	}
	records := recordsAfter(t, task, 0)
	review, _ := securityReviewRecord(records)
	want := "1. a.go:1: a token in a log line\n   Fixed in " + fixed + "\n2. a.go:9: a path from the request. I think it's wrong: a.go:3 checks it.\n   Not fixed: It reads each row once."
	if got := review.SecurityReview().Findings; got != want {
		t.Errorf("the security review on record says\n%s\nwant\n%s", got, want)
	}
	if open, ok := openSecurityFindings(records); ok {
		t.Errorf("the findings %+v are still open", open.Payload)
	}
}

// How many findings the review raised, and how many the worker took, stay on
// record with their calls.
func TestSecurityCallsKeepTheirCounts(t *testing.T) {
	t.Parallel()
	f, task, wt := securityTask(t)
	f.driveTurns(t, task, takingTurns(t, replies(foundTwo), fixing(wt)))
	records := recordsAfter(t, task, 0)
	raised, _, _ := lastResult[worker.SecurityReviewed](records, worker.SecurityReviewing{})
	did, _, _ := lastResult[worker.SecurityAddressed](records, worker.AddressingSecurity{})
	if len(raised.Findings) != 2 || len(did.Taken) != 1 {
		t.Errorf("the calls on record raised %d findings and took %d, want 2 and 1", len(raised.Findings), len(did.Taken))
	}
}

// A security review recorded while the fixing call runs leaves the call's findings
// its own to deal with: its return is taken, and says what was done about them.
func TestASecurityReviewRecordedDuringTheFixingCall(t *testing.T) {
	t.Parallel()
	f, task, wt := securityTask(t)
	fix := fixing(wt)
	f.driveTurns(t, task, takingTurns(t, replies(foundTwo), func() string {
		add(t, task, Record{Payload: &SecurityReview{Findings: "Both dealt with."}})
		return fix()
	}))
	if ends := endsOf(t, task, worker.AddressingSecurity{}); len(ends) != 1 || ends[0].Outcome != callReturned {
		t.Errorf("the fixing calls ended %+v, want one, whose return crew took", ends)
	}
	review, _ := securityReviewRecord(recordsAfter(t, task, 0))
	if got := review.SecurityReview().Findings; !strings.Contains(got, "Fixed in "+wt.git("rev-parse", "HEAD")) {
		t.Errorf("the security review on record says %q, want what the call did", got)
	}
}

// A security review someone records while the review step waits on a question, as
// when its call can't run /security-review, is the task's review: once the
// question is answered the task moves on, and reviews nothing again.
func TestASecurityReviewRecordedDuringTheReviewsQuestion(t *testing.T) {
	t.Parallel()
	f, task, _ := securityTask(t)
	f.asksAndIsAnswered(t, task, worker.SecurityReviewing{ReviewOwed: true}, "Who runs /security-review?", "I ran it, and recorded it.")
	add(t, task, Record{Payload: &SecurityReview{Findings: "One finding, fixed."}})
	before := len(recordsAfter(t, task, 0))
	f.driveTurns(t, task, takingTurns(t))
	if got, want := stepsSince(t, task, before), []string{`Skipped: gathering-evidence {"review_owed":true}`}; !slices.Equal(got, want) {
		t.Errorf("the task moved by %q, want %q", got, want)
	}
}

// A review refused for a commit is asked for its return again in its own
// session, which holds what it found.
func TestASecurityReviewRefusedForACommitKeepsItsSession(t *testing.T) {
	t.Parallel()
	f, task, wt := securityTask(t)
	calls := f.driveTurns(t, task, takingTurns(t, func() string { wt.commit("fix", "a.go", "package fixed\n"); return foundNone }, replies(foundNone)))
	if !calls[1].Resume || calls[1].Session != calls[0].Session {
		t.Errorf("the second call ran in session %s, resumed %v; want the first's, %s, resumed", calls[1].Session, calls[1].Resume, calls[0].Session)
	}
}

// Once the branch's own work has changed at either security step, the change is
// owed a review. A finding declined with no change owes none.
func TestAChangeTheSecurityReviewLedToIsOwedAReview(t *testing.T) {
	t.Parallel()
	declined := returning(worker.Addressed{Taken: []worker.Taken{}, Declined: []worker.Declined{{Finding: 1, Why: "It holds."}, {Finding: 2, Why: "It holds."}}})
	for name, c := range map[string]struct {
		turns func(wt gitRepo) []func() string
		steps []string
	}{
		"a fix": {func(wt gitRepo) []func() string { return []func() string{replies(foundTwo), fixing(wt)} },
			[]string{"Found: addressing-security", `Addressed: gathering-evidence {"review_owed":true}`}},
		"each declined": {func(gitRepo) []func() string { return []func() string{replies(foundTwo), replies(declined)} },
			[]string{"Found: addressing-security", "AllDeclined: gathering-evidence"}},
		"each declined, after a commit": {func(wt gitRepo) []func() string {
			return []func() string{replies(foundTwo), func() string { wt.commit("tidied", "a.go", "package tidied\n"); return declined }}
		}, []string{"Found: addressing-security", `Addressed: gathering-evidence {"review_owed":true}`}},
		"a commit by the review": {func(wt gitRepo) []func() string {
			return []func() string{func() string { wt.commit("fix", "a.go", "package fixed\n"); return foundNone }, replies(foundTwo), replies(declined)}
		}, []string{`Committed: security-reviewing {"review_owed":true}`, `Found: addressing-security {"review_owed":true}`, `AllDeclined: gathering-evidence {"review_owed":true}`}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := securityTask(t)
			before := len(recordsAfter(t, task, 0))
			f.driveTurns(t, task, takingTurns(t, c.turns(wt)...))
			if got := stepsSince(t, task, before); !slices.Equal(got, c.steps) {
				t.Errorf("the task moved by %q, want %q", got, c.steps)
			}
		})
	}
}

// A change crew can't rule out is owed a review too, as when this clone lacks the
// commit the step started at.
func TestASecurityStepFromACommitThisCloneLacksIsOwedAReview(t *testing.T) {
	t.Parallel()
	f, task, _ := securityTask(t)
	add(t, task, Record{Payload: &SecurityFindings{Findings: []string{"a"}}})
	add(t, task, Record{Payload: &Stepped{Step: "addressing-security", Move: "Found", Head: strings.Repeat("a", 40)}})
	before := len(recordsAfter(t, task, 0))
	f.driveTurns(t, task, takingTurns(t, replies(returning(worker.Addressed{Taken: []worker.Taken{}, Declined: []worker.Declined{{Finding: 1, Why: "It holds."}}}))))
	if got, want := stepsSince(t, task, before), []string{`Addressed: gathering-evidence {"review_owed":true}`}; !slices.Equal(got, want) {
		t.Errorf("the task moved by %q, want %q", got, want)
	}
}

// The step that judges changes no code: a return after a commit is refused, and
// one that leaves edits has the lead asked what to do with them.
func TestASecurityReviewThatChangesCodeIsRefused(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		change func(wt gitRepo)
		why    string
		asks   int
	}{
		"a commit":           {func(wt gitRepo) { wt.commit("fix", "a.go", "package fixed\n") }, "this step changes no code", 0},
		"uncommitted change": {func(wt gitRepo) { wt.write("a.go", "package fixed\n") }, "the worktree has uncommitted changes", 1},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := securityTask(t)
			f.driveTurns(t, task, takingTurns(t, func() string { c.change(wt); return foundTwo }))
			if end := endsOf(t, task, worker.SecurityReviewing{})[0]; end.Outcome != callRefused || !strings.Contains(end.Why, c.why) {
				t.Errorf("the review ended %+v, want it refused: %s", end, c.why)
			}
			records := recordsAfter(t, task, 0)
			_, reviewed := securityReviewRecord(records)
			if _, found := lastSecurityFindings(records); reviewed || found {
				t.Error("a refused review is on record")
			}
			if open, err := task.OpenQuestions(); err != nil || len(open) != c.asks {
				t.Errorf("the open questions are %+v, %v, want %d", open, err, c.asks)
			}
		})
	}
}

// While a finding is open, the task goes neither to evidence, nor to its PR, nor
// to the user, whatever its risk is now. It goes to the fixing call, and nothing
// is reviewed again.
func TestOpenSecurityFindingsHoldTheTaskBack(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		at    worker.Step
		moves []string
	}{
		"at evidence":          {worker.GatheringEvidence{}, []string{"SecurityOwed", "Found"}},
		"about to open its PR": {worker.OpeningPR{}, []string{"SecurityOwed", "Found"}},
		"at the hand-over":     {worker.HandingOver{}, []string{"RefusedSecurity", "Found"}},
		"back at the review":   {worker.SecurityReviewing{}, []string{"Found"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := securityTask(t)
			f.set(t, task, "risk", "medium")
			add(t, task, Record{Payload: &SecurityFindings{Findings: []string{"a", "b"}}})
			f.enter(t, task, c.at)
			before := len(movesOf(t, task))
			calls := f.driveTurns(t, task, takingTurns(t))
			if got := movesOf(t, task)[before:]; !slices.Equal(got, c.moves) || lastStep(t, task) != "addressing-security" || len(calls) != 1 {
				t.Errorf("the task moved by %q to %s, with %d calls; want %q to addressing-security, with one", got, lastStep(t, task), len(calls), c.moves)
			}
		})
	}
}
