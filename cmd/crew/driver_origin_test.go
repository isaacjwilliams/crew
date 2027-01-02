package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// originsBranch is the commit origin's copy of the task's branch is at, or ""
// when origin has no such branch.
func (f testCrew) originsBranch(t *testing.T) string {
	t.Helper()
	at, _ := git(f.origin, "rev-parse", "--verify", "--quiet", "refs/heads/"+testBranch)
	return at
}

// driveLog is what the driver has written in the task's drive.log.
func (f testCrew) driveLog(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(f.path("runs", "p", testTask, "drive.log"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

// reconnect points the worktree's origin back at the test's origin, after cutOff.
func (f testCrew) reconnect(wt gitRepo) { wt.git("remote", "set-url", "origin", f.origin) }

// Origin may not have the branch yet, but without it here there's nothing to go by.
func TestTips(t *testing.T) {
	g := gitRepo{t, stackRepo(t, "pushed")}
	pushed := g.git("rev-parse", "pushed")
	g.git("checkout", "-q", "pushed")
	ahead := g.commit("unpushed")
	g.git("branch", "unpushed")
	g.git("update-ref", "refs/remotes/origin/only-there", pushed)
	g.git("branch", "parent/child") // parent is no branch, though git lists what's under it
	unreadable := t.TempDir()
	if err := os.WriteFile(filepath.Join(unreadable, ".git"), []byte("gitdir: gone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(g.repo, ".git", "refs", "heads", "pushed.lock") // as git makes one to move the branch
	if err := os.WriteFile(lock, []byte(ahead+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := tips(g.repo, "pushed"); err != nil { // the first read is git's, and the cases' are crew's own
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		repo, branch, here, there string
		fails                     bool
	}{
		"a branch ahead of origin's":   {repo: g.repo, branch: "pushed", here: ahead, there: pushed},
		"a branch origin lacks":        {repo: g.repo, branch: "unpushed", here: ahead},
		"a branch only origin has":     {repo: g.repo, branch: "only-there", fails: true},
		"a name only other ones start": {repo: g.repo, branch: "parent", fails: true},
		"a branch's lock":              {repo: g.repo, branch: "pushed.lock", fails: true},
		"a path to another branch":     {repo: g.repo, branch: "../heads/pushed", fails: true},
		"a missing folder":             {repo: filepath.Join(g.repo, "gone"), branch: "pushed", fails: true},
		"a repo git can't read":        {repo: unreadable, branch: "pushed", fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			wantErr := "<nil>"
			if c.fails {
				wantErr = "crew can't find the branch " + c.branch + " here: exit status 128"
			}
			here, there, err := tips(c.repo, c.branch)
			if here != c.here || there != c.there || fmt.Sprint(err) != wantErr {
				t.Errorf("tips = %q, %q, %v; want %q, %q, %s", here, there, err, c.here, c.there, wantErr)
			}
		})
	}
}

// Two tips at one commit are level only when the clone has it: in a damaged clone crew
// can't tell, so the step waits for a person.
func TestWaitIfDivergedAtACommitTheCloneLacks(t *testing.T) {
	g := gitRepo{t, stackRepo(t)}
	lacked := strings.Repeat("1", 40)
	if err := waitIfDiverged(g.repo, "main", lacked, lacked); err == nil {
		t.Error("crew took a commit the clone lacks for a level branch")
	}
	head := g.git("rev-parse", "HEAD")
	if err := waitIfDiverged(g.repo, "main", head, head); err != nil {
		t.Errorf("a level branch: %v", err)
	}
}

// A driver asks these again and again, mostly of a branch that's level with origin's and
// starts at its base_sha. Each git counts: starting one is most of what a read costs.
func TestReadsOfALevelBranchStartFewGits(t *testing.T) {
	useConfigsIn(t, t.TempDir()) // crew asks git more when a config includes another file
	g := gitRepo{t, stackRepo(t)}
	start := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "-b", testBranch)
	head := g.commit("own work")
	g.git("update-ref", "refs/remotes/origin/"+testBranch, head)
	task := stackTask(t, t.TempDir(), testTask, "base: main", "branch: "+testBranch, "base_sha: "+start, "worktree: "+g.repo)
	p := &Project{Settings: Settings{"REPO": g.repo}}
	itsTips := func() bool {
		here, there, err := tips(g.repo, testBranch)
		return here == head && there == head && err == nil
	}

	// The reads run in order: once git has agreed with the repo's files, in the first, crew
	// reads the tips and what's checked out from the files alone.
	calls := logCalls(t, newFakes(t))
	for _, c := range []struct {
		name string
		gits int
		read func() bool
	}{
		{"its tips, the first time", 1, itsTips},
		{"its tips", 0, itsTips},
		{"its head", 0, func() bool {
			at, err := branchHead(task)
			return at == head && err == nil
		}},
		{"what its folder has checked out", 0, func() bool { return onBranch(g.repo, testBranch) == nil }},
		{"its own work", 1, func() bool {
			work, err := workIn(task, g.repo, head)
			return work == branchWork{start, head} && err == nil
		}},
		// cat-file for the bases the clone has, then rev-list, diff-tree and patch-id.
		{"its own patches", 4, func() bool {
			patches, err := ownPatches(task, head)
			return len(patches) == 0 && err == nil // its one commit changes nothing
		}},
		{"where it starts on its base", 1, func() bool { return startOn(task, "main", g.repo) == start }},
		{"whether its folder is a worktree", 1, func() bool { return p.isWorktree(g.repo) }},
	} {
		if !c.read() {
			t.Errorf("%s: crew reads it wrong", c.name)
		}
		if gits := calls.next(t); len(gits) != c.gits {
			t.Errorf("%s: crew started %d gits, want %d: %q", c.name, len(gits), c.gits, gits)
		}
	}
}

// Whichever way the driver exits, origin's branch is the branch here after it:
// crew pushed the commits origin lacked. Each case readies the worktree and
// says what the agent does; the driver then runs the task to its exit.
func TestDriverPushesTheBranchOnEveryWayOut(t *testing.T) {
	for name, c := range map[string]struct {
		step  worker.Step
		ready func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent
	}{
		"a commit origin lacks, at a step with nothing to run": {worker.WithUser{}, func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent {
			wt.commit("unpushed", "a.txt", "a")
			return watched(t)
		}},
		"a branch origin never had": {worker.WithUser{}, func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent {
			runIn(t, f.origin, "git", "branch", "-D", testBranch)
			wt.commit("unpushed", "a.txt", "a")
			return watched(t)
		}},
		"a rebase of commits origin has": {worker.WithUser{}, func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent {
			wt.commit("pushed", "a.txt", "a")
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
			wt.amend("a.txt", "rebased")
			return watched(t)
		}},
		"a call that moved": {worker.ProposingSplit{}, func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent {
			uncheckedSplits(t)
			made := wt.commit("the call's", "a.txt", "a")
			return watched(t, agenttest.Returns(splitNaming(made)))
		}},
		"a call refused, having committed work": {worker.ProposingSplit{}, func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent {
			a := watched(t, agenttest.Returns(`{"result":{}}`))
			a.during = func() { wt.commit("the call's", "a.txt", "a") }
			return a
		}},
		"a call failed, having committed work": {worker.ProposingSplit{}, func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent {
			nothingLeftRunning(t)
			a := watched(t, agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}))
			a.during = func() { wt.commit("the call's", "a.txt", "a") }
			return a
		}},
		"a wait where only gh failed": {worker.OpeningPR{}, func(t *testing.T, f testCrew, wt gitRepo) *watchedAgent {
			openingPRDoes(t, listsPRs)
			f.fakes.gh.Down = true
			wt.commit("unpushed", "a.txt", "a")
			return watched(t, agenttest.Returns(prText))
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step)
			wt := gitRepo{t, task.Worktree()}
			f.driveWith(task, c.ready(t, f, wt)) // some cases fail, which isn't what's tested
			if here := wt.git("rev-parse", "HEAD"); f.originsBranch(t) != here {
				t.Errorf("origin's branch is at %q after the driver exits, want the branch here, %s\ndrive.log:\n%s", f.originsBranch(t), here, f.driveLog(t))
			}
		})
	}
}

// While a conflict is unsettled, origin gets the work from before it, and nothing a call
// has done since. A branch someone rewrote on origin meanwhile stays as it is.
func TestDriverPushesOnlyTheWorkFromBeforeAnUnsettledConflict(t *testing.T) {
	resolving := func(was string) worker.Resolving {
		return worker.Resolving{Conflict: worker.Conflict{Was: worker.Commit(was)}, Then: worker.Observing{}}
	}
	for name, at := range map[string]func(was string) worker.Step{
		"while a call settles it": func(was string) worker.Step { return resolving(was) },
		"while a call settles a restack's": func(was string) worker.Step {
			return worker.ResolvingRestack{Conflict: worker.Conflict{Was: worker.Commit(was)}}
		},
		"while a question waits":  func(was string) worker.Step { return worker.Blocked{Question: "q1", Then: resolving(was)} },
		"while the user stops it": func(was string) worker.Step { return worker.Stopped{Then: resolving(was)} },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			wt := gitRepo{t, task.Worktree()}
			was := wt.commit("from before the conflict", "a.txt", "a")
			f.enter(t, task, at(was))
			wt.commit("the call's", "a.txt", "half settled")
			d := driver{Crew: f.Crew, task: task}
			d.syncWithOrigin()
			if got := f.originsBranch(t); got != was {
				t.Errorf("origin's branch is at %s, want %s, from before the conflict\ndrive.log:\n%s", got, was, f.driveLog(t))
			}
			runIn(t, f.origin, "git", "branch", "-q", "-f", testBranch, "main")
			f.pushFromElsewhere(t, testBranch, "a.txt", "rebased and settled by hand")
			theirs := f.originsBranch(t)
			d.syncWithOrigin()
			if got := f.originsBranch(t); got != theirs {
				t.Errorf("origin's branch is at %s, want %s, which someone rewrote it to", got, theirs)
			}
			if log := f.driveLog(t); !strings.Contains(log, "until the conflict is settled") {
				t.Errorf("drive.log doesn't say why origin's branch stays as it is:\n%s", log)
			}
		})
	}
}

