package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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

// drives drives the task with an agent whose calls end as outcomes say.
func (f testCrew) drives(t *testing.T, task Task, outcomes ...agenttest.Outcome) *watchedAgent {
	t.Helper()
	a := watched(t, outcomes...)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	return a
}

// killedMaking leaves what a driver and its git leave when they're killed while
// they make the task's worktree: git keeps it locked, and won't remove it. clear
// is what a person runs then.
func killedMaking(t *testing.T, f testCrew) (clear func()) {
	t.Helper()
	task, err := f.resolveTask(testTask)
	if err != nil {
		t.Fatal(err)
	}
	add(t, task, Record{Payload: &WorktreeBegun{Host: f.Host}})
	clone := gitRepo{t, f.repo}
	clone.git("worktree", "add", "--quiet", "--detach", "--lock", f.worktree(), "main")
	return func() { clone.git("worktree", "unlock", f.worktree()) }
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

// Only the top folder of a worktree the clone still knows is one of the project's.
func TestIsWorktree(t *testing.T) {
	g, dir := gitRepo{t, stackRepo(t)}, t.TempDir()
	in := func(name string) string { return filepath.Join(dir, name) }
	g.git("worktree", "add", "-q", "--detach", in("ours"))
	g.git("worktree", "add", "-q", "--detach", in("forgotten"))
	g.git("worktree", "add", "-q", "--detach", in("unreadable"))
	gitOut(t, stackRepo(t), "worktree", "add", "-q", "--detach", in("another clone's"))
	for _, err := range []error{
		os.Mkdir(in("ours/inside"), 0o755),
		os.Symlink(in("ours"), in("link")),
		os.RemoveAll(filepath.Join(g.repo, ".git", "worktrees", "forgotten")),
		os.Chmod(in("unreadable"), 0),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() { os.Chmod(in("unreadable"), 0o755) })

	p := &Project{Settings: Settings{"REPO": g.repo}}
	for name, c := range map[string]struct {
		dir  string
		want bool
	}{
		"a worktree":                    {in("ours"), true},
		"a symlink to a worktree":       {in("link"), true},
		"a folder inside a worktree":    {in("ours/inside"), false},
		"another clone's worktree":      {in("another clone's"), false},
		"one the clone no longer knows": {in("forgotten"), false},
		"a missing folder":              {in("missing"), false},
		"no folder":                     {"", false},
		"a folder crew may not look in": {in("unreadable"), false},
	} {
		if name == "a folder crew may not look in" && os.Geteuid() == 0 {
			continue // root may look in any folder
		}
		if got := p.isWorktree(c.dir); got != c.want {
			t.Errorf("%s: isWorktree = %v, want %v", name, got, c.want)
		}
	}
}

// A task that moved here carries on in a worktree made here, on its branch as
// origin has it, or started over from its base when origin has none of it.
func TestDriverMakesTheWorktreeOfATaskThatMovedHere(t *testing.T) {
	inStep := func(t *testing.T, f testCrew) Task { return f.taskAt(t, worker.AddressingObserver{}) }
	for name, c := range map[string]struct {
		task       func(t *testing.T, f testCrew) Task
		unpushed   bool // origin has no branch of the task's
		startsOver bool // the worktree starts from the base, not from origin's branch
		ends       []CallOutcome
	}{
		"with a call left open there": {task: func(t *testing.T, f testCrew) Task {
			task, _, _ := f.leftElsewhere(t, worker.AddressingObserver{})
			return task
		}, ends: []CallOutcome{callCutShort, callReturned}},
		"with no call open": {task: inStep, ends: []CallOutcome{callReturned}},
		"never pushed":      {task: inStep, unpushed: true, startsOver: true, ends: []CallOutcome{callReturned}},
		"a spike":           {task: func(t *testing.T, f testCrew) Task { return f.spikeAt(t) }, startsOver: true, ends: []CallOutcome{callReturned}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			task := c.task(t, f)
			if c.unpushed {
				gitRepo{t, f.origin}.git("update-ref", "-d", "refs/heads/"+testBranch)
			}
			from := testBranch
			if c.startsOver {
				from = "main"
			}
			f.pushFromElsewhere(t, from, "theirs.txt", "theirs")
			f.movesHere(t, task)
			start := gitRepo{t, f.origin}.git("rev-parse", from)
			a := f.drives(t, task, agenttest.Returns(asks))

			f.wantWorktree(t, task, start)
			f.wantOneCallHere(t, a)
			var ends []CallOutcome
			for _, end := range callEnds(t, task) {
				ends = append(ends, end.Outcome)
			}
			if !slices.Equal(ends, c.ends) {
				t.Errorf("the calls on record ended %q, want %q", ends, c.ends)
			}
			if c.startsOver && task.Get("base_sha") != start {
				t.Errorf("base_sha is %q, want where the branch started over, %s", task.Get("base_sha"), start)
			}
			if said := logged(task, "started "+testBranch+" from origin/main: it was neither here nor on origin"); said != c.startsOver {
				t.Errorf("the task's Log says the branch started over: %v, want %v", said, c.startsOver)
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
	// Where a branch was before the driver ran.
	const oursWas, originsWas, noBranch = "ours", "origin's", "none"
	for name, c := range map[string]struct {
		task                   func(t *testing.T, f testCrew) Task
		ours, theirs           bool // the branch here, or origin's, has a commit the other lacks
		noKey                  bool // the task's worktree key is empty
		wantHere, wantOnOrigin string
		says                   string // drive.log's words for a person, when the two diverged
	}{
		"behind origin's":             {task: inStep, theirs: true, wantHere: originsWas, wantOnOrigin: originsWas},
		"with a commit origin lacks":  {task: inStep, ours: true, wantHere: oursWas, wantOnOrigin: oursWas},
		"a spike's, with a commit":    {task: func(t *testing.T, f testCrew) Task { return f.spikeAt(t) }, ours: true, wantHere: oursWas, wantOnOrigin: noBranch},
		"gone a different way":        {task: inStep, ours: true, theirs: true, wantHere: oursWas, wantOnOrigin: originsWas, says: "waits on a person: " + testBranch + " here and on origin differ"},
		"with its worktree key empty": {task: inStep, theirs: true, noKey: true, wantHere: originsWas, wantOnOrigin: originsWas},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := c.task(t, f)
			if c.ours {
				gitRepo{t, f.worktree()}.commit("ours", "ours.txt", "ours")
			}
			if c.theirs {
				f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			}
			f.losesItsFolder(t)
			if c.noKey {
				f.set(t, task, "worktree", "")
			}
			clone := gitRepo{t, f.repo}
			was := map[string]string{oursWas: clone.git("rev-parse", testBranch), originsWas: f.originsBranch(t), noBranch: ""}
			a := f.drives(t, task, agenttest.Returns(asks))

			if here, origins := clone.git("rev-parse", testBranch), f.originsBranch(t); here != was[c.wantHere] || origins != was[c.wantOnOrigin] {
				t.Errorf("the branch is at %s here and %q on origin, want %s and %q", here, origins, was[c.wantHere], was[c.wantOnOrigin])
			}
			if c.says == "" {
				f.wantWorktree(t, task, was[c.wantHere])
				f.wantOneCallHere(t, a)
				return
			}
			f.wantNoWorktree(t)
			if len(a.started) > 0 {
				t.Error("a call started, want none until a person brings the branches together")
			}
			if !strings.Contains(f.driveLog(t), c.says) {
				t.Errorf("drive.log holds\n%s\nwant it to say %q", f.driveLog(t), c.says)
			}
		})
	}
}

// A restack crew was stopped in on another machine is work for the driver here, though
// the task rests: it gets the task its worktree and its branch, and finishes the restack.
func TestARestingTaskThatMovedHereFinishesItsStoppedRestack(t *testing.T) {
	for name, moves := range map[string]func(f testCrew, t *testing.T, task Task){
		"with no branch or worktree here": testCrew.movesHere,
		"with the worktree it left here on no branch": func(f testCrew, t *testing.T, task Task) {
			f.set(t, task, "worktree", theirFolder)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			old := task.Get("base_sha")
			onto, base := parentMoves[1].move(t, f)
			f.enter(t, task, worker.WithUser{})
			f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
			made := f.originsBranch(t)
			moves(f, t, task)

			f.driveOn(t, task)
			f.wantWorktree(t, task, made)
			f.wantOn(t, task, onto, base, old, 1) // the stopped one, and no second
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

// Commits origin lacks go there from the task's finished worktree, which the driver
// makes for them even while the task rests. Until it can, they stay here.
func TestDriverPushesOnlyFromAFinishedWorktree(t *testing.T) {
	for name, c := range map[string]struct {
		step     func(was string) worker.Step // was: the branch's tip before its last commit
		conflict bool                         // origin gets nothing past was
	}{
		"at work": {step: func(string) worker.Step { return worker.AddressingObserver{} }},
		"resting": {step: func(string) worker.Step { return worker.WithUser{} }},
		"held by a question, with a conflict unsettled": {step: func(was string) worker.Step {
			conflict := worker.Conflict{Was: worker.Commit(was)}
			return worker.Blocked{Question: "q1", Then: worker.Resolving{Conflict: conflict, Then: worker.Observing{}}}
		}, conflict: true},
	} {
		for _, setUpFails := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, first setup fails: %v", name, setUpFails), func(t *testing.T) {
				f := newTestCrew(t, "git")
				task := f.task(t)
				was := gitRepo{t, f.worktree()}.commit("before", "a.txt", "a")
				ours := gitRepo{t, f.worktree()}.commit("ours", "ours.txt", "ours")
				f.enter(t, task, c.step(was))
				f.losesItsFolder(t)
				pushedFrom := filepath.Join(t.TempDir(), "pushed-from")
				gitHook(t, f.repo, "pre-push", "pwd >>"+pushedFrom)
				origins := f.originsBranch(t)

				if setUpFails {
					gitHook(t, f.repo, "post-checkout", "exit 1")
					for range 2 { // with no worktree, then with one whose setup failed
						f.drives(t, task)
						if here := (gitRepo{t, f.repo}).git("rev-parse", testBranch); here != ours || f.originsBranch(t) != origins || exists(pushedFrom) {
							t.Fatalf("with no finished worktree, the branch is at %s here and %s on origin, want both left at %s and %s", here, f.originsBranch(t), ours, origins)
						}
						if log := f.driveLog(t); !strings.Contains(log, "has commits origin lacks, which wait for the task's worktree") {
							t.Fatalf("drive.log doesn't say that the commits wait:\n%s", log)
						}
					}
					if err := os.Remove(filepath.Join(f.repo, ".git", "hooks", "post-checkout")); err != nil {
						t.Fatal(err)
					}
				}

				f.drives(t, task, agenttest.Returns(asks))
				f.wantWorktree(t, task, ours)
				want := ours
				if c.conflict {
					want = was
				}
				if at := f.originsBranch(t); at != want {
					t.Errorf("origin's branch is at %s, want %s; drive.log holds\n%s", at, want, f.driveLog(t))
				}
				worktree, err := filepath.EvalSymlinks(f.worktree()) // as the hook's pwd gives it
				if err != nil {
					t.Fatal(err)
				}
				if from, _ := os.ReadFile(pushedFrom); string(from) != worktree+"\n" {
					t.Errorf("crew pushed from %q, want one push, from %s", from, worktree)
				}
			})
		}
	}
}

// The live view releases a task in its own process, where text on the terminal would
// spoil the screen. So the answer holds what the worktree tool said.
func TestReleaseInProcessSaysWhyAWorktreeCantBeRemoved(t *testing.T) {
	f := newTestCrew(t, "worktrunk")
	task := f.taskAt(t, worker.Stop(worker.AddressingObserver{}))
	f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
	f.movesHere(t, task)
	killedMaking(t, f)
	f.fakes.wt.RemoveFails = true
	f.inProcess = true
	printed := watchTerminal(t)
	said := f.steerNow(task, watched(t), doRelease)
	if got := printed(); got != "" {
		t.Errorf("the release prints\n%s\nwant nothing on the terminal", got)
	}
	const why = "✗ Cannot remove: worktree has changes"
	if !strings.Contains(said, "crew can't remove what's at "+f.worktree()) || !strings.Contains(said, why) {
		t.Errorf("the release says %q, want it to say that the worktree is in its way, and %q", said, why)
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
		}, "waits on origin: ", false},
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
		// Someone may be using it since the task left it here.
		"the worktree it left here is on another branch": {"git", func(t *testing.T, f testCrew) func() {
			clone := gitRepo{t, f.repo}
			clone.git("worktree", "add", "--quiet", "-b", "another", f.worktree(), "main")
			return func() { clone.git("worktree", "remove", f.worktree()) }
		}, "the worktree isn't on the task's branch, " + testBranch, true},
		"the worktree tool's hooks aren't approved": {"worktrunk", func(_ *testing.T, f testCrew) func() {
			f.fakes.wt.Unapproved = true
			return func() { f.fakes.wt.Unapproved = false }
		}, "wt config approvals add", false},
		"a hook fails once the folder is made": {"git", func(t *testing.T, f testCrew) func() {
			gitHook(t, f.repo, "post-checkout", "echo no database; exit 1")
			return func() { os.Remove(filepath.Join(f.repo, ".git", "hooks", "post-checkout")) }
		}, "no database", true},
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
		"git was killed, and still locks the folder": {"git", killedMaking, "worktree unlock ", true},
		"wt refuses to remove what a setup left": {"worktrunk", func(t *testing.T, f testCrew) func() {
			killedMaking(t, f)()
			f.fakes.wt.RemoveFails = true
			return func() { f.fakes.wt.RemoveFails = false }
		}, "✗ Cannot remove: worktree has changes", true},
		"git was killed before it linked the folder": {"git", func(t *testing.T, f testCrew) func() {
			unlock := killedMaking(t, f)
			if err := os.Remove(filepath.Join(f.worktree(), ".git")); err != nil {
				t.Fatal(err)
			}
			return func() {
				os.RemoveAll(f.worktree())
				unlock()
			}
		}, "crew can't remove what's at ", true},
		"git was killed, and the folder is gone since": {"git", func(t *testing.T, f testCrew) func() {
			unlock := killedMaking(t, f)
			os.RemoveAll(f.worktree())
			return unlock
		}, "locked worktree", false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, c.tool)
			task := f.taskAt(t, worker.AddressingObserver{})
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			f.movesHere(t, task)
			mend := c.breaks(t, f)
			origins := f.originsBranch(t)

			for range 2 { // the cause is still there for the second driver
				a := f.drives(t, task)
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
			a := f.drives(t, task, agenttest.Returns(asks))
			f.wantWorktree(t, task, origins)
			f.wantOneCallHere(t, a)
			if n := begunWorktrees(t, task); n != 1 {
				t.Errorf("the worktree is on record as begun %d times, want once", n)
			}
		})
	}
}

