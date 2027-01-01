package main

import (
	"fmt"
	"os"
	"path/filepath"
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

// allHeld is evidence as checked gives it.
func allHeld(evidence []worker.Evidence) []worker.Evidence { return evidence }

// oneFailed is evidence, but its second check ran and didn't hold.
func oneFailed(evidence []worker.Evidence) []worker.Evidence { return failedOn(evidence, 2) }

// failedOn is evidence, but the check of each of criteria ran and didn't hold.
func failedOn(evidence []worker.Evidence, criteria ...int) []worker.Evidence {
	for _, n := range criteria {
		evidence[n-1].Held, evidence[n-1].Shows = false, fmt.Sprintf("the check of %d: FAIL", n)
	}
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

// recorded is evidence for gatheringTask's criteria as crew records it.
func recorded(evidence []worker.Evidence) (records []CriterionEvidence) {
	words := []string{"It pages.", "It sorts.", "User check: it looks right."}
	for _, e := range evidence {
		records = append(records, CriterionEvidence{Criterion: e.Criterion, Commit: string(e.Commit), Ran: e.Ran, Failed: e.Ran && !e.Held, Shows: e.Shows, Wording: words[e.Criterion-1]})
	}
	return records
}

// A return has to give each of the brief's criteria once, and say what its check
// showed, on the branch's own work as it is now. crew refuses one that doesn't,
// with every reason.
func TestCheckGathered(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		returns func(wt gitRepo, good []worker.Evidence) []worker.Evidence
		whys    []string // OLD and BASE stand for the commits before the branch's head and its base
	}{
		"work from before a clean merge of the base": {func(wt gitRepo, good []worker.Evidence) []worker.Evidence {
			wt.mergeNewBase()
			return good
		}, nil},
		"a criterion left out": {func(_ gitRepo, good []worker.Evidence) []worker.Evidence {
			return slices.Delete(good, 0, 1)
		}, []string{"it leaves out acceptance criteria 1 of 3"}},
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
			extra, none := good[0], good[0]
			extra.Criterion, none.Criterion = 4, 0
			return append(good, good[0], extra, none)
		}, []string{"it gives evidence for criterion 1 more than once", "it gives evidence for criterion 4, but the brief has criteria 1 to 3", "it gives evidence for criterion 0, but the brief has criteria 1 to 3"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			old, base := wt.git("rev-parse", "HEAD"), wt.git("rev-parse", "origin/main")
			head := wt.commit("more", "b.go", "package a\n")
			var whys []string
			for _, why := range c.whys {
				whys = append(whys, strings.NewReplacer("OLD", old, "BASE", base).Replace(why))
			}
			ret := worker.Gathered{Evidence: c.returns(wt, checked(head))}
			wantRefusal(t, checkGathered(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), ret), whys...)
		})
	}
}

// A commit before the one crew recorded the task's work starting from is the
// parent's, even once the parent's rebase leaves it off origin/<base>.
func TestCheckGatheredRefusesACommitBeforeTheRecordedBase(t *testing.T) {
	f, task, wt := gatheringTask(t)
	parent := wt.commit("parent's first", "p1.go", "package p\n")
	cut := wt.commit("parent's second", "p2.go", "package p\n")
	head := wt.commit("own work", "c.go", "package c\n")
	f.set(t, task, "base_sha", cut)
	evidence := checked(head)
	evidence[0].Commit = worker.Commit(parent)
	wantRefusal(t, checkGathered(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), worker.Gathered{Evidence: evidence}),
		"its evidence for acceptance criteria 1 ran on "+parent+", which holds none of the task's own work, only what its branch has from main")
}

// With no criteria crew can count, evidence for none of them isn't all of it.
func TestCheckGatheredRefusesABriefWithNoCriteria(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	wantRefusal(t, checkGathered(driver{Crew: f.Crew, task: task}, nil, worker.Gathered{}),
		"the brief's ## Acceptance criteria has no '- ' items to record evidence for: return a question that asks for them to be written that way")
}