// A branch origin already has whole is pushed no more.
func TestDriverPushesNothingOriginHas(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{})
	calls := logCalls(t, f.fakes)
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	for _, call := range calls.next(t) {
		if strings.Contains(call, " push ") {
			t.Errorf("the driver ran %q, with nothing to push", call)
		}
	}
}

// A spike's work stays off origin, whatever it commits.
func TestDriverNeverPushesASpike(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{}, "kind: spike")
	before := f.originsBranch(t)
	gitRepo{t, task.Worktree()}.commit("the spike's", "a.txt", "a")
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	if f.originsBranch(t) != before {
		t.Errorf("origin's branch moved to %s, though the task is a spike", f.originsBranch(t))
	}
}

// An ended task's branch is no longer crew's: once origin's is gone, as GitHub
// deletes a merged PR's, it stays gone.
func TestDriverLeavesAnEndedTasksBranchAlone(t *testing.T) {
	for _, step := range []worker.Step{worker.Delivered{}, worker.Abandoned{}} {
		t.Run(step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			runIn(t, f.origin, "git", "branch", "-q", "-D", testBranch)
			if err := f.driveWith(task, watched(t)); err != nil {
				t.Fatal(err)
			}
			if at := f.originsBranch(t); at != "" {
				t.Errorf("origin has the branch again, at %s, though the task is %s", at, step.Name())
			}
		})
	}
}

