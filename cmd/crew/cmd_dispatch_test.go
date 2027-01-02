package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// readyTask is a ready task that starts a branch of its own from main.
func (f testCrew) readyTask(t *testing.T, fields ...string) Task {
	t.Helper()
	return reportTask(t, f.Crew, "p", testTask, false, append([]string{"project: p", "status: ready", "base: main", "branch: agent/new"}, fields...)...)
}

// wantNotBegun checks that a dispatch left the task with no step on record.
func wantNotBegun(t *testing.T, task Task) {
	t.Helper()
	if task.stepStatus().driven {
		t.Errorf("dispatch put %s on its first step, want it left off", task.ID())
	}
}

// Before crew migrate, crew can't record that a task is working, so dispatch
// refuses before it makes a worktree.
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
	if _, err := os.Stat(f.worktree()); err == nil {
		t.Error("dispatch made the task's worktree")
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("dispatch changed the task file to\n%s\nfrom\n%s", after, before)
	}
}

// A wt that never answers is stopped at its limit, with its hooks, and dispatch
// fails as when wt does: it leaves the task ready.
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

// parentMerges is stackedOnTask's parent merged into main, and its branch gone from origin.
func (f testCrew) parentMerges(t *testing.T) {
	t.Helper()
	f.pushFromElsewhere(t, "main", "merged.go", "package a\n")
	parent, err := f.resolveTask(testTask)
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.changeStatus(&StatusChanged{To: Merged, Commit: f.tipOf(t, "main")}, "crew sync"); err != nil {
		t.Fatal(err)
	}
	f.deleteBranch(t)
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
				task := stackedOnTask(t, f, status)

				err := cmdDispatch(f.Crew, args)
				var held *exitError
				want := "002-child is stacked on 001-task, which is '" + string(status) + "' and hasn't handed over yet; leaving 002-child ready"
				if !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
					t.Errorf("dispatch = %v, want it held back: %s", err, want)
				}
				wantNotBegun(t, task)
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
			child := stackedOnTask(t, f, history...)
			recordSteps(t)
			crewPrints(t, f.Crew, "dispatch", "002-child")
			if st := child.Status(); st != Working {
				t.Errorf("the task is '%s' after its dispatch, want %s", st, Working)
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
func dependingOnTask(t *testing.T, f testCrew) (child Task) {
	t.Helper()
	child = stackedOnTask(t, f, PROpen)
	for key, value := range map[string]string{"base": "main", "depends_on": "001-task"} {
		if err := child.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	return child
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

// With origin out of reach, a stacked task starts from its parent's branch as crew last
// fetched it.
func TestDispatchStartsAStackedTaskWhileOriginIsOutOfReach(t *testing.T) {
	f := newTestCrew(t, "git")
	child := stackedOnTask(t, f, PROpen)
	recordSteps(t)
	cutOff(gitRepo{t, f.repo})

	if err := cmdDispatch(f.Crew, []string{"002-child"}); err != nil {
		t.Fatal(err)
	}
	if got, want := (gitRepo{t, child.Worktree()}).git("rev-parse", "HEAD"), f.originsBranch(t); got != want {
		t.Errorf("the child's branch starts at %s, want its parent's, %s", got, want)
	}
}

// With origin out of reach, a task that needs a merged one starts only from a base that
// holds the merge, as crew last fetched it. It waits otherwise, and changes nothing, so
// that the next dispatch sees what this one saw.
func TestDispatchWaitsForAMergeItsBaseLacks(t *testing.T) {
	needs := map[string]func(t *testing.T, f testCrew) (child Task){
		"depends on it": dependingOnTask,
		"stacked on it": func(t *testing.T, f testCrew) Task { return stackedOnTask(t, f, PROpen) },
	}
	for name, c := range map[string]struct{ fetched, recorded, waits bool }{
		"fetched before the merge":  {recorded: true, waits: true},
		"fetched since the merge":   {fetched: true, recorded: true},
		"no merge commit on record": {fetched: true, waits: true},
	} {
		for how, begin := range needs {
			t.Run(how+", "+name, func(t *testing.T) {
				f := newTestCrew(t, "git")
				child := begin(t, f)
				f.pushFromElsewhere(t, "main", "merged.go", "package a\n")
				merge := &StatusChanged{To: Merged}
				if c.recorded {
					merge.Commit = f.tipOf(t, "main")
				}
				needed, err := f.resolveTask(testTask)
				if err != nil {
					t.Fatal(err)
				}
				if err := needed.changeStatus(merge, "crew sync"); err != nil {
					t.Fatal(err)
				}
				if c.fetched {
					gitRepo{t, f.repo}.git("fetch", "-q", "origin")
				}
				cutOff(gitRepo{t, f.repo})
				before := contents(t, child.Doc)

				recordSteps(t)
				err = cmdDispatch(f.Crew, []string{"002-child"})
				f.unlock()
				if !c.waits {
					if err != nil {
						t.Fatalf("dispatch = %v, want the task started", err)
					}
					if got, want := child.Get("base_sha"), f.tipOf(t, "main"); got != want {
						t.Errorf("the task starts at %s, want the merge, %s", got, want)
					}
					return
				}
				var held *exitError
				want := "002-child needs 001-task, whose merge isn't on origin/main as crew last fetched it, and crew couldn't fetch it now; leaving 002-child ready"
				if !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
					t.Errorf("dispatch = %v, want it held back: %s", err, want)
				}
				if after := contents(t, child.Doc); after != before {
					t.Errorf("dispatch changed the task file to\n%s\nfrom\n%s", after, before)
				}
			})
		}
	}
}

// A dispatch that fails while it sets the worktree up has moved the task off its merged
// parent already. After its cleanup, the next one starts the task on the base.
func TestDispatchStartsOnTheBaseAfterASetupThatFailed(t *testing.T) {
	f := newTestCrew(t, "git")
	child := stackedOnTask(t, f, PROpen)
	f.parentMerges(t)
	f.setting(t, "WORKTREE_COPY=local.env")
	unreadable := filepath.Join(f.repo, "local.env")
	if err := os.WriteFile(unreadable, []byte("A=1\n"), 0); err != nil {
		t.Fatal(err)
	}

	recordSteps(t)
	err := cmdDispatch(f.Crew, []string{"002-child"})
	f.unlock()
	if want := "couldn't copy local.env"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Fatalf("dispatch = %v, want it to start %q", err, want)
	}
	if err := os.Remove(unreadable); err != nil {
		t.Fatal(err)
	}
	err = cmdCleanup(f.Crew, []string{"002-child", "--force"})
	f.unlock()
	if err != nil {
		t.Fatal(err)
	}
	err = cmdDispatch(f.Crew, []string{"002-child"})
	f.unlock()
	if err != nil {
		t.Fatalf("dispatch after the cleanup = %v, want the task started", err)
	}
	if base, start, want := child.Base(), child.Get("base_sha"), f.tipOf(t, "main"); base != "main" || start != want {
		t.Errorf("the task starts from %s at %s, want main at %s", base, start, want)
	}
}

// A task whose branch is here starts from where it is, though its base is the branch of a
// parent whose merge can never reach it, since GitHub deleted that branch.
func TestDispatchStartsATaskWhoseBranchIsHereOnceItsParentsIsGone(t *testing.T) {
	f := newTestCrew(t, "git")
	child := stackedOnTask(t, f, PROpen)
	gitRepo{t, f.repo}.git("branch", "agent/child", "origin/"+testBranch)
	f.parentMerges(t)
	recordSteps(t)
	crewPrints(t, f.Crew, "dispatch", "002-child")
	if st := child.Status(); st != Working {
		t.Errorf("the task is '%s' after its dispatch, want %s", st, Working)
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
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: ready", "base: main", "branch: "+testBranch, "go_ahead: q/001-checkout pr-open")
	if err := os.Remove(ledgerFormatPath(other.projectDir())); err != nil {
		t.Fatal(err)
	}
	err := cmdDispatch(f.Crew, []string{testTask, "--tick"})
	var held *exitError
	if want := "can't tell whether its go-ahead (q/001-checkout pr-open) is met: q's ledger isn't migrated to this crew's records yet: run crew migrate; leaving 001-task ready"; !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("dispatch --tick = %v, want it held back: %q", err, want)
	}
	wantNotBegun(t, task)
}

// A forced dispatch starts nothing beside the task's background session while
// that is in the middle of a turn.
func TestAForcedDispatchStartsNothingBesideASessionMidTurn(t *testing.T) {
	f := newTestCrew(t, "git")
	f.listsOldSession("working", true)
	task := f.task(t, oldSession)

	refuses(t, f, task, "job w1 is still running, so crew sent it nothing: a fresh session started now would work beside it. Stop it in claude agents, then try again",
		"dispatch", testTask, "--force")
	f.sessionsLeftAlone(t)
	if st := task.Status(); st != Working {
		t.Errorf("the task is '%s' now, want it as it was", st)
	}
}

// A clean restack works in the task's worktree without the ledger lock, so while one is
// open no dispatch starts work there, even with --force.
func TestDispatchStartsNothingWhileARestackIsOpen(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	restackOpen(t, task)

	refuses(t, f, task, "crew is making 001-task's restack, or was stopped in it, so it started nothing; try again once the restack is through: 'crew restack 001-task --finish' finishes one crew was stopped in",
		"dispatch", testTask, "--force")
}

// The default project's task would win a bare ID, so the command names this one by path.
func TestTheCommandThatFinishesARestackNamesItsOwnProjectsTask(t *testing.T) {
	f := newTestCrew(t, "git")
	reportTask(t, f.Crew, "p", testTask, false, "project: p")
	theirs := reportTask(t, f.Crew, "q", testTask, false, "project: q")
	restackOpen(t, theirs)
	t.Setenv("CREW_PROJECT", "p")
	if err, want := f.refuseWhileRestacking(theirs), "'crew restack '"+theirs.Path+"' --finish' finishes"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the refusal is %v, want %q in it", err, want)
	}
}