// A return crew refuses (TestCheckGathered has the reasons) records none of its
// evidence, and the next call is told why. What that one returns is recorded.
func TestRefusedEvidence(t *testing.T) {
	t.Parallel()
	f, task, wt := gatheringTask(t)
	head := wt.git("rev-parse", "HEAD")
	before := len(recordsAfter(t, task, 0))
	var afterRefusal []CriterionEvidence
	calls := f.driveTurns(t, task, takingTurns(t, gathers(checked(head)[1:]), func() string {
		afterRefusal = evidenceAfter(t, task, before)
		return gathers(checked(head))()
	}))
	if why := "it leaves out acceptance criteria 1 of 3"; !strings.Contains(calls[1].Prompt, why) {
		t.Errorf("the next call is told\n%s\nwant it to hold\n%s", calls[1].Prompt, why)
	}
	if len(afterRefusal) != 0 {
		t.Errorf("the refused return left the evidence %+v, want none", afterRefusal)
	}
	if got, want := evidenceAfter(t, task, before), recorded(checked(head)); !reflect.DeepEqual(got, want) {
		t.Errorf("the next return left the evidence %+v, want %+v", got, want)
	}
}

// mergeNewBase gives the base a commit on origin, and merges it into the branch.
func (g gitRepo) mergeNewBase() {
	g.git("checkout", "-q", "--detach", "origin/main")
	g.commit("theirs", "theirs.go", "package a\n")
	g.git("push", "-q", "origin", "HEAD:main")
	g.git("checkout", "-q", testBranch)
	g.git("fetch", "-q", "origin")
	g.git("merge", "-q", "--no-edit", "origin/main")
}

// What the checks showed goes on record in one commit with the move, and
// decides the move: any that failed to be fixed, and all held to what's next. A
// user check that wasn't run counts as held.
func TestEvidenceDecidesTheMove(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		readies func(t *testing.T, f testCrew, task Task)
		returns func([]worker.Evidence) []worker.Evidence
		want    stepMove
	}{
		"all held, with the PR open": {nil, allHeld, stepMove{"AllHeldNoPR", worker.HandingOver{}}},
		"all held, with no PR to come": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "pr", "", "pr_mode", "none")
		}, allHeld, stepMove{"AllHeldNoPR", worker.HandingOver{}}},
		"all held, before the PR": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "pr", "")
		}, allHeld, stepMove{"AllHeld", worker.OpeningPR{}}},
		"all held, before the PR, owed a review": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "pr", "")
			f.enter(t, task, worker.GatheringEvidence{ReviewOwed: true})
		}, allHeld, stepMove{"AllHeld", worker.OpeningPR{}}},
		"one failed": {nil, oneFailed, stepMove{"SomeFailed", worker.FixingEvidence{}}},
		"all held, owed a review": {func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.GatheringEvidence{ReviewOwed: true})
		}, allHeld, stepMove{"AllHeldForReview", worker.Reviewing{Review: 1}}},
		"all held, owed a review its pass has no room for": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "auto_review", "no")
			f.enter(t, task, worker.GatheringEvidence{ReviewOwed: true})
		}, allHeld, stepMove{"AllHeldNoPR", worker.HandingOver{}}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			if c.readies != nil {
				c.readies(t, f, task)
				f.unlock()
			}
			evidence := c.returns(checked(wt.git("rev-parse", "HEAD")))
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