// While a call has no end on record, what it started may still be working in
// the worktree, so no driver moves the branch: not the call's own as it exits,
// nor the next. Here the call leaves a process crew can't end, and commits
// pushed on top of the branch from elsewhere wait for it.
func TestDriverMovesNoBranchUnderACallWithNoEnd(t *testing.T) {
	f := newTestCrew(t, "git")
	ends := endCallGroup
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return []int{42}, nil }
	t.Cleanup(func() { endCallGroup = ends })
	task := f.taskAt(t, worker.Observing{})
	wt := gitRepo{t, task.Worktree()}
	here := wt.git("rev-parse", "HEAD")
	a := watched(t, agenttest.Exits())
	a.during = func() { f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs") }

	err := f.driveWith(task, a)
	wantNoEndKept(t, f, task, err, "processes [42] still run")
	if now := wt.git("rev-parse", "HEAD"); now != here {
		t.Errorf("the branch here moved to %s under a call with no end, from %s", now, here)
	}
}

// While a call another driver left still works, the driver that waits for it
// leaves the branch as it is, here and on origin, whichever of them is ahead.
// The step's next call starts with the two level again.
func TestDriverMovesNoBranchUnderACallAnotherLeft(t *testing.T) {
	for name, commit := range map[string]func(f testCrew, wt gitRepo) string{
		"origin's is ahead": func(f testCrew, wt gitRepo) string {
			f.pushFromElsewhere(wt.t, testBranch, "theirs.txt", "theirs")
			return f.originsBranch(wt.t)
		},
		"the one here is ahead": func(f testCrew, wt gitRepo) string { return wt.commit("the call's", "a.txt", "a") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			nothingLeftRunning(t)
			watchSoon(t)
			task := f.taskAt(t, worker.Observing{})
			again := make(chan struct{})
			a := watched(t, agenttest.ReturnsThenAgain(foundNone, `{"result":{}}`, again), agenttest.Returns(asks))
			f.leaveAReturnedCall(t, task, a, true)

			wt := gitRepo{t, task.Worktree()}
			ahead := commit(f, wt)
			wantHeads := func(when, here, origins string) {
				if h, o := wt.git("rev-parse", "HEAD"), f.originsBranch(t); h != here || o != origins {
					t.Errorf("%s, the branch is at %s here and %s on origin, want %s and %s", when, h, o, here, origins)
				}
			}
			here, origins, looks := wt.git("rev-parse", "HEAD"), f.originsBranch(t), 0
			callGroupRunning = func(proc.Group) ([]int, error) {
				wantHeads("while the driver waits", here, origins)
				if looks++; looks == 1 {
					return []int{42}, nil
				}
				close(again)
				<-a.exited
				return nil, nil
			}
			a.starting = func(agent.Spec) error { wantHeads("as the next call starts", ahead, ahead); return nil }
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callRefused, told(worker.Observing{})},
				{"a", callReturned, refusalTold(noResult)},
			})
		})
	}
}

