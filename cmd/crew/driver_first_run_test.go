package main

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// exhaled is an exhaling call's return.
func exhaled(raised, taken int, kept string) string {
	return returning(worker.Exhaled{Raised: raised, Taken: taken, Kept: kept})
}

// returning is a call's return whose result is result.
func returning[R any](result R) string {
	b, err := json.Marshal(worker.Return[R]{Result: &result})
	if err != nil {
		panic(err)
	}
	return string(b)
}

// takingTurns is an agent whose calls each do one of turns, which does the
// call's work and gives its return. A call after them ends at a usage limit.
func takingTurns(t *testing.T, turns ...func() string) *watchedAgent {
	a := watched(t)
	a.starting = func(agent.Spec) error {
		if len(a.started) < len(turns) {
			a.Then(agenttest.Returns(turns[len(a.started)]()))
		} else {
			a.Then(agenttest.EndsWith(limitOver))
		}
		return nil
	}
	return a
}

// driveTurns drives the task until it waits, a call ends at a usage limit or
// it's in a step crew can't run yet, or at Reviewing. It gives back the calls a
// has started.
func (f testCrew) driveTurns(t *testing.T, task Task, a *watchedAgent) []agent.Spec {
	t.Helper()
	f.stopsAtReviewing()
	err := f.drive(task, a, stepPrompt)
	if err != nil && !strings.Contains(err.Error(), "'s step "+lastStep(t, task)+" yet") {
		t.Fatal(err)
	}
	return a.started
}

// movesOf are the moves the task's records say it made, but for the first,
// which put it in its first step.
func movesOf(t *testing.T, task Task) (moves []string) {
	t.Helper()
	for _, r := range recordsAfter(t, task, 0) {
		if s := r.Stepped(); s != nil {
			moves = append(moves, s.Move)
		}
	}
	return moves[1:]
}

// wantLastMoves checks the last moves the task made.
func wantLastMoves(t *testing.T, task Task, want ...string) {
	t.Helper()
	if moves := movesOf(t, task); !slices.Equal(moves[max(0, len(moves)-len(want)):], want) {
		t.Errorf("the task made the moves %q, want the last to be %q", moves, want)
	}
}

// endsOf are how step's calls ended, oldest first.
func endsOf(t *testing.T, task Task, step worker.Step) (ends []CallEnded) {
	t.Helper()
	records := recordsAfter(t, task, 0)
	calls := callsOfStep(records, step)
	for _, r := range records {
		if calls[r.ID] {
			end, _ := endOf(records, r.ID)
			ends = append(ends, *end.CallEnded())
		}
	}
	return ends
}

// commits makes one commit for each message, and gives them as a result names
// them.
func (g gitRepo) commits(msgs ...string) []worker.Commit {
	var made []worker.Commit
	for _, msg := range msgs {
		made = append(made, worker.Commit(g.commit(msg)))
	}
	return made
}

