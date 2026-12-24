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

// gatheringTask is prTask's, about to gather its evidence: its third criterion
// is a user check, and its PR has a body on record and a review to come.
func gatheringTask(t *testing.T) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.set(t, task, "pr_mode", "ready", "auto_review", "2")
	f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
	f.enter(t, task, worker.GatheringEvidence{})
	return f, task, gitRepo{t, f.worktree()}
}

// checked is what a call says of the checks of gatheringTask's criteria, all
// run on commit but the user's, and all held.
func checked(commit string) []worker.Evidence {
	on := worker.Commit(commit)
	return []worker.Evidence{
		{Criterion: 1, Commit: on, Held: true, Ran: true, Shows: "go test -run Page: ok"},
		{Criterion: 2, Commit: on, Held: true, Ran: true, Shows: "go test -run Sort: ok"},
		{Criterion: 3, Commit: on, Held: true, Shows: "It needs a browser.\nTo try: open the list."},
	}
}

// oneFailed is evidence, but its second check ran and didn't hold.
func oneFailed(evidence []worker.Evidence) []worker.Evidence {
	evidence[1].Held, evidence[1].Shows = false, "go test -run Sort: FAIL"
	return evidence
}

// gathers is a turn that returns evidence.
func gathers(evidence []worker.Evidence) func() string {
	return func() string { return returning(worker.Gathered{Evidence: evidence}) }
}

// evidenceAfter is the evidence on the task's records but the first n.
func evidenceAfter(t *testing.T, task Task, n int) (evidence []CriterionEvidence) {
	t.Helper()
	for _, r := range recordsAfter(t, task, n) {
		if e := r.Evidence(); e != nil {
			evidence = append(evidence, *e)
		}
	}
	return evidence
}

// recorded is evidence as crew records it.
func recorded(evidence []worker.Evidence) (records []CriterionEvidence) {
	for _, e := range evidence {
		records = append(records, CriterionEvidence{Criterion: e.Criterion, Commit: string(e.Commit), Ran: e.Ran, Failed: e.Ran && !e.Held, Shows: e.Shows})
	}
	return records
}

// A return crew refuses records none of its evidence, and the next call is told
// every reason. What that one returns is recorded.
func TestRefusedEvidence(t *testing.T) {
	for name, c := range map[string]struct {
		returns func(wt gitRepo, good []worker.Evidence) []worker.Evidence
		whys    []string // OLD and BASE stand for the commits before the branch's head and its base
	}{
		"a criterion left out": {func(_ gitRepo, good []worker.Evidence) []worker.Evidence {
			return slices.Delete(good, 1, 2)
		}, []string{"it leaves out acceptance criteria 2 of 3"}},
		"a check not run, with no user check": {func(_ gitRepo, good []worker.Evidence) []worker.Evidence {
			good[0].Ran = false
			return good
		}, []string{"it says criterion 1's check didn't run (ran), but only a user check may be left to the user. Run it, or return a question that says what you tried"}},
		"work the branch has changed since": {func(wt gitRepo, good []worker.Evidence) []worker.Evidence {
			good[1].Commit = worker.Commit(wt.git("rev-parse", "HEAD^"))
			return good
		}, []string{"its evidence for acceptance criteria 2 ran on OLD, which holds other work than the branch has now"}},
		"the base's work": {func(wt gitRepo, good []worker.Evidence) []worker.Evidence {
			good[0].Commit = worker.Commit(wt.git("rev-parse", "origin/main"))
			return good
		}, []string{"its evidence for acceptance criteria 1 ran on BASE, which holds none of the task's own work, only what its branch has from main"}},
		"nothing shown": {func(_ gitRepo, good []worker.Evidence) []worker.Evidence {
			good[2].Shows = " "
			return good
		}, []string{"it doesn't say what criterion 3's check showed, or why it can't run (shows)"}},
		"a criterion given twice, and one the brief doesn't have": {func(_ gitRepo, good []worker.Evidence) []worker.Evidence {
			extra := good[0]
			extra.Criterion = 4
			return append(good, good[0], extra)
		}, []string{"it gives evidence for criterion 1 more than once", "it gives evidence for criterion 4, but the brief has criteria 1 to 3"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			old, base := wt.git("rev-parse", "HEAD"), wt.git("rev-parse", "origin/main")
			head := wt.commit("more", "b.go", "package a\n")
			before := len(recordsAfter(t, task, 0))
			var afterRefusal []CriterionEvidence

			calls := f.driveTurns(t, task, takingTurns(t, gathers(c.returns(wt, checked(head))), func() string {
				afterRefusal = evidenceAfter(t, task, before)
				return gathers(checked(head))()
			}))

			why := strings.NewReplacer("OLD", old, "BASE", base).Replace(strings.Join(c.whys, "\n"))
			if end := endsOf(t, task, worker.GatheringEvidence{})[0]; end.Outcome != callRefused || end.Why != why {
				t.Errorf("the first call ended %s:\n%s\nwant it refused:\n%s", end.Outcome, end.Why, why)
			}
			if !strings.Contains(calls[1].Prompt, why) {
				t.Errorf("the next call is told\n%s\nwant it to hold\n%s", calls[1].Prompt, why)
			}
			if len(afterRefusal) != 0 {
				t.Errorf("the refused return left the evidence %+v, want none", afterRefusal)
			}
			if got, want := evidenceAfter(t, task, before), recorded(checked(head)); !reflect.DeepEqual(got, want) {
				t.Errorf("the next return left the evidence %+v, want %+v", got, want)
			}
		})
	}
}

