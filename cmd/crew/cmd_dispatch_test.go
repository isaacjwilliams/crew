package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Before crew migrate, crew can't record that a task is working, so dispatch
// refuses before it makes a worktree or starts a worker.
func TestDispatchRefusesAChangeItCantRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: ready", "base: main", "branch: "+testBranch)
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)

	err := cmdDispatch(f.Crew, []string{testTask})
	if want := "not dispatching 001-task, since crew can't record that it's working: p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("dispatch before crew migrate = %v, want %q", err, want)
	}
	if launches := len(f.fakes.claude.Launches); launches != 0 {
		t.Errorf("dispatch started %d worker(s), want none", launches)
	}
	if _, err := os.Stat(f.worktree()); err == nil {
		t.Error("dispatch made the task's worktree")
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("dispatch changed the task file to\n%s\nfrom\n%s", after, before)
	}
}

// A wt that never answers is stopped at its limit, with its hooks, and dispatch
// fails as when wt does: it starts no worker.
func TestDispatchStopsAWorktrunkThatNeverAnswers(t *testing.T) {
	f := newTestCrew(t, "worktrunk")
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: ready", "base: main", "branch: "+testBranch)
	shorten(t, &wtLimit, 50*time.Millisecond)
	f.fakes.hang("wt", "switch")

	said := watchTerminal(t)
	began := time.Now()
	err := cmdDispatch(f.Crew, []string{testTask})
	finishedNear(t, time.Since(began), wtLimit)
	out := said()
	t.Logf("dispatch said:\n%s%v", out, err)
	if err == nil || !strings.HasPrefix(err.Error(), "wt couldn't create the worktree") {
		t.Errorf("dispatch = %v, want it to say wt couldn't create the worktree", err)
	}
	if want := "crew: stopped 'wt switch --no-cd --format json"; !strings.Contains(out, want) {
		t.Errorf("dispatch said\n%s\nwant it to say %q", out, want)
	}
	if launches := len(f.fakes.claude.Launches); launches != 0 {
		t.Errorf("dispatch started %d worker(s), want none", launches)
	}
	if task.Status() != Ready {
		t.Errorf("the task is %s, want it left ready", task.Status())
	}
}

func TestDispatchHoldsATaskBackUntilItsDependencyInAnotherProjectMerges(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	other := reportTask(t, f.Crew, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, f.Crew, "p", "010-waiting", false, "status: ready", "depends_on: q/1")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	err = f.dispatchChecks(p, waiting, byHand)
	var held *exitError
	if want := "010-waiting depends on q/001-checkout, which is 'working' (must be merged or done)"; !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("while q's task is working: %v, want it held back: %s", err, want)
	}
	if err := other.SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
	if err := f.dispatchChecks(p, waiting, byHand); err != nil {
		t.Errorf("once q's task merged: %v, want it dispatched", err)
	}
}

// stackedOnTask writes a parent, testCrew's task, and a ready child stacked on
// it, 002-child, in a goal that's running. The parent's branch is on origin from
// the start, and the parent has been through each status given, in turn.
func stackedOnTask(t *testing.T, f testCrew, history ...Status) (child Task) {
	t.Helper()
	writeFile(t, f.Crew, "---\nid: 001-g\nstatus: running\n---\n# g\n\n## Log\n", "projects", "p", "goals", "001-g.md")
	parent := f.task(t)
	for _, s := range history {
		if err := parent.SetStatus(s, "test"); err != nil {
			t.Fatal(err)
		}
	}
	return reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: ready", "goal: 001-g", "base: "+testBranch, "branch: agent/child")
}

// firstRunStatuses are where a parent that hasn't handed over can be.
var firstRunStatuses = []Status{Working, NeedsInput}

// parentsHandedOver are the histories of a parent that has finished its first
// run, by where it is now.
var parentsHandedOver = map[string][]Status{
	"waiting for review":      {PROpen},
	"back at work on a round": {PROpen, AddressingFeedback},
}