// An implementing call's return has to name the branch's head, say which commit
// pins the change's behaviour or why none does, and on a fix name a test commit
// before the fix. Each case gives the return, and the reasons to refuse it: none
// for one that holds.
func TestCheckImplemented(t *testing.T) {
	const noProof = "the task is a fix, and it doesn't name the commit whose test fails on the defect and the one that fixes it (proven)"
	notBefore := func(what string, commit worker.Commit, change string, at worker.Commit) string {
		return "its " + what + " commit, " + string(commit) + ", isn't one of the branch's own commits before " + change + ", " + string(at)
	}
	for name, c := range map[string]struct {
		kind Kind
		ret  func(wt gitRepo) (worker.Implemented, []string)
	}{
		"a head that isn't the branch's": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("change", "more")
			return worker.Implemented{Head: made[0], NoPin: "all new"},
				[]string{"it gives " + string(made[0]) + " as the branch's head, which is " + string(made[1])}
		}},
		"no word on a pin": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			return worker.Implemented{Head: wt.commits("change")[0], NoPin: " "},
				[]string{"it gives neither a commit that pins behaviour (pinned) nor why there's none (no_pin)"}
		}},
		"no word on what it's for": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			return worker.Implemented{Head: wt.commits("change")[0], NoPin: "all new", Purpose: " "},
				[]string{"it doesn't say what the change is for (purpose)"}
		}},
		"a pin, and why there's none": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("pin", "change")
			return worker.Implemented{Head: made[1], Pinned: &worker.Pinned{Commit: made[0], What: "paging"}, NoPin: "all new"},
				[]string{"it gives both a commit that pins behaviour (pinned) and why there's none (no_pin)"}
		}},
		"a pin with nothing after it, that says nothing": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			head := wt.commits("change", "pin")[1]
			return worker.Implemented{Head: head, Pinned: &worker.Pinned{Commit: head}},
				[]string{notBefore("pin", head, "the change", head), "it doesn't say what its pin commit pins"}
		}},
		"a pin of the base's": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			base := worker.Commit(wt.git("rev-parse", "origin/main"))
			head := wt.commits("change")[0]
			return worker.Implemented{Head: head, Pinned: &worker.Pinned{Commit: base, What: "paging"}},
				[]string{notBefore("pin", base, "the change", head)}
		}},
		"a fix with no proof": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			return worker.Implemented{Head: wt.commits("fix")[0], NoPin: "the failing test"}, []string{noProof}
		}},
		"a fix whose test came after it": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("fix", "test")
			return worker.Implemented{Head: made[1], NoPin: "the failing test", Proven: &worker.Proven{Test: made[1], Fix: made[0]}},
				[]string{notBefore("test", made[1], "its fix commit", made[0])}
		}},
		"a fix whose test is in the same commit": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			head := wt.commits("fix and test")[0]
			return worker.Implemented{Head: head, NoPin: "the failing test", Proven: &worker.Proven{Test: head, Fix: head}},
				[]string{notBefore("test", head, "its fix commit", head)}
		}},
		"a fix whose test is on a side the fix isn't built on": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			wt.git("checkout", "-q", "-b", "side")
			fix := wt.commits("fix")[0]
			wt.git("checkout", "-q", testBranch)
			test := wt.commits("test")[0]
			wt.git("merge", "-q", "--no-ff", "--no-edit", "side")
			return worker.Implemented{Head: worker.Commit(wt.git("rev-parse", "HEAD")), NoPin: "the failing test", Proven: &worker.Proven{Test: test, Fix: fix}},
				[]string{notBefore("test", test, "its fix commit", fix)}
		}},
		"a fix whose pin came after it": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("test", "fix", "pin", "more")
			return worker.Implemented{Head: made[3], Pinned: &worker.Pinned{Commit: made[2], What: "paging"}, Proven: &worker.Proven{Test: made[0], Fix: made[1]}},
				[]string{notBefore("pin", made[2], "the change", made[1])}
		}},
		"a change with a pin": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("pin", "change", "more")
			return worker.Implemented{Head: made[2], Pinned: &worker.Pinned{Commit: made[0], What: "paging"}}, nil
		}},
		"a change with no pin": {KindBuild, func(wt gitRepo) (worker.Implemented, []string) {
			return worker.Implemented{Head: wt.commits("change")[0], NoPin: "TestPages covers it"}, nil
		}},
		"a fix with no pin": {KindFix, func(wt gitRepo) (worker.Implemented, []string) {
			made := wt.commits("test", "fix")
			return worker.Implemented{Head: made[1], NoPin: "the failing test", Proven: &worker.Proven{Test: made[0], Fix: made[1]}}, nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, "kind: "+string(c.kind))
			wt := gitRepo{t, task.Worktree()}
			ret, whys := c.ret(wt)
			ret.Purpose = cmp.Or(ret.Purpose, "paging")
			ended := Record{Payload: &CallEnded{Head: wt.git("rev-parse", "HEAD")}}
			wantRefusal(t, checkImplemented(driver{Crew: f.Crew, task: task}, []Record{ended}, ret), whys...)
		})
	}
}