// A driver killed while the worktree's setup ran leaves the folder. The next
// driver makes it again, whichever folder the task names.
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

			a := f.drives(t, task, agenttest.Returns(asks))
			f.wantWorktree(t, task, f.originsBranch(t))
			f.wantOneCallHere(t, a)
			if exists(half) {
				t.Error("the call ran in the folder whose setup didn't finish")
			}
		})
	}
}

// What an unfinished setup left is removed only while the driver may work there.
func TestDriverRemovesNoFolderWhereItMayNotWork(t *testing.T) {
	for name, c := range map[string]struct {
		but  func(t *testing.T, f testCrew, task Task)
		says string
	}{
		"another crew command works in it": {func(t *testing.T, f testCrew, task Task) {
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			held, err := f.worktreeLock(p, task)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { held.Close() })
		}, "another crew command is working in " + testTask + "'s worktree"},
		"another machine runs the crew": {func(t *testing.T, f testCrew, _ Task) {
			writeFile(t, f.Crew, "laptop\n", "host")
		}, "crew runs on laptop"},
		"the task is over": {func(t *testing.T, f testCrew, _ Task) {
			if err := cmdSet(f.Crew, []string{testTask, "status", "abandoned"}); err != nil {
				t.Fatal(err)
			}
		}, "the task was abandoned"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.AddressingObserver{})
			f.set(t, task, "worktree", theirFolder)
			add(t, task, Record{Payload: &WorktreeBegun{Host: f.Host}})
			kept := filepath.Join(f.worktree(), "kept.txt")
			if err := os.WriteFile(kept, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			c.but(t, f, task)

			err := driver{Crew: f.Crew, task: task}.needWorktree()
			if err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("needWorktree = %v, want it to say %q", err, c.says)
			}
			if !exists(kept) {
				t.Error("the driver removed the folder")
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
			a := f.drives(t, task)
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
