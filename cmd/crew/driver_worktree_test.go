package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// theirFolder is where another machine kept the task's worktree.
const theirFolder = "/another/machine/p/" + testTask

// movesHere makes this machine one the task has just moved to: its record names
// the other machine's folder, and the clone has never seen its branch.
func (f testCrew) movesHere(t *testing.T, task Task) {
	t.Helper()
	f.losesItsFolder(t)
	clone := gitRepo{t, f.repo}
	clone.git("branch", "-D", testBranch)
	clone.git("update-ref", "-d", "refs/remotes/origin/"+testBranch)
	f.set(t, task, "worktree", theirFolder)
}

// losesItsFolder removes the task's worktree here, and leaves its branch.
func (f testCrew) losesItsFolder(t *testing.T) {
	t.Helper()
	gitRepo{t, f.repo}.git("worktree", "remove", "--force", f.worktree())
}

// wantWorktree checks that the task has its worktree on this machine, on its
// branch at head, on record and finished.
func (f testCrew) wantWorktree(t *testing.T, task Task, head string) {
	t.Helper()
	if !isDir(f.worktree()) || task.Worktree() != f.worktree() {
		t.Fatalf("the task's worktree is %s, want it made at %s; drive.log holds\n%s", task.Worktree(), f.worktree(), f.driveLog(t))
	}
	wt := gitRepo{t, f.worktree()}
	if on, at := wt.git("symbolic-ref", "--short", "HEAD"), wt.git("rev-parse", "HEAD"); on != testBranch || at != head {
		t.Errorf("the worktree is on %s at %s, want %s at %s", on, at, testBranch, head)
	}
	if _, unfinished := unfinishedWorktree(recordsAfter(t, task, 0), f.Host); unfinished {
		t.Error("the worktree's setup is on record as unfinished")
	}
}

// wantNoWorktree checks that nothing is where the task's worktree would be.
func (f testCrew) wantNoWorktree(t *testing.T) {
	t.Helper()
	if exists(f.worktree()) {
		t.Errorf("the task has a worktree at %s, want none", f.worktree())
	}
}

// wantOneCallHere checks that the agent started one call, fresh, in the task's
// worktree on this machine.
func (f testCrew) wantOneCallHere(t *testing.T, a *watchedAgent) {
	t.Helper()
	if len(a.started) != 1 {
		t.Fatalf("the driver started %d calls, want one; drive.log holds\n%s", len(a.started), f.driveLog(t))
	}
	if call := a.started[0]; call.Resume || call.Group.Dir != f.worktree() {
		t.Errorf("the call resumes a session: %v, in %s; want a fresh one in %s", call.Resume, call.Group.Dir, f.worktree())
	}
}

// begunWorktrees is how many times a driver has begun the task's worktree.
func begunWorktrees(t *testing.T, task Task) (n int) {
	t.Helper()
	for _, r := range recordsAfter(t, task, 0) {
		if r.WorktreeBegun() != nil {
			n++
		}
	}
	return n
}