// On a stacked task, the parent's commits aren't the branch's own, even once
// the parent was rebased and origin no longer has them.
func TestCheckImplementedRefusesAParentsCommitAsThePin(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	wt := gitRepo{t, task.Worktree()}
	made := wt.commits("the parent's", "change")
	if err := task.Set("base_sha", string(made[0])); err != nil {
		t.Fatal(err)
	}
	ret := worker.Implemented{Purpose: "paging", Head: made[1], Pinned: &worker.Pinned{Commit: made[0], What: "paging"}}
	ended := Record{Payload: &CallEnded{Head: string(made[1])}}
	wantRefusal(t, checkImplemented(driver{Crew: f.Crew, task: task}, []Record{ended}, ret),
		"its pin commit, "+string(made[0])+", isn't one of the branch's own commits before the change, "+string(made[1]))
}

// wantRefusal checks that a step's check gave whys, a line each, and nothing
// when there are none.
func wantRefusal(t *testing.T, err error, whys ...string) {
	t.Helper()
	got := ""
	if err != nil {
		got = err.Error()
	}
	if want := strings.Join(whys, "\n"); got != want {
		t.Errorf("the check says %q, want %q", got, want)
	}
}

// From dispatch, the driver runs the implementing call, the exhale in the same
// session, crew's size check, then the observer, and the ledger keeps what each
// call returned: the pin, and the exhale's counts. An implementing return its
// check refuses (TestCheckImplemented has the reasons) is asked for again.
// Origin has none of the commits, and is out of reach.
func TestDriverRunsAFirstRunToItsObserver(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{}, "kind: fix")
	wt := gitRepo{t, task.Worktree()}
	cutOff(wt)
	implemented := worker.Implemented{Purpose: "paging", Summary: "Pages."}
	exhale := exhaled(3, 1, "Kept the helper; reverted two renames.")
	calls := f.driveTurns(t, task, takingTurns(t,
		func() string {
			made := wt.commits("pin", "test", "fix")
			implemented.Head, implemented.Pinned = made[2], &worker.Pinned{Commit: made[0], What: "paging's order"}
			unproven := returning(implemented)
			implemented.Proven = &worker.Proven{Test: made[1], Fix: made[2]}
			return unproven
		},
		func() string { return returning(implemented) },
		func() string { wt.commit("simplify"); return exhale }))

	if got, want := movesOf(t, task), []string{"Implemented", "Exhaled", "Under"}; !slices.Equal(got, want) {
		t.Fatalf("the task moved by %q, want %q", got, want)
	}
	for _, call := range calls[1:3] {
		if !call.Resume || call.Session != calls[0].Session {
			t.Errorf("a call ran in session %s (resumed: %t), want the first call's, %s", call.Session, call.Resume, calls[0].Session)
		}
	}
	implementing, exhaling := endsOf(t, task, worker.Implementing{}), endsOf(t, task, worker.Exhaling{})
	if len(implementing) != 2 || implementing[0].Outcome != callRefused || string(implementing[1].Result) != returning(implemented) {
		t.Errorf("implementing's calls ended %+v, want one refused, then one with the result %s", implementing, returning(implemented))
	}
	if len(exhaling) != 1 || string(exhaling[0].Result) != exhale {
		t.Errorf("exhaling's calls ended %+v, want one with the result %s", exhaling, exhale)
	}
	for i, step := range map[int]worker.Caller{0: worker.Implementing{}, 2: worker.Exhaling{}} {
		if calls[i].Prompt != f.stepPrompt(t, task, step) {
			t.Errorf("%s's call was asked %q, want its step's prompt", step.Name(), calls[i].Prompt)
		}
	}
}