// Evidence that ran before a clean merge of the base still shows the branch's
// own work.
func TestEvidenceHoldsAcrossACleanMergeOfTheBase(t *testing.T) {
	f, task, wt := gatheringTask(t)
	ranOn := wt.git("rev-parse", "HEAD")
	wt.git("checkout", "-q", "--detach", "origin/main")
	wt.commit("theirs", "theirs.go", "package a\n")
	wt.git("push", "-q", "origin", "HEAD:main")
	wt.git("checkout", "-q", testBranch)
	wt.git("fetch", "-q", "origin")
	wt.git("merge", "-q", "--no-edit", "origin/main")
	if err := (driver{Crew: f.Crew, task: task}).checkRanOn(worker.Commit(ranOn)); err != nil {
		t.Errorf("the evidence is refused, since it ran on a commit %v", err)
	}
}

// What the checks showed goes on record in one commit with the move, and
// decides the move: any that failed to be fixed, and all held to what's next. A
// user check that wasn't run counts as held.
func TestEvidenceDecidesTheMove(t *testing.T) {
	for name, c := range map[string]struct {
		readies func(t *testing.T, f testCrew, task Task)
		returns func([]worker.Evidence) []worker.Evidence
		want    stepMove
	}{
		"all held, with the PR open": {nil, nil, stepMove{"AllHeldNoPR", worker.HandingOver{}}},
		"all held, with no PR to come": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "pr", "", "pr_mode", "none")
		}, nil, stepMove{"AllHeldNoPR", worker.HandingOver{}}},
		"all held, before the PR": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "pr", "")
		}, nil, stepMove{"AllHeld", worker.OpeningPR{}}},
		"one failed": {nil, oneFailed, stepMove{"SomeFailed", worker.GatheringEvidence{}.SomeFailed(worker.Gathered{})}},
		"all held, owed a review": {func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.GatheringEvidence{ReviewOwed: true})
		}, nil, stepMove{"AllHeldForReview", worker.Reviewing{Review: 1}}},
		"all held, owed a review its pass has no room for": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "auto_review", "no")
			f.enter(t, task, worker.GatheringEvidence{ReviewOwed: true})
		}, nil, stepMove{"AllHeldNoPR", worker.HandingOver{}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			if c.readies != nil {
				c.readies(t, f, task)
				f.unlock()
			}
			evidence := checked(wt.git("rev-parse", "HEAD"))
			if c.returns != nil {
				evidence = c.returns(evidence)
			}
			before := len(recordsAfter(t, task, 0))
			from, _ := git(f.Home, "rev-parse", "HEAD")

			f.driveTurns(t, task, takingTurns(t, gathers(evidence)))

			if got, want := evidenceAfter(t, task, before)[:3], recorded(evidence); !reflect.DeepEqual(got, want) {
				t.Errorf("crew recorded %+v, want %+v", got, want)
			}
			if commits, want := f.recordCommits(t, task, from), "call_ended evidence evidence evidence stepped "; !slices.Contains(commits, want) {
				t.Errorf("the ledger commits added %q, want one of %q", commits, want)
			}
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

// No task is handed over on evidence that says a check failed, as when a fix
// left the branch as it was, and its PR shows nothing of the failure.
func TestAFailedCheckHoldsTheHandOver(t *testing.T) {
	for name, withPR := range map[string]bool{"with a PR": true, "with no PR": false} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			if !withPR {
				f.set(t, task, "pr", "", "pr_mode", "none")
			}
			for _, e := range recorded(oneFailed(checked(wt.git("rev-parse", "HEAD")))) {
				add(t, task, Record{Payload: &e})
			}
			f.unlock()
			before := f.fakes.gh.PRs[0].Body
			if moved := f.handedOver(t, task); moved.Move != "RefusedEvidence" {
				t.Errorf("the hand-over made the move %+v, want RefusedEvidence", moved)
			}
			if task.Status() == PROpen {
				t.Error("the task was handed over")
			}
			if after := f.fakes.gh.PRs[0].Body; after != before {
				t.Errorf("the PR's body is now\n%s\nwant it as it was\n%s", after, before)
			}
		})
	}
}

