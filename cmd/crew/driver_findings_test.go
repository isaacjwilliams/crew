package main

import (
	"reflect"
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

// Each way a return can leave a finding unaccounted for is a reason to refuse
// it.
func TestCheckAddressed(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.AddressingObserver{})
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
			check := checkAddressed(func([]Record) []string { return []string{"a", "b"} })
			wantRefusal(t, check(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), c.addressed), c.whys...)
		})
	}
}

// What the observer found goes to the worker's session, numbered. A fix has to
// be a commit made at that step, by any of its calls, and the ledger keeps each
// finding with what was done about it.
func TestAddressingTheObserversFindings(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.enter(t, f.implemented(t, f.task(t)), worker.Observing{})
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
			wt.git("rm", "-qf", "--ignore-unmatch", "left.txt")
			wt.git("clean", "-fq")
			return tookOne(fixed)
		}))

	if want := "1. a.go:1: a name that lies\n2. a.go:9: an odd loop"; !strings.Contains(calls[1].Prompt, want) {
		t.Errorf("the addressing call's prompt lacks\n%s\nit is\n%s", want, calls[1].Prompt)
	}
	ends := endsOf(t, task, worker.AddressingObserver{})
	var whys []string
	for _, end := range ends {
		whys = append(whys, end.Why)
	}
	want := []string{"it says it took finding 1 in " + string(earlier) + ", which no call of this step made", "the worktree has uncommitted changes", ""}
	if !slices.Equal(whys, want) {
		t.Errorf("the addressing calls' returns were refused for %q, want %q", whys, want)
	}
	if got := string(ends[len(ends)-1].Result); got != tookOne(fixed) {
		t.Errorf("the ledger keeps %s, want %s", got, tookOne(fixed))
	}
	if observed := endsOf(t, task, worker.Observing{}); string(observed[0].Result) != foundTwo {
		t.Errorf("the ledger keeps what was found as %s, want %s", observed[0].Result, foundTwo)
	}
	if got := movesOf(t, task); !slices.Equal(got[len(got)-3:], []string{"Found", "Addressed", "Skipped"}) {
		t.Errorf("the task moved by %q, want Found, Addressed, Skipped last", got)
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
	f, task, _ := securityTask(t)
	f.driveTurns(t, task, takingTurns(t, replies(foundNone)))
	if got := movesOf(t, task)[0]; got != "Nothing" || lastStep(t, task) != "gathering-evidence" {
		t.Fatalf("the task moved by %s to %s, want Nothing to gathering-evidence", got, lastStep(t, task))
	}
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s: %s; want %s", moved.Move, moved.Why, moveHandedOver)
	}
}

// What the review found is on record as it returns, and the worker's session
// fixes it. A stop between the two loses nothing and has nothing reviewed
// again. Once each finding is dealt with, the ledger shows what was done, and
// the task goes on.
func TestSecurityFindingsAreKeptUntilTheyreDealtWith(t *testing.T) {
	f, task, wt := securityTask(t)
	f.driveTurns(t, task, takingTurns(t, replies(foundTwo))) // the fixing call ends at a usage limit
	if open := openSecurityFindings(recordsAfter(t, task, 0)); len(open) != 2 {
		t.Fatalf("the open findings are %q, want both", open)
	}
	if got := strings.Join(evidenceLines(task, recordsAfter(t, task, 0)), "\n"); !strings.Contains(got, "2. a.go:9: an odd loop") {
		t.Errorf("crew show's evidence lacks the open findings:\n%s", got)
	}

	earlier := worker.Commit(wt.git("rev-parse", "HEAD"))
	calls := f.driveTurns(t, task, takingTurns(t, replies(tookOne(earlier)), fixing(wt)))
	fixed := wt.git("rev-parse", "HEAD")
	if calls[0].Role != agent.Implementer || !strings.Contains(calls[0].Prompt, "1. a.go:1: a name that lies\n2. a.go:9: an odd loop") {
		t.Errorf("the first call after the stop is %s's, asked\n%s\nwant the implementer told every finding", calls[0].Role, calls[0].Prompt)
	}
	refused := "it says it took finding 1 in " + string(earlier) + ", which no call of this step made"
	if !slices.ContainsFunc(endsOf(t, task, worker.AddressingSecurity{}), func(e CallEnded) bool { return e.Outcome == callRefused && e.Why == refused }) {
		t.Error("a fix from before the call wasn't refused")
	}
	if n := len(endsOf(t, task, worker.SecurityReviewing{})); n != 1 {
		t.Errorf("the security review ran %d times, want once", n)
	}
	records := recordsAfter(t, task, 0)
	review, _ := securityReviewRecord(records)
	for _, want := range []string{"a.go:1: a name that lies", fixed[:12], "a.go:9: an odd loop", "It reads each row once."} {
		if !strings.Contains(review.SecurityReview().Findings, want) {
			t.Errorf("the security review on record lacks %q:\n%s", want, review.SecurityReview().Findings)
		}
	}
	if open := openSecurityFindings(records); open != nil {
		t.Errorf("the findings %q are still open", open)
	}
}

// The step that judges changes no code: a commit it makes has its return
// refused.
func TestASecurityReviewThatCommitsIsRefused(t *testing.T) {
	f, task, wt := securityTask(t)
	f.driveTurns(t, task, takingTurns(t, func() string { wt.commit("fix"); return foundNone }))
	if end := endsOf(t, task, worker.SecurityReviewing{})[0]; end.Outcome != callRefused || !strings.Contains(end.Why, "this step changes no code") {
		t.Errorf("the review that committed ended %+v, want it refused", end)
	}
	if _, reviewed := securityReviewRecord(recordsAfter(t, task, 0)); reviewed {
		t.Error("a refused review is on record as the task's")
	}
}

// While a finding is open, the task goes neither to evidence nor to its
// hand-over, whatever step a repair puts it at and whatever its risk is now. It
// goes to the fixing call, and nothing is reviewed again.
func TestOpenSecurityFindingsHoldTheTaskBack(t *testing.T) {
	const why = "its security review found 2 problems, and nothing on record says what was done about it"
	for name, c := range map[string]struct {
		at    worker.Step
		moves []string
	}{
		"at evidence":      {worker.GatheringEvidence{}, []string{"SecurityOwed", "Found"}},
		"at the PR":        {worker.OpeningPR{}, []string{"SecurityOwed", "Found"}},
		"at the hand-over": {worker.HandingOver{}, []string{"RefusedSecurity", "Found"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := securityTask(t)
			f.set(t, task, "risk", "medium")
			add(t, task, Record{Payload: &SecurityFindings{Findings: []string{"a", "b"}}})
			f.enter(t, task, c.at)
			before := len(recordsAfter(t, task, 0))
			calls := f.driveTurns(t, task, takingTurns(t))
			var moves []string
			for _, r := range recordsAfter(t, task, before) {
				if s := r.Stepped(); s != nil {
					moves = append(moves, s.Move)
					if s.Move == "RefusedSecurity" && s.Why != why {
						t.Errorf("the hand-over was refused for %q, want %q", s.Why, why)
					}
				}
			}
			if !reflect.DeepEqual(moves, c.moves) || lastStep(t, task) != "addressing-security" || len(calls) != 1 {
				t.Errorf("the task moved by %q to %s, with %d calls; want %q to addressing-security, with its one", moves, lastStep(t, task), len(calls), c.moves)
			}
		})
	}
}