// Between implementing and evidence, a task's pre_pr_review and its risk say
// which passes run. When the observer finds nothing, nobody is asked to act on
// it.
func TestDriverRunsThePassesATaskAsksFor(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		fields []string
		moves  []string
		calls  []string
	}{
		"off, below high risk": {[]string{"risk: medium", "pre_pr_review: no"}, []string{"Implemented", "Skipped", "Under", "Skipped", "Skipped"}, []string{"implementing", "gathering-evidence"}},
		"on, below high risk":  {[]string{"risk: medium", "pre_pr_review: yes"}, []string{"Implemented", "Exhaled", "Under", "Nothing", "Skipped"}, []string{"implementing", "exhaling", "observing", "gathering-evidence"}},
		"off, at high risk":    {[]string{"risk: high", "pre_pr_review: no"}, []string{"Implemented", "Exhaled", "Under", "Nothing", "Nothing"}, []string{"implementing", "exhaling", "observing", "security-reviewing", "gathering-evidence"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Implementing{}, c.fields...)
			f.driveTurns(t, task, passing(t, task))
			if got := movesOf(t, task); !slices.Equal(got, c.moves) {
				t.Errorf("the task moved by %q, want %q", got, c.moves)
			}
			if got := stepsCalled(t, task); !slices.Equal(got, c.calls) {
				t.Errorf("the calls were of %q, want %q", got, c.calls)
			}
		})
	}
}

// passing is an agent whose calls each find nothing wrong, up to a call to
// gather evidence, which ends at a usage limit.
func passing(t *testing.T, task Task) *watchedAgent {
	a := watched(t)
	a.starting = func(agent.Spec) error {
		switch lastStep(t, task) {
		case "implementing":
			a.Then(agenttest.Returns(returning(worker.Implemented{Purpose: "paging", Head: gitRepo{t, task.Worktree()}.commits("change")[0], NoPin: "all new"})))
		case "exhaling":
			a.Then(agenttest.Returns(exhaled(0, 0, "")))
		case "gathering-evidence":
			a.Then(agenttest.EndsWith(limitOver))
		default:
			a.Then(agenttest.Returns(foundNone))
		}
		return nil
	}
	return a
}

// stepsCalled are the steps the task's calls were made in, oldest first.
func stepsCalled(t *testing.T, task Task) (steps []string) {
	t.Helper()
	records := recordsAfter(t, task, 0)
	for _, r := range records {
		if r.Called() != nil {
			steps = append(steps, stepOf(records, r).Step)
		}
	}
	return steps
}

// A task raised to high before its PR opens goes back for the passes it skipped,
// wherever it had got to. One that ran them, has its PR open or has come to its
// hand-over only has its security review.
func TestARaiseToHighRunsThePassesATaskSkipped(t *testing.T) {
	t.Parallel()
	all := []string{"RiskRaised", "Exhaled", "Under", "Nothing", "Nothing"}
	for name, c := range map[string]struct {
		preReview string
		at        []worker.Step // the steps it comes to before the raise
		pr        string
		moves     []string
	}{
		"at the observer":                          {"no", []worker.Step{worker.Observing{}}, "", all},
		"at the security review":                   {"no", []worker.Step{worker.SecurityReviewing{}}, "", all},
		"at evidence":                              {"no", []worker.Step{worker.GatheringEvidence{}}, "", all},
		"about to open its PR":                     {"no", []worker.Step{worker.OpeningPR{}}, "", all},
		"at the security review, its passes run":   {"yes", []worker.Step{worker.SecurityReviewing{}}, "", []string{"Nothing"}},
		"at evidence, its passes run":              {"yes", []worker.Step{worker.GatheringEvidence{}}, "", []string{"SecurityOwed", "Nothing"}},
		"about to open its PR, its passes run":     {"yes", []worker.Step{worker.OpeningPR{}}, "", []string{"SecurityOwed", "Nothing"}},
		"at the security review, with a PR":        {"no", []worker.Step{worker.SecurityReviewing{}}, testPR, []string{"Nothing"}},
		"at evidence, with a PR":                   {"no", []worker.Step{worker.GatheringEvidence{}}, testPR, nil},
		"at evidence with no PR, once handed over": {"no", []worker.Step{worker.HandingOver{}, worker.GatheringEvidence{}}, "", []string{"SecurityOwed", "Nothing"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Implementing{}, "risk: medium", "pre_pr_review: "+c.preReview)
			f.driveTurns(t, task, passing(t, task))
			f.fakes.gh.PRs = []fakePR{prOpen()}
			for _, step := range c.at {
				f.enter(t, task, step)
			}
			f.set(t, task, "risk", "high", "pr", c.pr)
			before := len(movesOf(t, task))
			f.driveTurns(t, task, passing(t, task))
			if got := movesOf(t, task)[before:]; !slices.Equal(got, c.moves) || lastStep(t, task) != "gathering-evidence" {
				t.Errorf("the task moved by %q to %s, want %q to gathering-evidence", got, lastStep(t, task), c.moves)
			}
		})
	}
}