// A push origin refuses holds up no move, and goes in drive.log; the next
// driver pushes once origin takes pushes.
func TestDriverPushesOnceOriginTakesPushes(t *testing.T) {
	uncheckedSplits(t)
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.ProposingSplit{})
	wt := gitRepo{t, task.Worktree()}
	before := f.originsBranch(t)
	made := wt.commit("unpushed", "a.txt", "a")
	cutOff(wt)
	if err := f.driveWith(task, watched(t, agenttest.Returns(splitNaming(made)))); err != nil {
		t.Fatal(err)
	}
	if moved := lastStep(t, task); moved != "size-question" {
		t.Errorf("the task is at %s with origin out of reach, want the call's move to size-question made", moved)
	}
	if f.originsBranch(t) != before {
		t.Fatalf("origin's branch moved, though it was out of reach")
	}
	if log := f.driveLog(t); !strings.Contains(log, "the branch isn't level with origin: ") || !strings.Contains(log, "gone") {
		t.Errorf("drive.log holds\n%s\nwant why the branch isn't level with origin, in git's words", log)
	}

	f.reconnect(wt)
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	if f.originsBranch(t) != made {
		t.Errorf("origin's branch is at %s, want the commit it lacked, %s", f.originsBranch(t), made)
	}
}

// A driver that runs several steps on end pushes what each one made once origin takes
// pushes again, by the end of the step under way.
func TestDriverPushesBetweenItsSteps(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
	f.set(t, task, "base_sha", f.tipOf(t, "main"))
	wt := gitRepo{t, task.Worktree()}
	made := wt.commit("unpushed", "a.txt", "a")
	cutOff(wt)
	atNext := ""
	f.driveTurns(t, task, takingTurns(t,
		func() string { f.reconnect(wt); return foundOne }, // to a step with no base check, which would push too
		func() string { atNext = f.originsBranch(t); return `{"result":{}}` }))
	if atNext != made {
		t.Errorf("as the driver's next step runs, origin's branch is at %q, want the commit it lacked, %s", atNext, made)
	}
}

// GitHub deletes a PR's branch when it merges. crew never pushes that branch again, though
// it may not have recorded the merge.
func TestADeletedBranchIsNotBroughtBack(t *testing.T) {
	migrated := func(t *testing.T) (testCrew, Task) {
		f, task := withUser(t)
		f.moves(t, task, "migrate", worker.WithUser{})
		return f, task
	}
	for name, made := range map[string]makesTask{
		"with the user":                withUser,
		"with the user, once migrated": migrated,
		"on a round":                   withARound,
		"merged":                       endedAs(Merged, withUser),
	} {
		t.Run(name, func(t *testing.T) {
			f, task := withACommit(made)(t)
			f.deleteBranch(t)
			f.startsDrivers(t)
			f.driveTurns(t, task, takingTurns(t))
			if at := f.originsBranch(t); at != "" {
				t.Errorf("origin has the branch again, at %s; drive.log holds\n%s", at, f.driveLog(t))
			}
		})
	}
}

// lastStep is the step the task's last stepped record puts it in.
func lastStep(t *testing.T, task Task) string {
	t.Helper()
	at, ok := lastDriverRecord(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
	if !ok {
		t.Fatal("the task is in no step")
	}
	return at.Stepped().Step
}

// Commits the branch here dropped come back from origin, which still has them:
// origin's branch holds every commit the branch here has, so crew fast-forwards
// rather than push over origin's.
func TestDriverTakesBackCommitsTheBranchDropped(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{})
	wt := gitRepo{t, task.Worktree()}
	dropped := wt.commit("pushed", "a.txt", "a")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	wt.git("reset", "-q", "--hard", "HEAD~")
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Fatal(err)
	}
	if here := wt.git("rev-parse", "HEAD"); here != dropped {
		t.Errorf("the branch here is at %s, want the commit it dropped, %s", here, dropped)
	}
	if at := f.originsBranch(t); at != dropped {
		t.Errorf("origin's branch is at %s, want the commit it had, %s", at, dropped)
	}
	if b, err := os.ReadFile(filepath.Join(wt.repo, "a.txt")); err != nil || string(b) != "a" {
		t.Errorf("the worktree's a.txt holds %q, %v; want the dropped commit's", b, err)
	}
}