// A call that commits, though its step changes no code, moves nothing on,
// however it ends. The evidence is gathered again on the new work, which then
// gets a review.
func TestACommitWhileGatheringIsGatheredAgainAndReviewed(t *testing.T) {
	t.Parallel()
	for name, outcome := range map[string]func(result string) agenttest.Outcome{
		"and returns evidence": agenttest.Returns,
		"and dies":             func(string) agenttest.Outcome { return agenttest.Exits() },
		"and asks a question":  func(string) agenttest.Outcome { return agenttest.Returns(asks) },
		"and fails":            func(string) agenttest.Outcome { return agenttest.EndsWith(agent.Failed{Why: overloaded}) },
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			before := len(recordsAfter(t, task, 0))
			head := ""
			a := watched(t)
			a.starting = func(agent.Spec) error {
				if len(a.started) == 0 {
					head = wt.commit("a fix", "b.go", "package a\n")
					a.Then(outcome(gathers(checked(head))()))
					a.Then(agenttest.Returns(gathers(checked(head))()))
				}
				return nil
			}
			f.driveTurns(t, task, a)

			wantMoves(t, task, moveOpened, "dispatch", moveCommitted, "AllHeldForReview")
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
	t.Parallel()
	const pushed = "refs/remotes/origin/" + testBranch
	for name, c := range map[string]struct {
		behind  bool   // origin has a commit the branch here lacks
		started string // where the call started
		offline bool
		// Whether crew counts it as having committed, and the next call's move.
		committed bool
		next      string
	}{
		"it committed nothing":                         {started: testBranch, next: "AllHeldNoPR"},
		"it committed nothing, and we're behind":       {behind: true, started: pushed, next: "AllHeldNoPR"},
		"it committed, and we're behind":               {behind: true, started: testBranch, committed: true, next: "AllHeldForReview"},
		"it may have committed, and origin is offline": {started: testBranch, offline: true, committed: true, next: "AllHeldForReview"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			if c.behind {
				f.pushFromElsewhere(t, testBranch, "b.go", "package a\n")
				wt.git("fetch", "-q", "origin")
			}
			started := wt.git("rev-parse", c.started)
			entered := add(t, task, Record{Payload: &Stepped{Step: "gathering-evidence", Move: "dispatch", Head: started}})
			add(t, task, Record{Payload: &Called{Step: entered.ID, Role: agent.Implementer, Worker: true, Session: "theirs", Fresh: true, Host: "elsewhere", Head: started}})
			if c.offline {
				wt.git("remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone"))
			}
			before := len(recordsAfter(t, task, 0))
			head := ""
			f.driveTurns(t, task, takingTurns(t, func() string {
				head = wt.git("rev-parse", "HEAD")
				return gathers(checked(head))()
			}))

			want := []string{"dispatch", "dispatch"}
			if c.committed {
				want = append(want, moveCommitted)
			}
			want = append(want, c.next)
			if got := movesOf(t, task); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Errorf("the task made the moves %q, want them to start with %q", got, want)
			}
			if got, want := evidenceAfter(t, task, before), recorded(checked(head)); !reflect.DeepEqual(got, want) {
				t.Errorf("crew recorded %+v, want %+v", got, want)
			}
		})
	}
}

