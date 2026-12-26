package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// foundTwo is what a judging call returns that found two things.
const foundTwo = `{"result":{"findings":["a.go:1: a name that lies","a.go:9: an odd loop"]}}`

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
	returnedCall(t, task, worker.Observing{}, worker.Return[worker.Observed]{Result: &worker.Observed{Findings: []string{"a", "b"}}})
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
			wantRefusal(t, checkAddressed(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), c.addressed), c.whys...)
		})
	}
}

// What the observer found goes to the worker's session, numbered. A fix has to
// be a commit made at that step, by any of its calls.
func TestAddressingTheObserversFindings(t *testing.T) {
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