// With --force too: it skips only the check that the task is ready.
func TestDispatchHoldsAStackedTaskBackUntilItsParentHandsOver(t *testing.T) {
	for _, status := range firstRunStatuses {
		for _, args := range [][]string{{"002-child"}, {"002-child", "--force"}} {
			t.Run(string(status)+" "+strings.Join(args[1:], ""), func(t *testing.T) {
				f := newTestCrew(t, "git")
				stackedOnTask(t, f, status)

				err := cmdDispatch(f.Crew, args)
				var held *exitError
				want := "002-child is stacked on 001-task, which is '" + string(status) + "' and hasn't handed over yet; leaving 002-child ready"
				if !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
					t.Errorf("dispatch = %v, want it held back: %s", err, want)
				}
				if launches := len(f.fakes.claude.Launches); launches != 0 {
					t.Errorf("dispatch started %d worker(s), want none", launches)
				}
				if _, err := os.Stat(filepath.Join(f.work, "p", "002-child")); err == nil {
					t.Error("dispatch made the task's worktree")
				}
			})
		}
	}
}

func TestDispatchStacksATaskOnAParentThatHasHandedOver(t *testing.T) {
	for name, history := range parentsHandedOver {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			stackedOnTask(t, f, history...)
			if err := cmdDispatch(f.Crew, []string{"002-child"}); err != nil {
				t.Fatal(err)
			}
			if launches := len(f.fakes.claude.Launches); launches != 1 {
				t.Errorf("dispatch started %d worker(s), want 1", launches)
			}
		})
	}
}

// A task further down a task's stack than its parent needs only to have handed
// over too: the task's branch starts with its work.
func TestDispatchNeedsOnlyTheHandOverOfATaskFurtherDownItsStack(t *testing.T) {
	f := newTestCrew(t, "git")
	mid := stackedOnTask(t, f, PROpen)
	for _, s := range []Status{Working, PROpen} {
		if err := mid.SetStatus(s, "test"); err != nil {
			t.Fatal(err)
		}
	}
	top := reportTask(t, f.Crew, "p", "003-top", false, "project: p", "status: ready", "goal: 001-g", "base: agent/child", "branch: agent/top", "depends_on: 002-child 001-task")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.dispatchChecks(p, top, byHand); err != nil {
		t.Errorf("with 001-task and 002-child handed over: %v, want it dispatched", err)
	}
}

// dependingOnTask is stackedOnTask's pair, with the child only depending on the
// parent, which has handed over.
func dependingOnTask(t *testing.T, f testCrew) {
	t.Helper()
	child := stackedOnTask(t, f, PROpen)
	for key, value := range map[string]string{"base": "main", "depends_on": "001-task"} {
		if err := child.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDispatchHoldsADependentTaskBackThoughItsDependencyHasHandedOver(t *testing.T) {
	f := newTestCrew(t, "git")
	dependingOnTask(t, f)

	err := cmdDispatch(f.Crew, []string{"002-child"})
	var held *exitError
	want := "002-child depends on 001-task, which is 'pr-open' (must be merged or done)"
	if !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("dispatch = %v, want it held back: %s", err, want)
	}
}

func TestATaskThatDependsOnASpikeWaitsForItsDelivery(t *testing.T) {
	eachSpike(t, func(t *testing.T, f testCrew, _ Goal, _ Task, delivered bool) {
		waiting := taskOnMain(t, f.Crew, "002-waiting", Ready, "depends_on: "+testTask)
		deps, err := f.pendingDeps(f.branches("p"), waiting)
		if err != nil {
			t.Fatal(err)
		}
		if released := len(deps) == 0; released != delivered {
			t.Errorf("it can be dispatched: %v, want %v", released, delivered)
		}
	})
}

// GitHub deletes a merged PR's branch, which crew may not have synced yet.
func TestDispatchHoldsBackAStackedTaskWhoseParentsBranchItCantFetch(t *testing.T) {
	f := newTestCrew(t, "git")
	stackedOnTask(t, f, PROpen)
	runIn(t, f.repo, "git", "push", "-q", "origin", ":"+testBranch)

	err := cmdDispatch(f.Crew, []string{"002-child"})
	var held *exitError
	want := "002-child is stacked on 001-task, whose branch " + testBranch + " crew couldn't fetch from origin; if that task's PR has merged, run 'crew sync' and dispatch 002-child again"
	if !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("dispatch = %v, want it held back: %s", err, want)
	}
}