// Calls that keep committing run out of tries like any others that crew
// refuses, and the step is entered again once.
func TestCallsThatKeepCommittingRunOutOfTries(t *testing.T) {
	t.Parallel()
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
// what to do with them, and told what the call itself asked. Once the next call
// has committed them, as it's told to, they're gathered on and reviewed like any
// commit.
func TestEditsLeftWhileGatheringWaitForTheLead(t *testing.T) {
	t.Parallel()
	f, task, wt := gatheringTask(t)
	before := len(recordsAfter(t, task, 0))
	head := ""
	a := takingTurns(t,
		func() string {
			wt.write("b.go", "package a // the fix\n")
			return asks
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
	if q := open[0].Question(); q.Kind != QuestionEdits || q.Asker != "crew" || q.For != "lead" || !strings.Contains(q.Text, "b.go") || !strings.Contains(q.Text, "Keep the old flag?") {
		t.Errorf("crew asked %+v, want the lead asked about b.go, and told the call's question", q)
	}
	if left, err := os.ReadFile(filepath.Join(f.worktree(), "b.go")); err != nil || string(left) != "package a // the fix\n" {
		t.Errorf("the edit is %q now (%v), want it as the call left it", left, err)
	}

	answerOpen(t, task, "Commit it.")
	f.driveTurns(t, task, a)
	if !strings.Contains(a.started[1].Prompt, "Commit it.") {
		t.Errorf("the next call isn't told the answer:\n%s", a.started[1].Prompt)
	}
	wantMoves(t, task, moveOpened, "dispatch", "Asked", moveAnswered, moveCommitted, "AllHeldForReview")
	if got, want := evidenceAfter(t, task, before), recorded(checked(head)); !reflect.DeepEqual(got, want) {
		t.Errorf("crew recorded %+v, want %+v", got, want)
	}
}

// A call that failed or died may have been partway through its edits, so the
// next call carries on from them, and the lead isn't asked.
func TestEditsLeftByACallThatDidNotReturnStayForTheNext(t *testing.T) {
	t.Parallel()
	const edit = "package a // half a fix\n"
	for name, outcome := range map[string]agenttest.Outcome{
		"it failed": agenttest.EndsWith(agent.Failed{Why: overloaded}),
		"it died":   agenttest.Exits(),
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			head := wt.git("rev-parse", "HEAD")
			a := watched(t, outcome, agenttest.Returns(gathers(checked(head))()))
			a.starting = func(agent.Spec) error {
				if len(a.started) == 0 {
					wt.write("b.go", edit)
					return nil
				}
				if left, err := os.ReadFile(filepath.Join(f.worktree(), "b.go")); err != nil || string(left) != edit {
					t.Errorf("the next call finds the edit as %q (%v), want it as the first left it", left, err)
				}
				wt.git("reset", "-q", "--hard")
				return nil
			}
			f.driveTurns(t, task, a)
			if got, want := movesOf(t, task)[:2], []string{"dispatch", "AllHeldNoPR"}; !slices.Equal(got, want) {
				t.Errorf("the task first made the moves %q, want %q", got, want)
			}
		})
	}
}

// Whatever was committed by the time the lead answers about a call's edits owes
// a review, whoever committed it. A commit reverted since, or a clean merge
// of the base, owes none.
func TestCommitsAroundTheEditsQuestionAreReviewed(t *testing.T) {
	t.Parallel()
	fix := func(wt gitRepo) { wt.commit("a fix", "b.go", "package a\n") }
	drop := []string{"reset", "-q", "--hard"}
	for name, c := range map[string]struct {
		commits func(wt gitRepo) // what the call does before its edit, when it isn't nil
		settles []string         // git's arguments, before the lead answers
		moves   []string         // from the answer on
	}{
		"the call's own": {fix, drop, []string{moveCommitted, "AllHeldForReview"}},
		"the lead's":     {nil, []string{"commit", "-qam", "the fix"}, []string{moveCommitted, "AllHeldForReview"}},
		"the call's own, reverted": {func(wt gitRepo) {
			fix(wt)
			wt.git("revert", "--no-edit", "HEAD")
		}, drop, []string{"AllHeldNoPR"}},
		"the call's merge of the base": {gitRepo.mergeNewBase, drop, []string{"AllHeldNoPR"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := gatheringTask(t)
			a := takingTurns(t,
				func() string {
					if c.commits != nil {
						c.commits(wt)
					}
					wt.write("b.go", "package a // more\n")
					return gathers(checked(wt.git("rev-parse", "HEAD")))()
				},
				func() string { return gathers(checked(wt.git("rev-parse", "HEAD")))() },
			)
			f.driveTurns(t, task, a)
			wt.git(c.settles...)
			answerOpen(t, task, "It's settled.")
			f.driveTurns(t, task, a)
			want := append([]string{"dispatch", "Asked", moveAnswered}, c.moves...)
			if got := movesOf(t, task); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
				t.Errorf("the task made the moves %q, want them to start with %q", got, want)
			}
		})
	}
}

// A commit made while crew waits for an answer before the step's first call owes
// a review too.
func TestACommitBeforeTheFirstGatheringCallIsReviewed(t *testing.T) {
	t.Parallel()
	f, task, _ := prTask(t)
	brief := strings.ReplaceAll(contents(t, task.Doc), "\n- ", "\n")
	if err := os.WriteFile(task.Path, []byte(brief), 0o644); err != nil {
		t.Fatal(err)
	}
	f.handedOver(t, task)
	gitRepo{t, f.worktree()}.commit("a fix", "b.go", "package a\n")
	answerOpen(t, task, "I fixed the brief.")
	f.driveTurns(t, task, watched(t, agenttest.EndsWith(limitOver)))
	if moves := movesOf(t, task); !slices.Equal(moves[len(moves)-2:], []string{moveAnswered, moveCommitted}) {
		t.Errorf("the task made the moves %q, want the last to be %s", moves, moveCommitted)
	}
}

