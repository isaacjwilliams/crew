package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// whereCallsStart drives the task with a, whose one call a usage limit ends, and
// gives where the task's work was as each call started: what the worktree has
// checked out, at which commit, and the base on record.
func (f testCrew) whereCallsStart(t *testing.T, task Task) (starts []string, err error) {
	t.Helper()
	a := watched(t, agenttest.EndsWith(limitOver))
	a.starting = func(agent.Spec) error {
		starts = append(starts, f.whereItIs(t, task))
		return nil
	}
	return starts, f.driveWith(task, a)
}

// whereItIs is what the task's worktree has checked out, at which commit, and
// the base on record.
func (f testCrew) whereItIs(t *testing.T, task Task) string {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	return workAt(wt.git("rev-parse", "--abbrev-ref", "HEAD"), wt.git("rev-parse", "HEAD"), task.Base(), task.Get("base_sha"))
}

// workAt is how whereItIs says that a worktree has branch checked out, at tip,
// with the task's base on record as base, at baseSHA.
func workAt(branch, tip, base, baseSHA string) string {
	return fmt.Sprintf("%s at %s, on %s at %s", branch, tip, base, baseSHA)
}

// wantOneStart checks that one call started, with the task's work where want
// says, and that no restack is open any more.
func wantOneStart(t *testing.T, task Task, starts []string, want string) {
	t.Helper()
	if len(starts) != 1 || starts[0] != want {
		t.Errorf("the calls started with the work at %q, want one call, at %q", starts, want)
	}
	restacks(t, task) // none left open
}

// A step that doesn't check its base settles a stopped restack too, before its
// call starts: the call finds the branch checked out, on the rebase that was
// made or where it was, with the base on record to match.
func TestDriverSettlesARestackBeforeAStepThatChecksNoBase(t *testing.T) {
	for name, c := range map[string]struct {
		by   string
		stop int // of restackStops
		made bool
	}{
		"a base check's, stopped during the rebase": {byCrewDrive, 0, false},
		"crew restack's, stopped after its push":    {"crew restack", 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			onto, base := parentMoves[1].move(t, f)
			want := f.whereItIs(t, task)
			f.enter(t, task, worker.AddressingObserver{})
			f.stoppedRestackBy(t, task, c.by, onto, base, restackStops[c.stop].stop)
			if c.made {
				want = workAt(testBranch, f.originsBranch(t), base, onto)
			}

			starts, _ := f.whereCallsStart(t, task)
			wantOneStart(t, task, starts, want)
		})
	}
}

// The branch of a task that's over is no longer crew's to move, its last move made
// or not: a driver leaves a restack that was stopped before the task ended, and
// the worktree, as they are.
func TestDriverSettlesNoRestackOfATaskThatsOver(t *testing.T) {
	for name, over := range map[string]func(*testing.T, testCrew, Task){
		"before its last move": func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.Observing{})
			end(t, task, Merged)
		},
		"after its last move": func(t *testing.T, f testCrew, task Task) { f.enter(t, task, worker.Delivered{}) },
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			onto, base := parentMoves[1].move(t, f)
			f.stoppedRestackBy(t, task, byCrewDrive, onto, base, restackStops[1].stop)
			over(t, f, task)
			before := f.whereItIs(t, task)

			if _, err := f.whereCallsStart(t, task); err != nil {
				t.Fatalf("the driver: %v", err)
			}
			if after := f.whereItIs(t, task); after != before || !task.restacking() {
				t.Errorf("the driver left the work at %q, with the restack open: %v; want it left at %q, open", after, task.restacking(), before)
			}
			if at := lastStep(t, task); at != (worker.Delivered{}).Name() {
				t.Errorf("the task is at %s, want it to have made its last move", at)
			}
		})
	}
}

// A restack that opens, and is stopped, after the driver read the task's place
// is settled by the step's own work on the branch, before it rebases or merges.
func TestStepsThatMoveTheBranchSettleARestackOpenedSinceTheDriverLooked(t *testing.T) {
	for name, c := range map[string]struct {
		step worker.Step
		work func(driver, taskPlace) error
	}{
		"a base check": {worker.Observing{}, func(d driver, place taskPlace) error {
			_, err := d.checkBase(place, worker.Observing{})
			return err
		}},
		"a merge of the base": {worker.MergingBase{}, func(d driver, _ taskPlace) error {
			return d.mergeBase(worker.MergingBase{})
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			old := task.Get("base_sha")
			onto, base := parentMoves[0].move(t, f)
			f.enter(t, task, c.step)
			d := driver{Crew: f.Crew, task: task}
			place, err := d.current()
			if err != nil {
				t.Fatal(err)
			}
			f.stoppedRestack(t, task, onto, base, restackStops[2].stop)

			if err := c.work(d, place); err != nil {
				t.Fatal(err)
			}
			f.wantOn(t, task, onto, base, old, 1) // crew restack's, and no second one
		})
	}
}