// A task that moved here carries on in a worktree made here, on its branch as
// origin has it, or started over from its base when origin has none of it.
func TestDriverMakesTheWorktreeOfATaskThatMovedHere(t *testing.T) {
	neverPushed := func(t *testing.T, f testCrew) {
		gitRepo{t, f.origin}.git("update-ref", "-d", "refs/heads/"+testBranch)
		f.pushFromElsewhere(t, "main", "base.txt", "the base went on")
	}
	inStep := func(t *testing.T, f testCrew) Task { return f.taskAt(t, worker.AddressingObserver{}) }
	for name, c := range map[string]struct {
		task  func(t *testing.T, f testCrew) Task
		since func(t *testing.T, f testCrew)
		from  string // the branch on origin its worktree starts at
		ends  []CallOutcome
	}{
		"with a call left open there": {func(t *testing.T, f testCrew) Task {
			task, _, _ := f.leftElsewhere(t, worker.AddressingObserver{})
			return task
		}, func(t *testing.T, f testCrew) { f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs") }, testBranch, []CallOutcome{callCutShort, callReturned}},
		"with no call open": {inStep, func(t *testing.T, f testCrew) {
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
		}, testBranch, []CallOutcome{callReturned}},
		"never pushed": {inStep, neverPushed, "main", []CallOutcome{callReturned}},
		"a spike": {func(t *testing.T, f testCrew) Task { return f.spikeAt(t) }, func(t *testing.T, f testCrew) {
			f.pushFromElsewhere(t, "main", "base.txt", "the base went on")
		}, "main", []CallOutcome{callReturned}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := c.task(t, f)
			c.since(t, f)
			f.movesHere(t, task)
			start := gitRepo{t, f.origin}.git("rev-parse", c.from)
			a := watched(t, agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}

			f.wantWorktree(t, task, start)
			f.wantOneCallHere(t, a)
			var ends []CallOutcome
			for _, end := range callEnds(t, task) {
				ends = append(ends, end.Outcome)
			}
			if !slices.Equal(ends, c.ends) {
				t.Errorf("the calls on record ended %q, want %q", ends, c.ends)
			}
			if c.from == "main" && task.Get("base_sha") != start {
				t.Errorf("base_sha is %q, want where the branch started over, %s", task.Get("base_sha"), start)
			}
			if out := (gitRepo{t, f.Home}).git("status", "--porcelain", "--", task.Path, task.RecordsPath()); out != "" {
				t.Errorf("the driver left these uncommitted:\n%s", out)
			}
		})
	}
}

// Where only the folder is gone, the branch here and origin's both keep every
// commit. Two that went different ways wait for a person.
func TestDriverMakesAMissingWorktreeOnTheBranchHere(t *testing.T) {
	inStep := func(t *testing.T, f testCrew) Task { return f.taskAt(t, worker.AddressingObserver{}) }
	theirs := func(t *testing.T, f testCrew) { f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs") }
	none := func(*testing.T, testCrew) {}
	for name, c := range map[string]struct {
		task      func(t *testing.T, f testCrew) Task
		ours      bool // the branch here has a commit origin lacks
		since     func(t *testing.T, f testCrew)
		noKey     bool
		here      string // what the branch here ends at: "here" or "origin", as each was
		onOrigin  string // the same of origin's, or "" for no branch there
		wantsHelp bool
	}{
		"behind origin's":             {task: inStep, since: theirs, here: "origin", onOrigin: "origin"},
		"with a commit origin lacks":  {task: inStep, ours: true, since: none, here: "here", onOrigin: "here"},
		"a spike's, with a commit":    {task: func(t *testing.T, f testCrew) Task { return f.spikeAt(t) }, ours: true, since: none, here: "here"},
		"gone a different way":        {task: inStep, ours: true, since: theirs, here: "here", onOrigin: "origin", wantsHelp: true},
		"with its worktree key empty": {task: inStep, since: theirs, noKey: true, here: "origin", onOrigin: "origin"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := c.task(t, f)
			if c.ours {
				gitRepo{t, f.worktree()}.commit("ours", "ours.txt", "ours")
			}
			c.since(t, f)
			f.losesItsFolder(t)
			if c.noKey {
				f.set(t, task, "worktree", "")
			}
			clone := gitRepo{t, f.repo}
			was := map[string]string{"here": clone.git("rev-parse", testBranch), "origin": f.originsBranch(t)}
			a := watched(t, agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}

			if here, origins := clone.git("rev-parse", testBranch), f.originsBranch(t); here != was[c.here] || origins != was[c.onOrigin] {
				t.Errorf("the branch is at %s here and %q on origin, want %s and %q", here, origins, was[c.here], was[c.onOrigin])
			}
			if !c.wantsHelp {
				f.wantWorktree(t, task, was[c.here])
				f.wantOneCallHere(t, a)
				return
			}
			f.wantNoWorktree(t)
			if len(a.started) > 0 {
				t.Error("a call started, want none until a person brings the branches together")
			}
			if want := "waits on a person: " + testBranch + " here and on origin differ"; !strings.Contains(f.driveLog(t), want) {
				t.Errorf("drive.log holds\n%s\nwant it to say %q", f.driveLog(t), want)
			}
		})
	}
}

// A task that moved here while it rested gets its worktree with the first move
// it has to make, and none before.
func TestARestingTaskThatMovedHereGetsItsWorktreeWithItsNextMove(t *testing.T) {
	for name, c := range map[string]struct {
		task func(t *testing.T) (testCrew, Task)
		due  func(t *testing.T, f testCrew, task Task)
		move string
	}{
		"a round arrives": {func(t *testing.T) (testCrew, Task) {
			f, task, _ := withUserTask(t)
			return f, task
		}, func(t *testing.T, _ testCrew, task Task) { commented(t, task, 1, convo("10", "Why?")) }, "Comments"},
		"its parent moves": {func(t *testing.T) (testCrew, Task) {
			f, task, _ := handedOverOnAParent(t)
			return f, f.enter(t, task, worker.WithUser{})
		}, func(t *testing.T, f testCrew, _ Task) { parentGetsCommits(t, f) }, "ParentMoved"},
		"its split is chosen": {func(t *testing.T) (testCrew, Task) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			asked := add(t, task, Record{Payload: &Question{Kind: QuestionSplit, Asker: "worker", For: "user", Text: "Split it?"}})
			return f, f.enter(t, task, worker.SizeQuestion{Question: asked.ID})
		}, func(t *testing.T, _ testCrew, task Task) {
			open, err := task.OpenQuestions()
			if err != nil || len(open) != 1 {
				t.Fatalf("the open questions are %v, %v; want one", open, err)
			}
			add(t, task, Record{Payload: &Answered{Question: open[0].ID, Text: "go on", Choice: worker.ChoseReview}})
		}, "ReviewAnyway"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := c.task(t)
			swapReading(t, func(worker.Step) reading { return nil }) // the driver stops at a step that makes a call
			f.movesHere(t, task)
			before := len(recordsAfter(t, task, 0))

			f.driveOn(t, task)
			f.wantNoWorktree(t)
			if added := recordsAfter(t, task, before); len(added) > 0 || task.Worktree() != theirFolder {
				t.Errorf("the resting task has %d new records and its worktree at %s, want neither changed", len(added), task.Worktree())
			}

			c.due(t, f, task)
			before = len(recordsAfter(t, task, 0))
			f.driveOn(t, task)
			f.wantWorktree(t, task, f.originsBranch(t))
			if steps := stepsSince(t, task, before); len(steps) == 0 || !strings.HasPrefix(steps[0], c.move+": ") {
				t.Errorf("the task made the moves %q, want %s first; drive.log holds\n%s", steps, c.move, f.driveLog(t))
			}
		})
	}
}