// A commit made while a hand-over waited to hear the task's base owes a review once the
// hand-over refuses the evidence for it.
func TestACommitWhileAHandOverAskedForItsBaseIsReviewed(t *testing.T) {
	t.Parallel()
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.enter(t, task, worker.HandingOver{})
	f.asksItsBase(t, task, worker.HandingOver{})
	gitRepo{t, f.worktree()}.commit("a fix", "b.go", "package a\n")
	answerOpen(t, task, "Keep its base.")
	f.driveTurns(t, task, watched(t, agenttest.EndsWith(limitOver)))
	wantLastMoves(t, task, moveAnswered, moveRefusedEvidence, moveCommitted)
}

// A commit made once crew has decided to move the task on, before the move is on
// record, is new to the next step, and owes a review there.
func TestACommitMadeAsCrewMovesTheTaskIsReviewed(t *testing.T) {
	t.Parallel()
	f, task, wt := gatheringTask(t)
	add(t, task, Record{Payload: &SecurityFindings{Findings: []string{"a"}}}) // so the next move is SecurityOwed
	d := driver{Crew: f.Crew, task: task}
	place, err := d.current()
	if err != nil {
		t.Fatal(err)
	}
	other := f.another()
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	var once sync.Once
	f.fakes.onSleep = func(time.Duration) { // the move waits for the ledger lock
		once.Do(func() {
			wt.commit("a fix", "b.go", "package a\n")
			other.unlock()
		})
	}
	if _, err := d.advance(place); err != nil {
		t.Fatal(err)
	}
	f.driveTurns(t, task, takingTurns(t))
	wantLastMoves(t, task, moveSecurityOwed, moveCommitted, "Found")
}

// A commit made while the reviewers read isn't one they read, so it owes a review
// though they found nothing.
func TestACommitMadeDuringACleanReviewIsReviewed(t *testing.T) {
	t.Parallel()
	f, task, wt := gatheringTask(t)
	f.enter(t, task, worker.Reviewing{Review: 1})
	f.advanceOnce(t, task, takingTurns(t, func() string {
		wt.commit("a fix", "b.go", "package a\n")
		return claudeReports()
	}))
	f.driveTurns(t, task, takingTurns(t))
	wantLastMoves(t, task, "Clean", moveRefusedEvidence, moveCommitted)
}

// What a call committed before the user stopped its task owes a review once
// they release it.
func TestACommitIsReviewedAfterAStop(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.GatheringEvidence{})
	a := watched(t, agenttest.Exits(), agenttest.EndsWith(limitOver))
	f.leaveACall(t, task, a, func() { gitRepo{t, task.Worktree()}.commit("a fix", "b.go", "package a\n") })
	f.moves(t, task, moveStop, worker.Stop(worker.GatheringEvidence{}))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	f.moves(t, task, moveReleased, worker.GatheringEvidence{})
	f.driveTurns(t, task, a)
	wantMoves(t, task, moveStop, moveReleased, moveCommitted)
}

// A step refused, then stopped once a call has committed, carries on when it's
// released, though the commit has the step entered again: the refusal still
// counts, and the branch stays off its parent's new commit.
func TestAReleasedStepKeepsItsTriesAndItsBaseAfterACommit(t *testing.T) {
	t.Parallel()
	f, task := baseCheckedTask(t, true)
	f.enter(t, task, worker.GatheringEvidence{})
	refused := agenttest.GivesUp("")
	a := watched(t, refused, agenttest.Exits(), refused, refused)
	a.starting = func(agent.Spec) error {
		// The second call commits and is still running when the user stops the task.
		if len(a.started) == 1 {
			a.leavesNextCall(func() {
				gitRepo{t, f.worktree()}.commit("a fix", "b.go", "package a\n")
				parentMoves[0].move(t, f)
			})
		}
		return nil
	}
	f.driveUntilDead(task, a)
	f.stopAndRelease(t, task, a)
	f.driveTurns(t, task, a)

	if q := openQuestion(t, task); q == nil || q.Kind != QuestionRetryLimit || len(a.started) != 4 {
		t.Errorf("after %d calls crew asked %+v, want the retry limit's question after the third refusal", len(a.started), q)
	}
	if n := restacks(t, task); n != 0 {
		t.Errorf("crew rebased the branch %d times, want it left where the call had it", n)
	}
}