// restackOpen records a clean restack of task as started, and not as ended.
func restackOpen(t *testing.T, task Task) {
	t.Helper()
	add(t, task, Record{By: byCrewDrive, Payload: &Restack{Reason: "parent moved", Branch: testBranch, From: "a", Base: "main", Cut: "b", Onto: "c", NewBase: "main"}})
}

// A dispatch puts the task on its kind's first step, which gives its status, and
// starts its driver, which starts the call. Dispatch starts no session itself.
func TestDispatchPutsATaskOnItsFirstStepAndStartsItsDriver(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.readyTask(t, "kind: spike", "go_ahead: 002-other merged")
	drivers := recordSteps(t)
	crewPrints(t, f.Crew, "dispatch", testTask, "--force")

	waitUntil(t, "the driver ran", func() bool { return len(drivers()) > 0 })
	if got, want := drivers(), []string{"drive " + task.Path}; !slices.Equal(got, want) {
		t.Errorf("dispatch started the drivers %q, want %q", got, want)
	}
	f.sessionsLeftAlone(t)
	records := recordsAfter(t, task, 0)
	if len(records) != 1 || records[0].Stepped() == nil {
		t.Fatalf("dispatch recorded %+v, want one step", records)
	}
	main := gitOut(t, f.repo, "rev-parse", "main")
	if r, want := records[0], (Stepped{Step: "trying", Move: "dispatch", Head: main}); r.By != "crew dispatch" || r.Stepped().Step != want.Step || r.Stepped().Move != want.Move || r.Stepped().Head != want.Head {
		t.Errorf("dispatch recorded %+v by %s, want %+v by crew dispatch", *r.Stepped(), r.By, want)
	}
	for key, want := range map[string]string{"worktree": f.worktree(), "base_sha": main, "go_ahead": ""} {
		if got := task.Get(key); got != want {
			t.Errorf("the task has %s %q, want %q", key, got, want)
		}
	}
	if st := task.Status(); st != Working {
		t.Errorf("the task is '%s', want %s", st, Working)
	}
	if out := gitOut(t, f.Home, "status", "--porcelain", "projects"); out != "" {
		t.Errorf("dispatch left the ledger uncommitted:\n%s", out)
	}
}