// While only origin can say whether a stopped restack was pushed, and it's out
// of reach, no call starts and nothing changes. The driver says what it waits
// for, and the next one goes on once origin answers.
func TestDriverWaitsForOriginToSettleARestack(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	was := f.originsBranch(t)
	onto, base := parentMoves[1].move(t, f)
	f.enter(t, task, worker.AddressingObserver{})
	f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
	comeBack := f.goAway(t)
	gitRepo{t, f.repo}.git("update-ref", "refs/remotes/origin/"+testBranch, was) // as before the push
	before := f.whereItIs(t, task)

	starts, err := f.whereCallsStart(t, task)
	if err != nil || len(starts) != 0 {
		t.Errorf("the driver started %d call(s), and says %v; want it to wait", len(starts), err)
	}
	if says := "can't see whether origin has its rebase"; !strings.Contains(f.driveLog(t), says) {
		t.Errorf("drive.log doesn't say that crew %s:\n%s", says, f.driveLog(t))
	}
	if after := f.whereItIs(t, task); after != before || !task.restacking() {
		t.Errorf("the driver left the work at %q, with the restack open: %v; want it left at %q, open", after, task.restacking(), before)
	}

	comeBack()
	starts, _ = f.whereCallsStart(t, task)
	wantOneStart(t, task, starts, workAt(testBranch, f.originsBranch(t), base, onto))
}

// No call starts while a crew restack is still at work. The driver leaves the
// restack to it, and the next driver's call starts on what it made.
func TestNoCallStartsWhileCrewRestackIsAtWork(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.workers("done", false)
	onto, base := parentMoves[0].move(t, f)
	f.enter(t, task, worker.WithUser{}) // crew restack moves only a pr-open task
	started, release := holdPush(t, f)
	restacked := f.restackInBackground()
	started()
	f.enter(t, task, worker.AddressingObserver{})

	other := f
	other.Crew = f.another()
	starts, err := other.whereCallsStart(t, task)
	if exitCode(err) != exitNotYet || len(starts) != 0 {
		t.Errorf("during the restack, the driver started %d call(s), and says %v; want none, and that it has to wait", len(starts), err)
	}
	release()
	if err := restacked(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	starts, _ = f.whereCallsStart(t, task)
	wantOneStart(t, task, starts, workAt(testBranch, f.originsBranch(t), base, onto))
}

// A restack that opens while the driver prepares a call keeps the call from
// going on record. The next driver settles it first.
func TestNoCallStartsOnceARestackOpensWhileItIsPrepared(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	onto, base := parentMoves[0].move(t, f)
	f.enter(t, task, worker.AddressingObserver{})
	want := f.whereItIs(t, task)

	a := watched(t)
	err := f.drive(task, a, func(_ *Project, _ Task, step worker.Caller) (string, error) {
		f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
		return testPrompt(step.Name()), nil
	})
	calls := callsOn(recordsAfter(t, task, 0), func(*Called) bool { return true })
	if err != nil || len(a.started) != 0 || len(calls) != 0 {
		t.Errorf("the driver started %d call(s), with %d on record, and says %v; want it to wait", len(a.started), len(calls), err)
	}
	if says := "waits on crew restack: "; !strings.Contains(f.driveLog(t), says) {
		t.Errorf("drive.log doesn't say the step %q:\n%s", says, f.driveLog(t))
	}

	starts, _ := f.whereCallsStart(t, task)
	wantOneStart(t, task, starts, want)
}

// crew's own moves wait for the restack to be settled too: the size check reads
// the whole branch, not the part that a rebase stopped halfway had made.
func TestSizeCheckSettlesAStoppedRestackFirst(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.setting(t, "MAX_PR_LINES=1") // the branch changes two, and half of it one
	onto, base := parentMoves[0].move(t, f)
	f.enter(t, task, worker.CheckingSize{})
	f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
	f.whereCallsStart(t, task)
	if at := lastStep(t, task); at != "proposing-split" {
		t.Errorf("the size check took the task to %s, want proposing-split", at)
	}
}