// Commits pushed to origin's branch from elsewhere, on top of the branch here,
// come here, and the worktree with them, whether or not a fetch here has seen
// them already.
func TestDriverTakesCommitsPushedOnTopOfItsBranch(t *testing.T) {
	for name, fetched := range map[string]bool{"not yet fetched here": false, "fetched here": true} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.WithUser{})
			wt := gitRepo{t, task.Worktree()}
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			if fetched {
				wt.git("fetch", "-q", "origin")
			}
			if err := f.driveWith(task, watched(t)); err != nil {
				t.Fatal(err)
			}
			if here := wt.git("rev-parse", "HEAD"); here != f.originsBranch(t) {
				t.Errorf("the branch here is at %s, want origin's, %s", here, f.originsBranch(t))
			}
			if b, err := os.ReadFile(filepath.Join(wt.repo, "theirs.txt")); err != nil || string(b) != "theirs" {
				t.Errorf("the worktree's theirs.txt holds %q, %v; want the commit from elsewhere's", b, err)
			}
		})
	}
}

// Whatever the user's git config asks of git merge, moving the branch up brings
// all of the commit's changes, and leaves uncommitted ones in its way alone.
func TestMoveUpIgnoresTheUsersMergeConfig(t *testing.T) {
	for name, c := range map[string]struct {
		key, value  string
		uncommitted string // what a.txt holds, when it's in the way
	}{
		"a strategy for the branch":   {"branch." + testBranch + ".mergeOptions", "--strategy=ours", ""},
		"a strategy for every branch": {"pull.twohead", "ours", ""},
		"stashing what's in the way":  {"merge.autoStash", "true", "half done"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			wt := gitRepo{t, f.task(t).Worktree()}
			wt.commit("A file", "a.txt", "ours")
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
			f.pushFromElsewhere(t, testBranch, "a.txt", "theirs")
			wt.git("fetch", "-q", "origin")
			wt.git("config", c.key, c.value)
			want := "theirs"
			if c.uncommitted != "" {
				want = c.uncommitted
				if err := os.WriteFile(filepath.Join(wt.repo, "a.txt"), []byte(want), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			err := moveUp(wt.repo, testBranch, f.originsBranch(t))
			if refused := err != nil; refused != (c.uncommitted != "") {
				t.Errorf("moveUp = %v", err)
			}
			if b, err := os.ReadFile(filepath.Join(wt.repo, "a.txt")); err != nil || string(b) != want {
				t.Errorf("a.txt holds %q, %v; want %q", b, err, want)
			}
		})
	}
}

// A branch that's only behind origin's has nothing to push, whether or not it
// has caught up yet: nobody else's commits are in the way.
func TestPushingABranchThatsOnlyBehindOriginsDoesNothing(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	wt := gitRepo{t, task.Worktree()}
	f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
	wt.git("fetch", "-q", "origin")
	theirs := f.originsBranch(t)

	if err := (driver{Crew: f.Crew, task: task}).pushBranch(); err != nil {
		t.Errorf("pushBranch = %v, want nothing to push", err)
	}
	if f.originsBranch(t) != theirs {
		t.Errorf("origin's branch moved from %s to %s", theirs, f.originsBranch(t))
	}
}

// A task given another branch once crew has chosen what to push doesn't take the
// push with it: the commit goes to the branch it was made for.
func TestPushCommitGoesToTheBranchItWasMadeFor(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	wt := gitRepo{t, task.Worktree()}
	started := f.originsBranch(t)
	wt.git("branch", "other")
	wt.git("push", "-q", "origin", "other")
	wt.commit("ours", "ours.txt", "ours")
	ours := wt.git("rev-parse", "HEAD")

	f.set(t, task, "branch", "other")
	if err := (driver{Crew: f.Crew, task: task}).pushCommit(wt.repo, testBranch, ours, started); err != nil {
		t.Fatal(err)
	}
	if at := f.originsBranch(t); at != ours {
		t.Errorf("origin's %s is at %s, want the commit made for it, %s", testBranch, at, ours)
	}
	if at := (gitRepo{t, f.origin}).git("rev-parse", "other"); at != started {
		t.Errorf("origin's other moved to %s, want it left at %s", at, started)
	}
}

// Only a merge pushed from this clone is crew's own: not one GitHub made, nor a
// commit that isn't a merge.
func TestMergePushedHere(t *testing.T) {
	for name, c := range map[string]struct {
		push func(t *testing.T, f testCrew, wt gitRepo)
		want bool
	}{
		"a merge pushed from here": {func(_ *testing.T, _ testCrew, wt gitRepo) {
			wt.git("fetch", "-q", "origin")
			merged := wt.git("commit-tree", "-p", "HEAD", "-p", "origin/main", "-m", "Merge", "origin/main^{tree}")
			wt.git("push", "-q", "origin", merged+":refs/heads/"+testBranch)
		}, true},
		"a merge made on GitHub": {func(t *testing.T, f testCrew, _ gitRepo) { f.updateBranch(t) }, false},
		"another commit pushed from here": {func(_ *testing.T, _ testCrew, wt gitRepo) {
			made := wt.git("commit-tree", "-p", "HEAD", "-m", "Not a merge", "HEAD^{tree}")
			wt.git("push", "-q", "origin", made+":refs/heads/"+testBranch)
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, _, wt := mergingBase(t)
			c.push(t, f, wt)
			wt.git("fetch", "-q", "origin")
			if got := mergePushedHere(wt.repo, testBranch, f.originsBranch(t)); got != c.want {
				t.Errorf("mergePushedHere = %v, want %v", got, c.want)
			}
		})
	}
}

// When origin's branch is at a commit the branch here never held, someone else
// pushed it: crew pushes nothing over it, and says why in drive.log, and the
// steps that don't need origin go on. Each case readies the branch here, after
// it pushed a commit and another clone pushed one on top.
func TestDriverNeverPushesPastSomeoneElsesCommits(t *testing.T) {
	for name, ready := range map[string]func(wt gitRepo){
		"not yet fetched here": func(wt gitRepo) {
			wt.commit("ours", "ours.txt", "ours")
		},
		"fetched here": func(wt gitRepo) {
			wt.commit("ours", "ours.txt", "ours")
			wt.git("fetch", "-q", "origin")
		},
		"after a rebase here": func(wt gitRepo) {
			wt.amend("ours.txt", "rebased")
			wt.git("fetch", "-q", "origin")
		},
	} {
		t.Run(name, func(t *testing.T) {
			uncheckedSplits(t)
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.ProposingSplit{})
			wt := gitRepo{t, task.Worktree()}
			wt.commit("ours, pushed", "ours.txt", "ours")
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
			theirs := f.originsBranch(t)
			ready(wt)
			if err := f.driveWith(task, watched(t, agenttest.Returns(splitNaming(wt.git("rev-parse", "HEAD"))))); err != nil {
				t.Fatal(err)
			}
			if f.originsBranch(t) != theirs {
				t.Errorf("origin's branch moved from the commit pushed from elsewhere, %s, to %s", theirs, f.originsBranch(t))
			}
			if moved := lastStep(t, task); moved != "size-question" {
				t.Errorf("the task is at %s, want the call's move to size-question made", moved)
			}
			if want := "a commit the branch here never held: someone else pushed it"; !strings.Contains(f.driveLog(t), want) {
				t.Errorf("drive.log holds\n%s\nwant %q in it", f.driveLog(t), want)
			}
		})
	}
}