func TestDispatchRefusesADependencyInAnotherProjectThatMatchesNoTask(t *testing.T) {
	for _, tc := range []struct{ dep, want string }{
		{"q/9", "010-waiting depends on 'q/9', which doesn't match exactly one task in q"},
		{"nowhere/1", "010-waiting depends on 'nowhere/1', which doesn't match exactly one task in p"},
	} {
		t.Run(tc.dep, func(t *testing.T) {
			f := newTestCrew(t, "git")
			writeFile(t, f.Crew, "", "projects", "q", "project.env")
			reportTask(t, f.Crew, "q", "001-checkout", false, "status: merged")
			waiting := reportTask(t, f.Crew, "p", "010-waiting", false, "status: ready", "depends_on: "+tc.dep)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			err = f.dispatchChecks(p, waiting, byHand)
			var refused *exitError
			if !errors.As(err, &refused) || refused.code != 1 || refused.msg != tc.want {
				t.Errorf("got %v, want it refused: %s", err, tc.want)
			}
		})
	}
}

// Until q runs crew migrate, dispatch --tick can't tell whether a go-ahead on
// q's task is met, so it holds the task back, saying why, rather than take the
// go-ahead as unmet or as met.
func TestDispatchByTickHoldsBackAGoAheadItCantRead(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	other := reportTask(t, f.Crew, "q", "001-checkout", false, "status: pr-open")
	reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: ready", "base: main", "branch: "+testBranch, "go_ahead: q/001-checkout pr-open")
	if err := os.Remove(ledgerFormatPath(other.projectDir())); err != nil {
		t.Fatal(err)
	}
	err := cmdDispatch(f.Crew, []string{testTask, "--tick"})
	var held *exitError
	if want := "can't tell whether its go-ahead (q/001-checkout pr-open) is met: q's ledger isn't migrated to this crew's records yet: run crew migrate; leaving 001-task ready"; !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("dispatch --tick = %v, want it held back: %q", err, want)
	}
	if launches := len(f.fakes.claude.Launches); launches != 0 {
		t.Errorf("dispatch started %d worker(s), want none", launches)
	}
}

// When claude agents can't list the sessions, dispatch can't count the workers
// running against MAX_WORKERS, so it leaves the task ready, saying why, before
// it makes a worktree or starts a worker.
func TestDispatchHoldsATaskBackWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: ready", "base: main", "branch: "+testBranch)
			b.breaks(f.fakes)
			before := contents(t, task.Doc)

			err := cmdDispatch(f.Crew, []string{testTask})
			var held *exitError
			if want := "can't count the workers running, so leaving 001-task ready: " + b.says; !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
				t.Errorf("dispatch = %v, want it held back: %q", err, want)
			}
			f.sessionsLeftAlone(t)
			if _, err := os.Stat(f.worktree()); err == nil {
				t.Error("dispatch made the task's worktree")
			}
			if after := contents(t, task.Doc); after != before {
				t.Errorf("dispatch changed the task file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// A forced dispatch starts nothing beside the task's background session while
// that is in the middle of a turn.
func TestAForcedDispatchStartsNothingBesideASessionMidTurn(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("working", true)
	task := f.task(t)

	refuses(t, f, task, "job w1 is still running, so crew sent it nothing: a fresh session started now would work beside it. Stop it in claude agents, then try again",
		"dispatch", testTask, "--force")
	f.sessionsLeftAlone(t)
	if st := task.Status(); st != Working {
		t.Errorf("the task is '%s' now, want it as it was", st)
	}
}