// A worktree that can't be made leaves the task where it was, with no call, and
// drive.log says why. The next driver makes it once the cause is gone.
func TestDriverWaitsForAWorktreeItCantMake(t *testing.T) {
	for name, c := range map[string]struct {
		tool   string
		breaks func(t *testing.T, f testCrew) (mend func())
		says   string
		leaves bool // the try leaves a folder
	}{
		"origin is out of reach": {"git", func(t *testing.T, f testCrew) func() {
			clone := gitRepo{t, f.repo}
			cutOff(clone)
			return func() { f.reconnect(clone) }
		}, "waits on origin or GitHub: ", false},
		"a folder is in the way": {"git", func(t *testing.T, f testCrew) func() {
			kept := filepath.Join(f.worktree(), "kept.txt")
			if err := os.MkdirAll(f.worktree(), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(kept, []byte("someone's"), 0o644); err != nil {
				t.Fatal(err)
			}
			return func() {
				if b, _ := os.ReadFile(kept); string(b) != "someone's" {
					t.Error("the driver changed the folder in the way")
				}
				if err := os.RemoveAll(f.worktree()); err != nil {
					t.Fatal(err)
				}
			}
		}, "something else is there: move it or remove it", true},
		"the worktree tool's hooks aren't approved": {"worktrunk", func(_ *testing.T, f testCrew) func() {
			f.fakes.wt.Unapproved = true
			return func() { f.fakes.wt.Unapproved = false }
		}, "wt config approvals add", false},
		"a hook fails once the folder is made": {"git", func(t *testing.T, f testCrew) func() {
			gitHook(t, f.repo, "post-checkout", "echo no database; exit 1")
			return func() { os.Remove(filepath.Join(f.repo, ".git", "hooks", "post-checkout")) }
		}, "no database", true},
		"a hook is stopped once the folder is made": {"git", func(t *testing.T, f testCrew) func() {
			gitHook(t, f.repo, "post-checkout", "/bin/sleep 600")
			was := gitHookLimit.after
			gitHookLimit.after = 300 * time.Millisecond
			t.Cleanup(func() { gitHookLimit.after = was })
			t.Cleanup(quietStops())
			return func() {
				gitHookLimit.after = was
				os.Remove(filepath.Join(f.repo, ".git", "hooks", "post-checkout"))
			}
		}, "timed out after", true},
		"a file can't be copied in": {"git", func(t *testing.T, f testCrew) func() {
			// The task's branch has a file where the copy needs a folder.
			f.pushFromElsewhere(t, testBranch, "conf", "a file")
			f.setting(t, "WORKTREE_COPY=conf/local.env")
			if err := os.Mkdir(filepath.Join(f.repo, "conf"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.repo, "conf", "local.env"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			return func() { os.RemoveAll(filepath.Join(f.repo, "conf")) }
		}, "couldn't copy conf/local.env", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, c.tool)
			task := f.taskAt(t, worker.AddressingObserver{})
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			f.movesHere(t, task)
			mend := c.breaks(t, f)
			origins := f.originsBranch(t)

			for range 2 { // the cause is still there for the second driver
				a := watched(t)
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				if len(a.started) > 0 {
					t.Fatal("a call started, want none without a finished worktree")
				}
			}
			wantMoves(t, task)
			if log := f.driveLog(t); !strings.Contains(log, c.says) {
				t.Errorf("drive.log holds\n%s\nwant it to say %q", log, c.says)
			}
			if left := exists(f.worktree()); left != c.leaves || task.Worktree() != theirFolder {
				t.Errorf("a folder is there: %v, want %v; the task's worktree is %s, want it still %s", left, c.leaves, task.Worktree(), theirFolder)
			}

			mend()
			a := watched(t, agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			f.wantWorktree(t, task, origins)
			f.wantOneCallHere(t, a)
			if n := begunWorktrees(t, task); n != 1 {
				t.Errorf("the worktree is on record as begun %d times, want once", n)
			}
		})
	}
}

// A driver killed while it made the worktree leaves a folder that git holds
// locked. The next driver makes it again, whichever folder the task names.
func TestDriverMakesAgainAWorktreeItWasStoppedMaking(t *testing.T) {
	for name, names := range map[string]func(f testCrew) string{
		"the task moved here":          func(testCrew) string { return theirFolder },
		"it had its own here":          testCrew.worktree,
		"its worktree key was emptied": func(testCrew) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.AddressingObserver{})
			f.set(t, task, "worktree", names(f))
			add(t, task, Record{Payload: &WorktreeBegun{Host: f.Host}})
			half := filepath.Join(f.worktree(), "half.txt")
			if err := os.WriteFile(half, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			gitRepo{t, f.repo}.git("worktree", "lock", f.worktree())

			a := watched(t, agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			f.wantWorktree(t, task, f.originsBranch(t))
			f.wantOneCallHere(t, a)
			if exists(half) {
				t.Error("the call ran in the folder whose setup didn't finish")
			}
		})
	}
}

// A task that's over has no more work, so its last move brings back neither its
// worktree nor the branch GitHub deleted.
func TestDriverMakesNoWorktreeForATaskThatsOver(t *testing.T) {
	for name, c := range map[string]struct {
		to    Status
		names string // the folder its record names: none once crew cleanup has been
		move  string
	}{
		"merged on another machine": {Merged, theirFolder, "Merged"},
		"abandoned and cleaned up":  {Abandoned, "", "Abandon"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.AddressingObserver{})
			f.movesHere(t, task)
			f.set(t, task, "worktree", c.names)
			gitRepo{t, f.origin}.git("update-ref", "-d", "refs/heads/"+testBranch)
			end(t, task, c.to)
			a := watched(t)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMoves(t, task, c.move)
			f.wantNoWorktree(t)
			if len(a.started) > 0 || f.originsBranch(t) != "" || hasBranch(f.repo, testBranch) {
				t.Errorf("the driver started %d calls, and the branch is here: %v, on origin at %q; want none of them",
					len(a.started), hasBranch(f.repo, testBranch), f.originsBranch(t))
			}
		})
	}
}