// evidenceRepo makes the project's evidence repo, with a first commit, and
// crew's clone of it. It returns the repo and the clone.
func (f testCrew) evidenceRepo(t *testing.T) (string, gitRepo) {
	t.Helper()
	p, err := f.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	return bareRepo(t, "first", evidenceClone(p))
}

// bareRepo makes a bare repo, with one commit called first on main, and a clone of it at
// clone. It returns the repo and the clone.
func bareRepo(t *testing.T, first, clone string) (string, gitRepo) {
	t.Helper()
	remote := filepath.Join(t.TempDir(), "evidence.git")
	runIn(t, filepath.Dir(remote), "git", "init", "-q", "--bare", "-b", "main", remote)
	runIn(t, filepath.Dir(remote), "git", "clone", "-q", remote, clone)
	cloned := gitRepo{t, clone}
	cloned.commit(first)
	cloned.git("push", "-q", "origin", "HEAD:main")
	return remote, cloned
}

// prText is a return OpeningPR's call can make.
const prText = `{"result":{"title":"Push on exit","objective":"o","risk":"r","revert":"v","notes":""}}`

// openingPRDoes gives OpeningPR, in place of its own reading, one whose work with
// the result is work, and whose move is Opened, into Reviewing. A driver that
// makes the move then stops there (stopsAtReviewing).
func openingPRDoes(t *testing.T, work func(driver) error) {
	t.Helper()
	swapReading(t, func(s worker.OpeningPR) reading {
		return func(b json.RawMessage) (returned, error) {
			got, err := readAs(func(r worker.PRText) stepMove { return stepMove{"Opened", s.Opened(r)} })(b)
			got.work = func(d driver, _ CallEnded) error { return work(d) }
			return got, err
		}
	})
	stopsAtReviewing(t)
}