// crew tick dispatches one task after another. MAX_WORKERS counts the calls running
// in every project, so a dispatch waits for its driver's first call to be on record,
// and the next one, in another project, waits for a slot.
func TestTheNextDispatchCountsTheCallOfTheOneBefore(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.readyTask(t)
	writeFile(t, f.Crew, "REPO="+f.repo+"\nMAX_WORKERS=1\n", "projects", "q", "project.env")
	next := reportTask(t, f.Crew, "q", "002-next", false, "project: q", "status: ready", "base: main", "branch: agent/next")
	f.commitLedger("two ready tasks")
	recordSteps(t)
	over := f.path("over")
	stepDoes(t, "until [ -e "+over+" ]; do "+sleepPath+" 0.05; done") // the driver, until the test ends
	defer writeFile(t, f.Crew, "", "over")

	var firstCall sync.Once // it starts only once dispatch waits for it
	f.fakes.onSleep = func(time.Duration) {
		firstCall.Do(func() {
			f.holdDriverLock(t, task)
			f.startCall(t, task, "s", time.Now())
		})
	}
	if err := cmdDispatch(f.Crew, []string{testTask}); err != nil {
		t.Fatal(err)
	}

	err := cmdDispatch(f.Crew, []string{"002-next"})
	var held *exitError
	if want := "1 workers already running (MAX_WORKERS=1); leaving 002-next ready"; !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("the next dispatch = %v, want it held back: %s", err, want)
	}
	wantNotBegun(t, next)
}

// Dispatch doesn't wait for the call of a driver that has exited, and says when it
// gives up on one that takes too long.
func TestDispatchGivesUpOnAFirstCallThatDoesntStart(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	gone := make(chan struct{})
	close(gone)
	f.waitForFirstCall(task, gone, time.Minute)
	if len(f.warnings) != 0 {
		t.Errorf("once the driver has exited, dispatch warns %q, want nothing", f.warnings)
	}
	f.fakes.onSleep = time.Sleep
	f.waitForFirstCall(task, nil, time.Second)
	if want := []string{"001-task's first call hasn't started after 1 second, so MAX_WORKERS doesn't count it yet"}; !slices.Equal(f.warnings, want) {
		t.Errorf("when the call is late, dispatch warns %q, want %q", f.warnings, want)
	}
}