// An exhale's call starts on a branch that holds the base, even when the base
// moved while the implementing call ran.
func TestExhaleStartsOnABranchThatHoldsItsBase(t *testing.T) {
	t.Parallel()
	f, task := baseCheckedTask(t, false)
	f.enter(t, task, worker.Implementing{})
	wt := gitRepo{t, f.worktree()}
	var onto string
	holds := false
	f.driveTurns(t, task, takingTurns(t,
		func() string {
			onto, _ = parentMoves[0].move(t, f)
			return returning(worker.Implemented{Purpose: "paging", Head: wt.commits("change")[0], NoPin: "all new"})
		},
		func() string {
			holds = gitOK(wt.repo, "merge-base", "--is-ancestor", onto, "HEAD")
			return exhaled(0, 0, "")
		}))
	if !holds {
		t.Errorf("the exhale's call started on a branch without the base's head, %s", onto)
	}
}

// A base that moved into a conflict while the implementing call ran starts no
// exhale: a call to settle it is next. crew writes nothing to GitHub, and
// origin gets the implementing call's commits as they are.
func TestExhaleWaitsForAConflictToBeSettled(t *testing.T) {
	t.Parallel()
	f, task := baseCheckedTask(t, false)
	f.enter(t, task, worker.Implementing{})
	var wrote [][]string
	f.fakes.change(func() {
		f.fakes.onRun = func(ran []string) {
			if ran[0] == "gh" && !slices.Contains([]string{"list", "view"}, ran[2]) {
				wrote = append(wrote, ran)
			}
		}
	})
	var head worker.Commit
	calls := f.driveTurns(t, task, takingTurns(t, func() string {
		conflictingParent(t, f)
		head = gitRepo{t, f.worktree()}.commits("change")[0]
		return returning(worker.Implemented{Purpose: "paging", Head: head, NoPin: "all new"})
	}))
	if at := f.resolving(t, task); len(calls) != 2 || at.Then.Name() != "exhaling" {
		t.Errorf("the driver made %d calls, and settles a conflict for %s; want the implementing one and one to settle it for exhaling", len(calls), at.Then.Name())
	}
	if len(wrote) != 0 || f.originsBranch(t) != string(head) {
		t.Errorf("crew ran %q, and left origin's branch at %s; want nothing run, and %s", wrote, f.originsBranch(t), head)
	}
}