// A finished worktree on this machine is the task's, uncommitted changes and
// all, even when the task's record names the folder of a machine it was on since.
func TestDriverLeavesAWorktreeThatsHereAsItIs(t *testing.T) {
	for name, names := range map[string]func(f testCrew) string{
		"it never moved":                       testCrew.worktree,
		"it moved to another machine and back": func(testCrew) string { return theirFolder },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.AddressingObserver{})
			f.set(t, task, "worktree", names(f))
			add(t, task, Record{Payload: &WorktreeBegun{Host: "elsewhere"}})
			mine := filepath.Join(f.worktree(), "mine.txt")
			if err := os.WriteFile(mine, []byte("not committed"), 0o644); err != nil {
				t.Fatal(err)
			}
			a := watched(t, agenttest.Returns(asks))
			a.starting = func(agent.Spec) error {
				if b, _ := os.ReadFile(mine); string(b) != "not committed" {
					t.Error("the uncommitted change is gone when the call starts")
				}
				return nil
			}
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			f.wantWorktree(t, task, f.originsBranch(t))
			if n := begunWorktrees(t, task); n != 1 {
				t.Errorf("the worktree is on record as begun %d times, want only elsewhere's", n)
			}
		})
	}
}

// The return of a call whose worktree has gone since is held to the commits on
// the branch, so the worktree comes back before the return is taken.
func TestDriverMakesTheWorktreeBeforeItTakesAReturnAnotherLeft(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.enter(t, implemented(t, f.task(t)), worker.Exhaling{})
	f.leaveAReturnedCall(t, task, takingTurns(t, func() string {
		gitRepo{t, f.worktree()}.commit("simplify")
		return exhaled(1, 1, "Kept the helper.")
	}), false)
	f.losesItsFolder(t)
	f.driveTurns(t, task, takingTurns(t))
	if ends := endsOf(t, task, worker.Exhaling{}); len(ends) != 1 || ends[0].Outcome != callReturned {
		t.Errorf("the exhale's calls ended %+v, want its one return taken", ends)
	}
	f.wantWorktree(t, task, f.originsBranch(t))
}

// A push runs the repo's hooks on the code it pushes, which is only in the
// worktree. With none here, a resting task's commits stay until it has one.
func TestDriverPushesNothingWithoutTheWorktree(t *testing.T) {
	f, task, _ := withUserTask(t)
	origins := f.originsBranch(t)
	gitRepo{t, f.worktree()}.commit("ours", "ours.txt", "ours")
	f.losesItsFolder(t)
	f.driveOn(t, task)
	if now := f.originsBranch(t); now != origins {
		t.Errorf("origin's branch moved to %s, want it still at %s", now, origins)
	}
	if want := testBranch + " has commits origin lacks, and there's no worktree here"; !strings.Contains(f.driveLog(t), want) {
		t.Errorf("drive.log holds\n%s\nwant it to say %q", f.driveLog(t), want)
	}

	commented(t, task, 1, convo("10", "Why?"))
	swapReading(t, func(worker.Step) reading { return nil }) // the driver stops at the round's call
	f.driveOn(t, task)
	if now, here := f.originsBranch(t), (gitRepo{t, f.worktree()}).git("rev-parse", "HEAD"); now != here {
		t.Errorf("origin's branch is at %s, want the worktree's %s pushed", now, here)
	}
}
