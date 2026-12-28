package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// restackRefusals are the tasks crew restack does nothing for, with what it says and
// exits with.
var restackRefusals = map[string]struct {
	ready func(t *testing.T, f testCrew, task Task) // from a task with the user, on its parent
	says  string
	exits int
}{
	"it's merged": {func(t *testing.T, f testCrew, task Task) {
		if err := task.SetStatus(Merged, "crew sync"); err != nil {
			t.Fatal(err)
		}
	}, "001-task is merged; not restacking it", 1},
	"it's on its parent's latest commit": {func(*testing.T, testCrew, Task) {},
		"001-task already sits on 000-parent's latest commit; nothing to restack", 0},
	"it isn't stacked, and its PR targets its base": {func(t *testing.T, f testCrew, task Task) {
		f.set(t, task, "base", "main")
		f.prTargets(t, task, "main")
	}, "001-task has nothing to restack: it isn't stacked (its base 'main' isn't another task's branch), and no open PR of its targets another branch", 1},
	"its worker is answering comments": {func(t *testing.T, f testCrew, task Task) {
		parentGetsCommits(t, f)
		f.enter(t, task, worker.Answering{})
	}, "001-task is addressing-feedback; a restack waits until it's pr-open", exitNotYet},
	"the project is paused": {func(t *testing.T, f testCrew, _ Task) {
		parentGetsCommits(t, f)
		pause(t, f, "p")
	}, "p is paused; 'crew resume --project p' lets its work go on", exitNotYet},
	"its parent needs a restack of its own": {func(t *testing.T, f testCrew, _ Task) {
		parentGetsCommits(t, f)
		f.otherTask(t, otherBranch)
		f.set(t, f.parent(), "base", otherBranch)
		gitRepo{t, f.repo}.git("branch", parentBranch, "origin/"+parentBranch)
	}, "000-parent needs a restack itself (002-other moved); restack it first, a stack goes bottom-up", 1},
	"its parent was abandoned": {func(t *testing.T, f testCrew, _ Task) {
		parentGetsCommits(t, f)
		if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
			t.Fatal(err)
		}
	}, "000-parent is abandoned; give 001-task another base with 'crew set 001-task base <branch>' and tell its worker", 1},
	"origin has no branch for its base": {func(t *testing.T, f testCrew, task Task) {
		f.set(t, task, "base", "agent/gone")
	}, "origin has no branch agent/gone yet, so 001-task's PR can't target it", 1},
	"its branch doesn't start on its base": {func(t *testing.T, f testCrew, task Task) {
		f.set(t, task, "base", "main")
	}, "001-task's branch doesn't start on main", 1},
	"it was sent onto the same commit": {func(t *testing.T, f testCrew, task Task) {
		parentGetsCommits(t, f)
		onto := f.tipOf(t, parentBranch)
		f.set(t, task, "restack_sent", onto)
		f.enter(t, task, worker.Restacking{Target: onto})
		f.enter(t, task, worker.WithUser{})
	}, "001-task's worker was already asked to restack onto ", 1},
	"its PR was pointed at the same base": {func(t *testing.T, f testCrew, task Task) {
		f.set(t, task, "retarget_sent", parentBranch)
		f.enter(t, task, worker.Retargeting{Base: parentBranch})
		f.enter(t, task, worker.WithUser{})
		f.prTargets(t, task, "main")
	}, "crew has already retargeted 001-task's PR to " + parentBranch, 1},
}

// crew restack says why it does nothing for a task, and leaves its records, its branch
// and its PR as they were.
func TestRestackSaysWhyItDoesNothing(t *testing.T) {
	for name, c := range restackRefusals {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.enter(t, task, worker.WithUser{})
			c.ready(t, f, task)
			f.wantNoRestack(t, task, c.says, c.exits)
		})
	}
}

// A task's own worker moves it until its first hand-over.
func TestRestackWaitsForTheFirstHandOver(t *testing.T) {
	f, task := atStep(worker.Observing{})(t)
	f.set(t, task, "base", "main", "pr", testPR, "pr_base", "agent/old")
	f.wantNoRestack(t, task, "001-task hasn't been handed over: "+movesBeforeHandOver, exitNotYet)
}

// wantNoRestack runs crew restack, and checks what it says and exits with, and that it
// changed nothing of the task and started nothing.
func (f testCrew) wantNoRestack(t *testing.T, task Task, says string, exits int) {
	t.Helper()
	started := recordSteps(t)
	branch, prs := f.branchState(t), slices.Clone(f.fakes.gh.PRs)
	recorded := len(recordsAfter(t, task, 0))

	said := watchTerminal(t)
	code := exitCode(cmdRestack(f.Crew, []string{testTask}))
	f.unlock()
	if out := said(); !strings.Contains(out, says) || code != exits {
		t.Errorf("crew restack exits with %d, saying\n%s\nwant %d, and %q", code, out, exits, says)
	}
	f.wantUntouched(t, task, branch)
	if !reflect.DeepEqual(f.fakes.gh.PRs, prs) {
		t.Errorf("crew restack left the PRs\n%+v\nwant\n%+v", f.fakes.gh.PRs, prs)
	}
	if more := recordsAfter(t, task, recorded); len(more) > 0 {
		t.Errorf("crew restack recorded %+v, want nothing", more)
	}
	if ran := started(); len(ran) > 0 {
		t.Errorf("crew restack started %q, want nothing", ran)
	}
	f.sessionsLeftAlone(t)
}