// A call that commits, though its step changes no code, moves nothing on,
// however it ends. The evidence is gathered again on the new work, which then
// gets a review.
func TestACommitWhileGatheringIsGatheredAgainAndReviewed(t *testing.T) {
	for name, outcome := range map[string]func(result string) agenttest.Outcome{
		"and returns evidence": agenttest.Returns,
		"and asks a question":  func(string) agenttest.Outcome { return agenttest.Returns(asks) },
		"and fails":            func(string) agenttest.Outcome { return agenttest.EndsWith(agent.Failed{Why: overloaded}) },
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			before := len(recordsAfter(t, task, 0))
			head := ""
			a := watched(t)
			a.starting = func(agent.Spec) error {
				switch len(a.started) {
				case 0:
					head = wt.commit("a fix", "b.go", "package a\n")
					a.Then(outcome(gathers(checked(head))()))
				case 1:
					a.Then(agenttest.Returns(gathers(checked(head))()))
				default:
					a.Then(agenttest.EndsWith(agent.UsageLimit{}))
				}
				return nil
			}
			f.driveTurns(t, task, a)

			if got, want := movesOf(t, task), []string{"dispatch", moveCommitted, "AllHeldForReview"}; !slices.Equal(got, want) {
				t.Errorf("the task made the moves %q, want %q", got, want)
			}
			if got, want := evidenceAfter(t, task, before), recorded(checked(head)); !reflect.DeepEqual(got, want) {
				t.Errorf("crew recorded %+v, want %+v", got, want)
			}
		})
	}
}

// A gathering call cut short by the task's move here from another host counts
// as having committed when origin's branch isn't where that call started,
// wherever the branch here was, and when crew can't bring the two level.
func TestAGatheringCallOnAnotherHostIsJudgedByOriginsBranch(t *testing.T) {
	const pushed = "refs/remotes/origin/" + testBranch
	for name, c := range map[string]struct {
		behind  bool   // origin has a commit the branch here lacks
		started string // where the call started
		offline bool
		moves   []string
	}{
		"it committed nothing":                         {started: testBranch, moves: []string{"dispatch"}},
		"it committed nothing, and we're behind":       {behind: true, started: pushed, moves: []string{"dispatch"}},
		"it committed, and we're behind":               {behind: true, started: testBranch, moves: []string{"dispatch", moveCommitted}},
		"it may have committed, and origin is offline": {started: testBranch, offline: true, moves: []string{"dispatch", moveCommitted}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			if c.behind {
				f.pushFromElsewhere(t, testBranch, "b.go", "package a\n")
				wt.git("fetch", "-q", "origin")
			}
			entered := steppedInOrder(recordsAfter(t, task, 0))
			add(t, task, Record{Payload: &Called{Step: entered[len(entered)-1].ID, Role: agent.Implementer, Worker: true, Session: "theirs", Fresh: true, Host: "elsewhere", Head: wt.git("rev-parse", c.started)}})
			if c.offline {
				wt.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
			}
			f.driveTurns(t, task, takingTurns(t))
			if got := movesOf(t, task); !slices.Equal(got, c.moves) {
				t.Errorf("the task made the moves %q, want %q", got, c.moves)
			}
		})
	}
}

// Calls that keep committing run out of tries like any others that crew
// refuses, and the step is entered again once.
func TestCallsThatKeepCommittingRunOutOfTries(t *testing.T) {
	f, task, wt := gatheringTask(t)
	turn := func() string { return gathers(checked(wt.commit("again", "b.go", "package a\n")))() }
	calls := f.driveTurns(t, task, takingTurns(t, slices.Repeat([]func() string{turn}, maxTries+1)...))
	if len(calls) != maxTries {
		t.Errorf("crew made %d calls, want %d", len(calls), maxTries)
	}
	if got := movesOf(t, task); len(got) != 3 || got[1] != moveCommitted {
		t.Errorf("the task made the moves %q, want it entered again once, then one to its question", got)
	}
}