// stopsAtReviewing has a driver run no reviewer: it stops at Reviewing, with
// cantRunReviewing. It's for a test of how a task comes there.
func stopsAtReviewing(t *testing.T) {
	t.Helper()
	swapReading(t, func(worker.Reviewing) reading { return nil })
}

// listsPRs is a step's work that needs GitHub: it asks gh for the branch's PR.
func listsPRs(d driver) error {
	_, err := d.gh("pr", "list", "--head", testBranch, "--state", "all", "--json", "url", "--jq", ".[0].url // empty")
	return err
}

const cantRunReviewing = "crew can't run " + testTask + "'s step reviewing yet"

// A step's work that needs origin, the evidence repo or GitHub, when git or gh fails, makes no
// move: its call's end, with the result, is committed on its own, and what git
// or gh said goes in drive.log. A wait is nobody's failure: however many
// drivers find it, none refuses the return or makes another call. Once git and
// gh answer, the next driver does the work and makes the move from that
// result. Each case gives the
// step's work, and readies what it needs to fail, returning how to put it
// right.
func TestStepWorkWaitsOnOrigin(t *testing.T) {
	for name, c := range map[string]struct {
		work  func(driver) error
		ready func(t *testing.T, f testCrew, wt gitRepo) (putRight func())
		on    string
		says  string // in drive.log, what git or gh said
	}{
		"git can't reach origin": {
			work: driver.branchOnOrigin,
			ready: func(t *testing.T, f testCrew, wt gitRepo) func() {
				cutOff(wt)
				return func() { f.reconnect(wt) }
			},
			on:   "origin",
			says: "gone",
		},
		"origin refuses the push": {
			work:  driver.branchOnOrigin,
			ready: func(t *testing.T, f testCrew, _ gitRepo) func() { return f.refusePushes(t) },
			on:    "origin",
			says:  "pushes are paused",
		},
		"gh can't reach GitHub": {
			work: listsPRs,
			ready: func(t *testing.T, f testCrew, wt gitRepo) func() {
				f.fakes.gh.Down = true
				return func() { f.fakes.gh.Down = false }
			},
			on:   "GitHub",
			says: "error connecting to api.github.com",
		},
		"someone else merged the base into the branch": {
			work: driver.branchOnOrigin,
			ready: func(t *testing.T, f testCrew, wt gitRepo) func() {
				f.pushFromElsewhere(t, "main", "base.txt", "base")
				f.updateBranch(t)
				return func() {
					wt.git("fetch", "-q", "origin")
					wt.git("merge", "-q", "--no-edit", "origin/"+testBranch)
				}
			},
			on:   "a person",
			says: "a commit the branch here never held",
		},
		"the evidence repo out of reach": {
			work: driver.evidenceOnOrigin,
			ready: func(t *testing.T, f testCrew, wt gitRepo) func() {
				remote, clone := f.evidenceRepo(t)
				clone.commit(testTask+": shot.png", "shot.png", "PNG")
				cutOff(clone)
				return func() { clone.git("remote", "set-url", "origin", remote) }
			},
			on:   "the evidence repo",
			says: "gone",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.OpeningPR{})
			wt := gitRepo{t, task.Worktree()}
			wt.commit("unpushed", "a.txt", "a")
			from, _ := git(f.Home, "rev-parse", "HEAD")
			openingPRDoes(t, c.work)
			putRight := c.ready(t, f, wt)
			a := watched(t, agenttest.Returns(prText))

			for range maxTries + 1 {
				if err := f.driveWith(task, a); err != nil {
					t.Fatalf("a driver whose step waits = %v, want no failure", err)
				}
			}
			if commits := f.recordCommits(t, task, from); !slices.Equal(commits, []string{"called ", "call_ended "}) {
				t.Errorf("the ledger commits added %q, want the call and its end, each on its own", commits)
			}
			records := recordsAfter(t, task, 1)
			if end := records[len(records)-1].CallEnded(); end == nil || end.Outcome != callReturned || string(end.Result) != prText {
				t.Errorf("the call's end is %+v, want it returned, with its result", records[len(records)-1])
			}
			if log := f.driveLog(t); !strings.Contains(log, "opening-pr waits on "+c.on+": ") || !strings.Contains(log, c.says) {
				t.Errorf("drive.log holds\n%s\nwant opening-pr's wait, with %q in it", log, c.says)
			}

			putRight()
			if err := f.driveWith(task, a); err == nil || err.Error() != cantRunReviewing {
				t.Errorf("the next driver = %v, want the move into reviewing made, then %q", err, cantRunReviewing)
			}
			if len(a.started) != 1 {
				t.Errorf("the drivers started %d calls, want the one whose return waited", len(a.started))
			}
			if commits := f.recordCommits(t, task, from); !slices.Equal(commits, []string{"called ", "call_ended ", "stepped "}) {
				t.Errorf("the ledger commits added %q, want the move made last, with no record but its own", commits)
			}
		})
	}
}

