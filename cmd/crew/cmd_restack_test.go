package main

import (
	"fmt"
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
		parentNeedsRestack(t, f)
	}, "not restacking 001-task: 000-parent moved, and agent/parent needs a restack of its own first", 1},
	"it's on its parent's latest commit, and the parent needs a restack of its own": {func(t *testing.T, f testCrew, _ Task) {
		parentNeedsRestack(t, f)
	}, "not restacking 001-task: 000-parent needs a restack of its own first (", 1},
	"its parent was abandoned": {func(t *testing.T, f testCrew, _ Task) {
		parentGetsCommits(t, f)
		if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
			t.Fatal(err)
		}
	}, "not restacking 001-task: 000-parent was abandoned; give the task another base with 'crew set 001-task base <branch>'", 1},
	"origin has no branch for its base": {func(t *testing.T, f testCrew, task Task) {
		f.set(t, task, "base", "agent/gone")
	}, "not restacking 001-task: origin has no branch agent/gone, the task's base", 1},
	"its branch doesn't start on its base": {func(t *testing.T, f testCrew, task Task) {
		f.set(t, task, "base", "main")
	}, "not restacking 001-task: PR targets agent/parent, not main, but the branch holds commits main lacks besides the task's own; moving it takes judgment", 1},
	"it was sent onto the same commit": {func(t *testing.T, f testCrew, task Task) {
		parentGetsCommits(t, f)
		onto := f.tipOf(t, parentBranch)
		f.enter(t, task, worker.Restacking{Target: onto})
		f.enter(t, task, worker.WithUser{})
	}, "not restacking 001-task: the last move left the branch off agent/parent, the task's base; move it there, or give the task another base with 'crew set 001-task base <branch>'", 1},
	"its PR was pointed at the same base": {func(t *testing.T, f testCrew, task Task) {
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

// restackCases are tasks with the user that have a move to their base to make, one for each
// way that move goes. driver_restack_test.go has the other reasons for one.
var restackCases = map[string]func(t *testing.T, f testCrew, task Task){
	"its parent got new commits":    func(t *testing.T, f testCrew, _ Task) { parentGetsCommits(t, f) },
	"its PR targets another branch": func(t *testing.T, f testCrew, task Task) { f.prTargets(t, task, "main") },
	"its rebase conflicts":          func(t *testing.T, f testCrew, _ Task) { conflictingParent(t, f) },
	"git refuses its push": func(t *testing.T, f testCrew, _ Task) {
		parentGetsCommits(t, f)
		f.refusePushes(t)
	},
}

// crew restack starts the task's driver, as crew tick would, and moves nothing itself.
// So the task ends as it does after the tick: with the same moves, the same branch, base
// and PR, and no background session.
func TestRestackLeavesWhatTheTicksDriverLeaves(t *testing.T) {
	for name, ready := range restackCases {
		t.Run(name, func(t *testing.T) {
			left := map[string]string{}
			for by, start := range map[string]func(f testCrew, t *testing.T, task Task){
				"crew tick":    testCrew.startsADriver,
				"crew restack": testCrew.restackStartsADriver,
			} {
				t.Run("by "+by, func(t *testing.T) {
					f, task, _ := handedOverOnAParent(t)
					f.enter(t, task, worker.WithUser{})
					ready(t, f, task)
					start(f, t, task)
					left[by] = f.whatADriverLeaves(t, task)
				})
			}
			if byHand, byTick := left["crew restack"], left["crew tick"]; byHand != byTick {
				t.Errorf("after crew restack, the driver leaves\n%s\nand after crew tick\n%s", byHand, byTick)
			}
		})
	}
}

// whatADriverLeaves drives the task until it has a call to make or something to wait for,
// and says what that left: the task's moves and what they gave, its branch, its base, its
// PR and the sessions crew started.
func (f testCrew) whatADriverLeaves(t *testing.T, task Task) string {
	t.Helper()
	swapReading(t, func(worker.Step) reading { return nil })
	before := len(recordsAfter(t, task, 0))
	f.driveOn(t, task)
	var left []string
	onto := f.tipOf(t, task.Base())
	for _, r := range recordsAfter(t, task, before) {
		if s := r.Stepped(); s != nil {
			left = append(left, fmt.Sprintf("%s to %s %s: %s", s.Move, s.Step, strings.ReplaceAll(string(s.Data), onto, "the base's tip"), s.Why))
		} else {
			left = append(left, fmt.Sprintf("a %T from %s", r.Payload, r.By))
		}
	}
	if len(left) == 0 {
		t.Fatalf("the driver did nothing; drive.log holds\n%s", f.driveLog(t))
	}
	return strings.Join(append(left,
		"base "+task.Base(),
		"its own commits, on origin:\n"+gitRepo{t, f.origin}.git("log", "--format=%s", task.Base()+".."+testBranch),
		"the PR targets "+f.fakes.gh.PRs[0].Base,
		fmt.Sprintf("on origin as here: %v", f.originsBranch(t) == gitRepo{t, f.repo}.git("rev-parse", testBranch)),
		fmt.Sprintf("background sessions: %d", len(f.fakes.claude.Launches)),
	), "\n")
}

// A task that's on its way to its base already, held up by a refused push say, has its
// driver started again.
func TestRestackStartsTheDriverOfATaskOnItsWay(t *testing.T) {
	for _, step := range []worker.Step{worker.Restacking{}, worker.Retargeting{Base: parentBranch}} {
		t.Run(step.Name(), func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.enter(t, task, step)
			f.restackStartsADriver(t, task)
		})
	}
}

// A task given the default branch as its base still holds its old parent's commits, though
// its PR targets that branch already.
func TestRestackMovesATaskOntoTheBaseItWasGiven(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.enter(t, task, worker.WithUser{})
	f.giveBase(t, task, "main")
	f.prTargets(t, task, "main")
	f.restackStartsADriver(t, task)
}

// A restack crew was stopped in is the driver's to finish, though the task is with the
// user.
func TestRestackStartsTheDriverOfAStoppedRestack(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.enter(t, task, worker.WithUser{})
	parentGetsCommits(t, f)
	f.stoppedRestackBy(t, task, byCrewDrive, f.tipOf(t, parentBranch), parentBranch, restackStops[3].stop)
	f.restackEndsInADriver(t, task)
}

// Someone can rebase the branch by hand after its parent merged. crew restack records the
// base the branch is on, and what's left for the driver is the PR.
func TestRestackRecordsTheBaseABranchWasMovedToByHand(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.enter(t, task, worker.WithUser{})
	onto, base := parentMoves[1].move(t, f)
	f.moveBranch(t, task, onto)
	f.restackEndsInADriver(t, task)
	if task.Base() != base || task.Get("base_sha") != onto {
		t.Errorf("base %s, base_sha %s; want %s and %s", task.Base(), task.Get("base_sha"), base, onto)
	}
	f.wantPR(t, parentBranch)
}

// Only one driver runs a task at a time, so crew restack starts none beside another.
func TestRestackStartsNoDriverBesideAnother(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.enter(t, task, worker.WithUser{})
	parentGetsCommits(t, f)
	held, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	f.wantNoRestack(t, task, "a driver of 001-task is running, so crew started no other", 1)
}

// A task whose worker is a background session has no driver to start.
func TestRestackStartsNoDriverForABackgroundWorker(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentGetsCommits(t, f)
	f.wantNoRestack(t, task, "001-task has no step on record, so it has no driver", 1)
}

// --again used to send a rebase a second time.
func TestRestackHasNoAgain(t *testing.T) {
	f, _, _ := handedOverOnAParent(t)
	if err := cmdRestack(f.Crew, []string{testTask, "--again"}); err == nil || err.Error() != usage(restackUsage).Error() {
		t.Errorf("crew restack --again says %v, want its usage", err)
	}
}

// restackStartsADriver runs crew restack, and checks that it started a driver for the
// task and did nothing else.
func (f testCrew) restackStartsADriver(t *testing.T, task Task) {
	t.Helper()
	out, code, started := f.restackMovesNothing(t, task)
	if want := []string{"drive " + task.Path}; code != 0 || !slices.Equal(started, want) {
		t.Fatalf("crew restack exits with %d and started %q, saying\n%s\nwant 0 and %q", code, started, out, want)
	}
}

// crew restack --finish only finishes a restack: with none open, it begins none, though the
// task has one to make.
func TestRestackFinishBeginsNoRestack(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.enter(t, task, worker.WithUser{})
	parentGetsCommits(t, f)
	branch, recorded := f.branchState(t), len(recordsAfter(t, task, 0))

	said := watchTerminal(t)
	err := f.restackFinish()
	if want := "001-task has no restack to finish\n"; err != nil || said() != want {
		t.Errorf("crew restack --finish = %v, want it to say %q", err, want)
	}
	f.wantUntouched(t, task, branch)
	if more := recordsAfter(t, task, recorded); len(more) > 0 {
		t.Errorf("crew restack --finish recorded %+v, want nothing", more)
	}
}

// restackEndsInADriver runs crew restack, and checks that it started a driver for the
// task, whatever it recorded first.
func (f testCrew) restackEndsInADriver(t *testing.T, task Task) {
	t.Helper()
	started := recordSteps(t)
	err := cmdRestack(f.Crew, []string{testTask})
	f.unlock()
	if err != nil {
		t.Fatalf("crew restack: %v", err)
	}
	waitUntil(t, "the driver crew restack starts", func() bool { return len(started()) > 0 })
	if want := []string{"drive " + task.Path}; !slices.Equal(started(), want) {
		t.Errorf("crew restack started %q, want %q", started(), want)
	}
}

// wantNoRestack runs crew restack, and checks what it says and exits with, and that it
// started nothing.
func (f testCrew) wantNoRestack(t *testing.T, task Task, says string, exits int) {
	t.Helper()
	out, code, started := f.restackMovesNothing(t, task)
	if !strings.Contains(out, says) || code != exits {
		t.Errorf("crew restack exits with %d, saying\n%s\nwant %d, and %q", code, out, exits, says)
	}
	if len(started) > 0 {
		t.Errorf("crew restack started %q, want nothing", started)
	}
}

// restackMovesNothing runs crew restack, and checks that the command itself left the
// task's records, its branch and its PR as they were, and started no session. It gives
// back what the command says and exits with, and the crew commands it started.
func (f testCrew) restackMovesNothing(t *testing.T, task Task) (said string, exits int, started []string) {
	t.Helper()
	steps := recordSteps(t)
	branch, prs := f.branchState(t), slices.Clone(f.fakes.gh.PRs)
	recorded := len(recordsAfter(t, task, 0))

	terminal := watchTerminal(t)
	exits = exitCode(cmdRestack(f.Crew, []string{testTask}))
	f.unlock()
	said = terminal()
	f.wantUntouched(t, task, branch)
	if !reflect.DeepEqual(f.fakes.gh.PRs, prs) {
		t.Errorf("crew restack left the PRs\n%+v\nwant\n%+v", f.fakes.gh.PRs, prs)
	}
	if more := recordsAfter(t, task, recorded); len(more) > 0 {
		t.Errorf("crew restack recorded %+v, want nothing", more)
	}
	f.sessionsLeftAlone(t)
	if exits == 0 && strings.Contains(said, "driver started") {
		waitUntil(t, "the driver crew restack started", func() bool { return len(steps()) > 0 })
	}
	return said, exits, steps()
}