// Changes a call leaves uncommitted stay in the worktree, and the lead is asked
// what to do with them. Once the next call has committed them, as it's told to,
// they're gathered on and reviewed like any commit.
func TestEditsLeftWhileGatheringWaitForTheLead(t *testing.T) {
	f, task, wt := gatheringTask(t)
	before := len(recordsAfter(t, task, 0))
	head := wt.git("rev-parse", "HEAD")
	a := takingTurns(t,
		func() string {
			wt.write("b.go", "package a // the fix\n")
			return gathers(checked(head))()
		},
		func() string {
			wt.git("commit", "-qam", "the fix")
			head = wt.git("rev-parse", "HEAD")
			return gathers(checked(head))()
		},
		func() string { return gathers(checked(head))() },
	)
	if calls := f.driveTurns(t, task, a); len(calls) != 1 {
		t.Fatalf("crew made %d calls before an answer, want 1", len(calls))
	}

	open, err := task.OpenQuestions()
	if err != nil || len(open) != 1 {
		t.Fatalf("the open questions are %+v, %v, want one", open, err)
	}
	if q := open[0].Question(); q.Kind != QuestionEdits || q.Asker != "crew" || q.For != "lead" || !strings.Contains(q.Text, "b.go") {
		t.Errorf("crew asked %+v, want the lead asked about b.go", q)
	}
	if left, err := os.ReadFile(filepath.Join(f.worktree(), "b.go")); err != nil || string(left) != "package a // the fix\n" {
		t.Errorf("the edit is %q now (%v), want it as the call left it", left, err)
	}
	if got := evidenceAfter(t, task, before); len(got) != 0 {
		t.Errorf("crew recorded %+v, want nothing", got)
	}

	answerOpen(t, task, "Commit it.")
	f.driveTurns(t, task, a)
	if !strings.Contains(a.started[1].Prompt, "Commit it.") {
		t.Errorf("the next call isn't told the answer:\n%s", a.started[1].Prompt)
	}
	if got, want := movesOf(t, task), []string{"dispatch", "Asked", moveAnswered, moveCommitted, "AllHeldForReview"}; !slices.Equal(got, want) {
		t.Errorf("the task made the moves %q, want %q", got, want)
	}
	if got, want := evidenceAfter(t, task, before), recorded(checked(head)); !reflect.DeepEqual(got, want) {
		t.Errorf("crew recorded %+v, want %+v", got, want)
	}
}

// A call that failed may have been partway through its edits, so the next call
// carries on from them, and the lead isn't asked.
func TestEditsLeftByACallThatFailedStayForTheNext(t *testing.T) {
	f, task, wt := gatheringTask(t)
	a := watched(t, agenttest.EndsWith(agent.Failed{Why: overloaded}), agenttest.EndsWith(agent.UsageLimit{}))
	a.starting = func(agent.Spec) error {
		if len(a.started) == 0 {
			wt.write("b.go", "package a // half a fix\n")
		}
		return nil
	}
	if calls := f.driveTurns(t, task, a); len(calls) != 2 {
		t.Errorf("crew made %d calls, want a second after the one that failed", len(calls))
	}
	if open, err := task.OpenQuestions(); err != nil || len(open) != 0 {
		t.Errorf("the open questions are %+v, %v, want none", open, err)
	}
	if left, err := os.ReadFile(filepath.Join(f.worktree(), "b.go")); err != nil || string(left) != "package a // half a fix\n" {
		t.Errorf("the edit is %q now (%v), want it as the call left it", left, err)
	}
}

// A call that both commits and leaves an edit still owes the commit a review,
// once the lead has settled the edit.
func TestACommitIsReviewedAfterItsEditIsSettled(t *testing.T) {
	f, task, wt := gatheringTask(t)
	head := ""
	a := takingTurns(t,
		func() string {
			head = wt.commit("a fix", "b.go", "package a\n")
			wt.write("b.go", "package a // more\n")
			return gathers(checked(head))()
		},
		func() string { return gathers(checked(head))() },
	)
	f.driveTurns(t, task, a)
	wt.git("reset", "-q", "--hard")
	answerOpen(t, task, "I dropped it.")
	f.driveTurns(t, task, a)
	if got, want := movesOf(t, task), []string{"dispatch", "Asked", moveAnswered, "AllHeldForReview"}; !slices.Equal(got, want) {
		t.Errorf("the task made the moves %q, want %q", got, want)
	}
}