// A count of findings taken has to have a commit behind it, made by any call of
// the exhale. crew's own rebase before the exhale makes none.
func TestExhaleCountsAreHeldToItsCommits(t *testing.T) {
	t.Parallel()
	const kept = "Kept the helper; reverted a rename."
	const nothing = "it says it took 1 finding, but the exhale committed nothing"
	commit := func(wt gitRepo) { wt.commit("simplify", "simple.go", "package a // simpler\n") }
	nothingDone := func(gitRepo) {}
	type turn struct {
		does func(wt gitRepo)
		ret  string
	}
	for name, c := range map[string]struct {
		turns  []turn
		answer string   // to the question a turn asked, if one did
		whys   []string // why each call's return was refused, "" for one that wasn't
	}{
		"it took one and committed nothing": {
			turns: []turn{{nothingDone, exhaled(2, 1, kept)}, {nothingDone, exhaled(2, 0, kept)}},
			whys:  []string{nothing, ""},
		},
		"it committed, was refused for another reason and returned again": {
			turns: []turn{
				{func(wt gitRepo) { commit(wt); wt.write("left.txt", "") }, exhaled(2, 1, kept)},
				{func(wt gitRepo) { wt.git("rm", "-q", "-f", "left.txt") }, exhaled(2, 1, kept)}},
			whys: []string{"the worktree has uncommitted changes", ""},
		},
		"it committed, asked and returned after the answer": {
			turns:  []turn{{commit, asks}, {nothingDone, exhaled(2, 1, kept)}},
			answer: "Keep it.",
			whys:   []string{"", ""},
		},
		"it raised some, took none and committed nothing": {
			turns: []turn{{nothingDone, exhaled(2, 0, "Reverted both renames.")}},
			whys:  []string{""},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, false)
			parentGetsCommits(t, f)
			f.enter(t, implemented(t, task), worker.Exhaling{})
			var turns []func() string
			for _, turn := range c.turns {
				turns = append(turns, func() string { turn.does(gitRepo{t, f.worktree()}); return turn.ret })
			}
			a := takingTurns(t, turns...)
			f.driveTurns(t, task, a)
			if c.answer != "" {
				parentGetsCommits(t, f) // so the exhale's own commit is rebased before it returns
				answerOpen(t, task, c.answer)
				f.driveTurns(t, task, a)
			}
			if n := restacks(t, task); n == 0 {
				t.Fatal("crew rebased nothing before the exhale, so the case shows nothing")
			}
			var whys []string
			for _, end := range endsOf(t, task, worker.Exhaling{}) {
				whys = append(whys, end.Why)
			}
			if !slices.Equal(whys, c.whys) {
				t.Errorf("crew refused the exhale's returns for %q, want %q", whys, c.whys)
			}
			if moves := movesOf(t, task); !slices.Contains(moves, "Exhaled") {
				t.Errorf("the task moved by %q, want Exhaled among them", moves)
			}
		})
	}
}

// An exhale's counts have to agree with each other, say what became of the
// findings, and have a commit behind any it took. Each case gives the branch's
// heads as each of the exhale's calls started and ended.
func TestCheckExhaled(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	made := gitRepo{t, task.Worktree()}.commits("change", "simplify")
	change, simplify := string(made[0]), string(made[1])
	gone := strings.Repeat("a", 40)
	const nothing = "it says it took 1 finding, but the exhale committed nothing"
	for name, c := range map[string]struct {
		calls [][2]string
		ret   worker.Exhaled
		whys  []string
	}{
		"more taken than raised": {[][2]string{{change, simplify}}, worker.Exhaled{Raised: 1, Taken: 2, Kept: "Kept both."},
			[]string{"it says it took 2 findings, but raised only 1"}},
		"nothing on what it kept": {[][2]string{{change, change}}, worker.Exhaled{Raised: 1, Kept: " "},
			[]string{"it says it raised 1 finding, but not what it kept and what it reverted (kept)"}},
		"one taken, and a commit dropped": {[][2]string{{simplify, change}}, worker.Exhaled{Raised: 1, Taken: 1, Kept: "Kept it."},
			[]string{nothing}},
		"one taken, in an earlier call's commit this clone lacks": {[][2]string{{change, gone}, {simplify, simplify}},
			worker.Exhaled{Raised: 1, Taken: 1, Kept: "Kept it."}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			records := []Record{{ID: "step", Payload: &Stepped{Step: worker.Exhaling{}.Name()}}}
			for i, heads := range c.calls {
				id := "c" + strconv.Itoa(i)
				records = append(records, Record{ID: id, Payload: &Called{Step: "step", Head: heads[0]}}, Record{Payload: &CallEnded{Call: id, Head: heads[1]}})
			}
			wantRefusal(t, checkExhaled(driver{Crew: f.Crew, task: task}, records, c.ret), c.whys...)
		})
	}
}