// A return that waits on GitHub is still taken, with no new call, when the user
// stops the task meanwhile and releases it. It needs no checkout, so it's taken
// wherever the worktree is by then.
func TestDriverTakesAKeptReturnAfterAStop(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.OpeningPR{})
	openingPRDoes(t, listsPRs)
	a := watched(t, agenttest.Returns(prText))
	f.fakes.gh.Down = true
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	f.stopAndRelease(t, task, a)
	f.fakes.gh.Down = false
	wt := gitRepo{t, task.Worktree()}
	wt.git("switch", "-q", "--detach")

	want := offBranchSays(wt.repo, "no branch")
	if err := f.driveWith(task, a); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the driver = %v, want it stopped with %s", err, want)
	}
	if at := lastStep(t, task); at != "reviewing" {
		t.Errorf("the task is at %s, want the move into reviewing made first", at)
	}
	if len(a.started) != 1 {
		t.Errorf("the drivers started %d calls, want the one whose return waited", len(a.started))
	}
}

// A fetch moves or drops the branches of the clone every task shares. Where a
// child's own commits start on its parent's can be read only before it does, so
// crew records that first, but not over a restack that's still open.
func TestFetchNotesWhereEachChildStartsFirst(t *testing.T) {
	for name, c := range map[string]struct {
		change     func(origin gitRepo) // what happens to the parent's branch on origin
		restacking bool
	}{
		"a parent's branch that's deleted":   {func(o gitRepo) { o.git("branch", "-D", parentBranch) }, false},
		"a parent's branch that's rewritten": {func(o gitRepo) { o.git("branch", "-f", parentBranch, "main") }, false},
		"a parent's branch that's replaced by one under its name": {func(o gitRepo) {
			o.git("branch", "-D", parentBranch)
			o.git("branch", parentBranch+"/again", "main")
		}, false},
		"a child being restacked": {func(o gitRepo) { o.git("branch", "-D", parentBranch) }, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			origin, here := gitRepo{t, f.origin}, gitRepo{t, f.repo}
			start := origin.git("rev-parse", "main")
			origin.git("branch", parentBranch, "main")
			f.pushFromElsewhere(t, parentBranch, "parent.go", "package a // the parent's\n")
			here.git("fetch", "-q", "origin")
			parentTip := here.git("rev-parse", "origin/"+parentBranch)
			here.git("branch", "agent/child", parentTip)
			reportTask(t, f.Crew, "p", parentTask, false, "project: p", "status: pr-open", "base: main", "branch: "+parentBranch)
			child := reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: working", "base: "+parentBranch, "branch: agent/child", "base_sha: "+start)
			want := parentTip
			if c.restacking {
				want = start
				add(t, child, Record{By: byCrewDrive, Payload: &Restack{Reason: parentTask + " moved", Branch: "agent/child", From: parentTip, Base: parentBranch, Cut: start, Onto: parentTip, NewBase: parentBranch}})
			}
			c.change(origin)

			another := driver{Crew: f.Crew, task: f.task(t)}
			if err := another.fetch(); err != nil {
				t.Fatalf("fetch: %v", err)
			}
			if got := child.Get("base_sha"); got != want {
				t.Errorf("the child's base_sha is %s, want %s", got, want)
			}
			refs := "--format=%(refname:lstrip=1) %(objectname)"
			theirs := strings.ReplaceAll(origin.git("for-each-ref", refs, "refs/heads/"+parentBranch), "heads/", "origin/")
			ours := strings.ReplaceAll(here.git("for-each-ref", refs, "refs/remotes/origin/"+parentBranch), "remotes/", "")
			if ours != theirs {
				t.Errorf("the clone has origin's branches at\n%s\nwant\n%s", ours, theirs)
			}
		})
	}
}