// With --force too, dispatch changes nothing about a task that has a step on record.
func TestDispatchRefusesATaskThatHasBegun(t *testing.T) {
	ended := func(as Status, last worker.Step) makesTask {
		return func(t *testing.T) (testCrew, Task) {
			f, task := withUser(t)
			end(t, task, as)
			if last != nil {
				f.enter(t, task, last)
			}
			return f, task
		}
	}
	for name, tc := range map[string]struct {
		task makesTask
		want string
	}{
		"at work":         {withALeftCall, "001-task has begun already, and is 'working': its driver takes it on, and crew tick starts one when none runs"},
		"waiting on you":  {withAQuestion, "001-task has begun already, and is 'needs-input': 'crew show 001-task' says what it waits for"},
		"with the user":   {withUser, "001-task has begun already, and is 'pr-open': it waits for your review, and comments on its PR send it back"},
		"with its reader": {atStep(worker.WithReader{}), "001-task has begun already, and is 'reported': 'crew dismiss 001-task' marks it done"},
		"merged":          {ended(Merged, worker.Delivered{}), "001-task is merged, and that's final: open another task for more work on it, with crew new"},
		"abandoned":       {ended(Abandoned, nil), "001-task was 'pr-open' when it was abandoned, so that's the only status crew set can take it back to"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := tc.task(t)
			refuses(t, f, task, tc.want, "dispatch", testTask, "--force")
			f.sessionsLeftAlone(t)
		})
	}
}

// Its driver would take the task as over at once.
func TestAForcedDispatchRefusesATaskThatEndedBeforeItHadAStep(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.readyTask(t)
	end(t, task, Merged)
	f.commitLedger("the task is over")
	refuses(t, f, task, "001-task is merged; run 'crew set 001-task status ready' first", "dispatch", testTask, "--force")
}

func TestDispatchHoldsATaskBackWhileItsProjectIsAtAUsageLimit(t *testing.T) {
	f := newTestCrew(t, "git")
	f.holdAtALimit(t)
	task := f.readyTask(t)

	err := cmdDispatch(f.Crew, []string{testTask})
	var held *exitError
	want := "p is held for a usage limit with no lift time; 'crew resume --project p' lets its calls start; leaving 001-task ready"
	if !errors.As(err, &held) || held.code != exitNotYet || held.msg != want {
		t.Errorf("dispatch = %v, want it held back: %s", err, want)
	}
	wantNotBegun(t, task)
	if _, err := os.Stat(f.worktree()); err == nil {
		t.Error("dispatch made the task's worktree")
	}
}

// Its checkout may not have finished, so dispatch waits for crew cleanup to remove it.
func TestDispatchRefusesAWorktreeThatAStoppedDispatchLeft(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.readyTask(t)
	runIn(t, f.repo, "git", "worktree", "add", "-q", "-b", task.Branch(), f.worktree(), "main")

	if _, err := runCrew(t, f.Crew, "dispatch", testTask); err == nil {
		t.Error("dispatch took the worktree that was left")
	}
	wantNotBegun(t, task)
	crewPrints(t, f.Crew, "cleanup", testTask, "--force")
	recordSteps(t)
	crewPrints(t, f.Crew, "dispatch", testTask)
	if st := task.Status(); st != Working {
		t.Errorf("the task is '%s' after its next dispatch, want %s", st, Working)
	}
}

// A dispatch stopped before the first step was on record may have recorded the
// worktree and not where the branch starts.
func TestDispatchFindsWhereABranchThatWasHereAlreadyStarts(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.readyTask(t, "worktree: "+f.worktree())
	runIn(t, f.repo, "git", "worktree", "add", "-q", "-b", task.Branch(), f.worktree(), "main")
	recordSteps(t)
	crewPrints(t, f.Crew, "dispatch", testTask)
	if got, want := task.Get("base_sha"), gitOut(t, f.repo, "rev-parse", "main"); got != want {
		t.Errorf("base_sha is %q, want main's commit %s", got, want)
	}
}

func TestDispatchLeavesATaskReadyWhenItCantCommitItsFirstStep(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.readyTask(t)
	gitHook(t, f.Home, "pre-commit", "exit 1")

	_, err := runCrew(t, f.Crew, "dispatch", testTask)
	if want := "not dispatching 001-task, since crew can't record its first step: "; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("dispatch = %v, want it to begin %q", err, want)
	}
	wantNotBegun(t, task)
	if st := task.Status(); st != Ready {
		t.Errorf("the task is '%s', want it left ready", st)
	}
}
