package main

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// kill is a crew killed at one point of a restack. From then on it writes nothing
// to the ledger, checks nothing out in the task's worktree, and neither origin
// nor GitHub hears from it. The Go
// code runs on to its end, so kill keeps it from doing what a killed crew can't.
type kill struct {
	f    testCrew
	t    *testing.T
	dead bool
}

// killAt has crew killed at the write that puts text in a ledger file: just
// before it lands, or just after, when landed, before the ledger's commit.
func (f testCrew) killAt(t *testing.T, text string, landed bool) *kill {
	return f.killWhen(t, func(write string) bool { return strings.Contains(write, text) }, landed)
}

// killWhen is killAt for the first write that due is true of, given what's written.
func (f testCrew) killWhen(t *testing.T, due func(write string) bool, landed bool) *kill {
	k := &kill{f: f, t: t}
	t.Cleanup(func() { rename = os.Rename })
	rename = func(old, new string) error {
		if b, err := os.ReadFile(old); !k.dead && err == nil && due(string(b)) {
			if landed {
				if err := os.Rename(old, new); err != nil {
					return err
				}
			}
			k.now()
			if landed {
				return nil
			}
		}
		if k.dead {
			return errors.New("crew was killed")
		}
		return os.Rename(old, new)
	}
	return k
}

// now kills crew.
func (k *kill) now() {
	k.dead = true
	wt := gitRepo{k.t, k.f.worktree()}
	cutOff(wt)
	lockIndex(k.t, wt)
	k.f.fakes.change(func() { k.f.fakes.gh.Down = true })
	if err := os.WriteFile(k.ledgerLock(), nil, 0o644); err != nil {
		k.t.Error(err)
	}
}

// ledgerLock is git's own lock on the ledger's index: while it's there, nothing
// is committed.
func (k *kill) ledgerLock() string { return filepath.Join(k.f.Home, ".git", "index.lock") }

// drive drives the task until crew is killed, before any call starts, then
// clears the way for the next driver.
func (k *kill) drive(task Task) {
	k.t.Helper()
	a := watched(k.t)
	k.f.driveWith(task, a)
	if !k.dead || len(a.started) != 0 {
		k.t.Fatalf("crew was killed: %v, after %d call(s); want it killed before any", k.dead, len(a.started))
	}
	k.clear()
}

// restack runs crew restack until crew is killed, then clears the way for the
// next command.
func (k *kill) restack() {
	k.t.Helper()
	if err := k.f.restack(); !k.dead {
		k.t.Fatalf("crew restack ended with %v, want it killed first", err)
	}
	k.clear()
}

// clear puts back what the kill took out of crew's reach.
func (k *kill) clear() {
	k.t.Helper()
	rename = os.Rename
	k.f.fakes.onRun = nil
	wt := gitRepo{k.t, k.f.worktree()}
	k.f.reconnect(wt)
	k.f.fakes.gh.Down = false
	for _, lock := range []string{k.ledgerLock(), indexLock(wt)} {
		if err := os.Remove(lock); err != nil {
			k.t.Fatal(err)
		}
	}
}

// A baseCheckStop is a point crew can be killed at in a base check that rebases
// the branch onto onto, for base.
type baseCheckStop struct {
	name string
	stop func(t *testing.T, f testCrew, task Task, onto, base string)
	// rebased: the branch here had moved by then.
	rebased bool
	// onlyRetargets: only a check that retargets the PR gets there.
	onlyRetargets bool
	others        otherMoves
}

// otherMoves says whether a stop is tested with the ways a parent moves that not
// every stop gets (see movesAround). In each table one stop has them whose rebase
// is still to be made, and one whose rebase has to be kept.
type otherMoves int

const (
	noOtherMoves otherMoves = iota
	allOtherMoves
	allOtherMovesAwayFirst // the check after each finds origin away first
)

// killedAtWrite is a stop just before the write that puts text in a ledger file,
// where ONTO is the commit the branch is rebased onto.
func killedAtWrite(text string) func(*testing.T, testCrew, Task, string, string) {
	return func(t *testing.T, f testCrew, task Task, onto, _ string) {
		f.killAt(t, strings.ReplaceAll(text, "ONTO", onto), false).drive(task)
	}
}

// killedAfterWrite is a stop just after the write that puts text in a ledger file.
func killedAfterWrite(text string) func(*testing.T, testCrew, Task, string, string) {
	return func(t *testing.T, f testCrew, task Task, _, _ string) { f.killAt(t, text, true).drive(task) }
}

// killedAtPREdit kills the driver at its gh pr edit. A driver that makes none is
// killed just before it writes text to a ledger file.
func killedAtPREdit(text string) func(*testing.T, testCrew, Task, string, string) {
	return func(t *testing.T, f testCrew, task Task, _, _ string) {
		k := f.killAt(t, text, false)
		f.whileRuns([]string{"gh", "pr", "edit"}, k.now)
		k.drive(task)
	}
}

var baseCheckStops = []baseCheckStop{
	{name: "before the rebase", others: allOtherMoves, stop: killedAfterWrite(`"restack":{`)},
	{name: "during the rebase", stop: func(t *testing.T, f testCrew, task Task, onto, _ string) {
		f.stopDuringRebase(t, onto, func() { f.driveWith(task, watched(t)) })
	}},
	{name: "before its rebase was on record", stop: killedAtWrite(`"rebased":{`)},
	{name: "once its rebase was on record, before the branch moved", stop: killedAfterWrite(`"rebased":{`)},
	{name: "before the base was recorded", rebased: true, others: allOtherMovesAwayFirst, stop: killedAtWrite("\nbase_sha: ONTO\n")},
	{name: "before the rebase's end was recorded", rebased: true, stop: killedAtWrite(`"restack_ended"`)},
	{name: "after the push", rebased: true, stop: killedAtPREdit(`"called"`)},
	{name: "after the retarget", rebased: true, onlyRetargets: true, stop: killedAtWrite("\npr_base: main\n")},
}

// A stoppedMove is how a parent moves around a stop: before it, and perhaps
// again after it, before the next base check.
type stoppedMove struct {
	name   string
	before func(t *testing.T, f testCrew) (onto, base string)
	after  func(t *testing.T, f testCrew) (onto, base string) // nil when it doesn't
	// away: that check finds origin and GitHub away, before one that finds both.
	away bool
}

// movesAround are the ways to move the parent around a stop. At every stop it merges,
// which origin answers for, or it moves before the stop and merges after it, with
// origin away first. The stop's others are the rest.
func movesAround(others otherMoves) []stoppedMove {
	getsCommits, merges := parentMoves[0], parentMoves[1]
	moves := []stoppedMove{
		{name: merges.name, before: merges.move},
		{"a parent that moved, and merged after the stop, away first", getsCommits.move, func(t *testing.T, f testCrew) (string, string) {
			f.pushFromElsewhere(t, "main", "parent3.go", "package a // the parent's third\n")
			return merges.move(t, f)
		}, true},
	}
	if others == noOtherMoves {
		return moves
	}
	awayFirst := others == allOtherMovesAwayFirst
	for _, m := range allParentMoves {
		if m.name == merges.name {
			continue
		}
		name := m.name
		if awayFirst {
			name += ", away first"
		}
		moves = append(moves, stoppedMove{name: name, before: m.move, away: awayFirst})
	}
	return moves
}

// restacksDue is what a task whose base was old has recorded once a restack onto
// onto was stopped, m was through, and the next base check was made: how many
// restacks, and the bases before its last. made says the stopped restack's
// rebase had been made.
func (m stoppedMove) restacksDue(made bool, onto, old string) (restacks int, earlier string) {
	switch {
	case !made: // the stopped one is given up, and another made
		return 2, old
	case m.after != nil: // it's kept, and the parent's next move takes another
		return 2, onto + " " + old
	}
	return 1, old
}

// Wherever crew was killed in a base check, the next one leaves what a check that
// was never stopped leaves: the branch moved once for each move of the parent's,
// with the task's own commits alone, here and on origin; the base and the PR to
// match; and no restack open. With origin away, the step starts all the same.
func TestBaseCheckFinishesOneThatWasKilled(t *testing.T) {
	for _, s := range baseCheckStops {
		for _, m := range movesAround(s.others) {
			if s.onlyRetargets && m.after != nil {
				continue // the parent only gets commits before the stop, so the PR keeps its base
			}
			t.Run(s.name+", "+m.name, func(t *testing.T) {
				f, task := baseCheckedTask(t, true)
				old := task.Get("base_sha")
				onto, base := m.before(t, f)
				f.enter(t, task, worker.Observing{})
				s.stop(t, f, task, onto, base)
				moved := gitRepo{t, f.repo}.git("rev-parse", testBranch)
				began, earlier := m.restacksDue(s.rebased, onto, old)
				if m.after != nil {
					onto, base = m.after(t, f)
				}

				if m.away {
					comeBack := f.goAway(t)
					if to := f.driveOn(t, task); to != "observing" {
						t.Fatalf("with origin away, the driver came to the work of %q, want observing", to)
					}
					comeBack()
					f.enter(t, task, worker.Observing{})
				}
				if to := f.driveOn(t, task); to != "observing" {
					t.Fatalf("the driver came to the work of %q, want observing", to)
				}
				f.wantOn(t, task, onto, base, earlier, began)
				f.wantOnOrigin(t, base)
				if at := (gitRepo{t, f.repo}).git("rev-parse", testBranch); s.rebased && m.after == nil && at != moved {
					t.Errorf("the branch moved again, to %s from %s", at, moved)
				}
			})
		}
	}
}

// crew restack --finish settles a base check's restack as the next base check would,
// though the task isn't with the user: a rebase the branch here holds is kept, with
// its base recorded, though origin has never had it. With none made, the task stays
// as it was and the restack due. It starts no driver. The next one does what's left:
// the push, or the whole restack.
func TestCrewRestackSettlesABaseCheckThatWasKilled(t *testing.T) {
	for _, s := range baseCheckStops[2:5] { // around the rebase going on record, and once the branch moved
		t.Run(s.name, func(t *testing.T) {
			started := recordSteps(t)
			f, task := baseCheckedTask(t, true)
			old := task.Get("base_sha")
			onto, base := parentMoves[1].move(t, f)
			f.enter(t, task, worker.Observing{})
			before := f.branchState(t)
			s.stop(t, f, task, onto, base)
			began, _ := stoppedMove{}.restacksDue(s.rebased, onto, old)

			if err := cmdRestack(f.Crew, []string{testTask, "--finish"}); err != nil {
				t.Fatalf("restack --finish: %v", err)
			}
			if ran := started(); len(ran) > 0 {
				t.Errorf("crew restack --finish started %q, want nothing", ran)
			}
			if s.rebased {
				f.wantOn(t, task, onto, base, old, began)
			} else {
				f.wantUntouched(t, task, before)
				f.wantDue(t, task, parentTask+" merged", old)
			}

			if to := f.driveOn(t, task); to != "observing" {
				t.Fatalf("the driver came to the work of %q, want observing", to)
			}
			f.wantOn(t, task, onto, base, old, began)
			f.wantOnOrigin(t, base)
		})
	}
}

// Stopped anywhere, crew restack leaves its rebase here, on origin or nowhere.
// The next base check keeps the one that was made, or makes one, and origin
// never gets a second for the same move of the parent's. When only origin can
// say, no step starts until it does, even if this clone's view of origin is
// older than the push.
func TestBaseCheckFinishesARestackThatWasStopped(t *testing.T) {
	for _, s := range crewRestackStops {
		for _, m := range movesAround(s.others) {
			t.Run(s.name+", "+m.name, func(t *testing.T) {
				f, task := baseCheckedTask(t, true)
				wt := gitRepo{t, f.worktree()}
				old, was := task.Get("base_sha"), wt.git("rev-parse", "HEAD")
				onto, base := m.before(t, f)
				f.workers("done", false)
				s.stop(t, f, onto)
				f.enter(t, task, worker.Observing{})
				pushes := countPushes(t, f)
				began, earlier := m.restacksDue(s.pushes == 0, onto, old)
				if m.after != nil {
					onto, base = m.after(t, f)
				}

				if m.away {
					comeBack := f.goAway(t)
					wt.git("update-ref", "refs/remotes/origin/"+testBranch, was)
					to, want := f.driveOn(t, task), ""
					if !s.asksOrigin {
						want = "observing"
					}
					if to != want {
						t.Fatalf("with origin away, the driver came to the work of %q, want %q", to, want)
					}
					if waits := "can't see whether origin has its rebase"; s.asksOrigin && !strings.Contains(f.driveLog(t), waits) {
						t.Errorf("drive.log doesn't say crew %s:\n%s", waits, f.driveLog(t))
					}
					comeBack()
					f.enter(t, task, worker.Observing{})
				}
				if to := f.driveOn(t, task); to != "observing" {
					t.Fatalf("the driver came to the work of %q, want observing", to)
				}
				f.wantOn(t, task, onto, base, earlier, began)
				f.wantOnOrigin(t, base)
				if n, want := pushes(), began-1; n != want { // origin had the first, or never gets it
					t.Errorf("crew pushed %d time(s), want %d", n, want)
				}
			})
		}
	}
}

// A move out of the step is made once, whether crew was killed before it was
// written or before it was committed, and leaves the branch as it was.
func TestBaseCheckMovesOnceWhenItWasKilled(t *testing.T) {
	for when, landed := range map[string]bool{"before the move was written": false, "before its commit": true} {
		t.Run(when, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			conflictingParent(t, f)
			parentGetsCommits(t, f)
			before := f.branchState(t)
			f.enter(t, task, worker.Observing{})
			f.killAt(t, `"Conflicted"`, landed).drive(task)
			if to := f.driveOn(t, task); to != "resolving" {
				t.Fatalf("the driver came to the work of %q, want resolving", to)
			}
			f.wantUntouched(t, task, before)
			wantOneMove(t, task, "Conflicted")
		})
	}
}

// The lead is asked about an abandoned parent once, wherever crew was killed.
func TestBaseCheckAsksOnceWhenItWasKilled(t *testing.T) {
	for name, c := range map[string]struct {
		text   string
		landed bool
	}{
		"before the question was written": {`"AskedBase"`, false},
		"before its commit":               {`"AskedBase"`, true},
		"before it was listed":            {"- [ ] ", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			before := f.branchState(t)
			if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
				t.Fatal(err)
			}
			f.enter(t, task, worker.Observing{})
			f.killAt(t, c.text, c.landed).drive(task)
			if to := f.driveOn(t, task); to != "" {
				t.Fatalf("the driver came to the work of %q, want it to wait on the lead", to)
			}
			if open, err := task.OpenQuestions(); err != nil || len(open) != 1 {
				t.Errorf("the open questions are %+v (%v), want one", open, err)
			}
			f.wantUntouched(t, task, before)
			wantOneMove(t, task, "AskedBase")
		})
	}
}

// wantOneMove checks that the task's records hold the move named once.
func wantOneMove(t *testing.T, task Task, name string) {
	t.Helper()
	made := slices.DeleteFunc(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() == nil || r.Stepped().Move != name })
	if len(made) != 1 {
		t.Errorf("the task made the move %s %d times, want once", name, len(made))
	}
}

// A restack stopped before a step's call runs again is settled first, since
// the call works in the worktree the restack left.
func TestDriverSettlesARestackBeforeACallRunsAgain(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.wantStarts(t, task, worker.Observing{})
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
	old := task.Get("base_sha")
	if to := f.driveOn(t, task); to != "observing" {
		t.Fatalf("the driver came to the work of %q, want observing", to)
	}
	f.wantOn(t, task, onto, base, old, 1)
}

// When crew can't put the worktree back on the branch, or can't without losing
// commits, or can't record that it did, no step starts, and the driver says why.
func TestDriverStopsWhenItCantSettleARestack(t *testing.T) {
	for name, c := range map[string]struct {
		stop int // of restackStops
		then func(t *testing.T, wt gitRepo)
		says string
	}{
		"git can't switch to the branch": {1, lockIndex,
			"couldn't check " + testBranch + " out again: read git status in <worktree>"},
		"git can't move the branch to origin's rebase": {2, lockIndex,
			"couldn't move " + testBranch + " here to origin's: read git status in <worktree>"},
		"the task's new base can't be written": {3, func(t *testing.T, _ gitRepo) { failWrites(t, "earlier_base_shas: ") },
			"couldn't record its base: "},
		"the restack's end can't be written": {3, func(t *testing.T, _ gitRepo) { failWrites(t, "restack_ended") },
			"couldn't record how " + testTask + "'s restack ended: "},
		"the branch here has commits origin's rebase lacks": {2, func(t *testing.T, wt gitRepo) {
			wt.git("switch", "-q", testBranch)
			wt.commit("since", "since.go", "package a // since\n")
		}, testBranch + " here has commits made since: in <worktree>"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			onto, base := parentMoves[0].move(t, f)
			f.enter(t, task, worker.Observing{})
			f.stoppedRestack(t, task, onto, base, restackStops[c.stop].stop)
			c.then(t, gitRepo{t, f.worktree()})
			before := f.branchState(t)

			a := watched(t)
			err := f.driveWith(task, a)
			if want := strings.ReplaceAll(c.says, "<worktree>", f.worktree()); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("the driver says %v, want %q in it", err, want)
			}
			if at := lastStep(t, task); len(a.started) != 0 || at != "observing" {
				t.Errorf("the driver started %d call(s), and the task is at %s; want none, at observing", len(a.started), at)
			}
			if after := f.branchState(t); after != before {
				t.Errorf("the driver changed the branch or worktree to\n%s\nfrom\n%s", after, before)
			}
			if !task.restacking() {
				t.Error("the restack was ended, want it left for the next base check")
			}
		})
	}
}

// A machine that no longer runs the crew leaves the stopped restack as it is.
func TestDriverSettlesNoRestackOnAMachineThatOnlyReads(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	onto, base := parentMoves[0].move(t, f)
	f.enter(t, task, worker.Observing{})
	f.stoppedRestackBy(t, task, byCrewDrive, onto, base, restackStops[0].stop)
	writeFile(t, f.Crew, "laptop\n", "host")
	if err := f.driveWith(task, watched(t)); err == nil || !strings.HasPrefix(err.Error(), "crew runs on laptop") {
		t.Errorf("the driver says %v, want that crew runs on laptop", err)
	}
	if !isDir((gitRepo{t, f.worktree()}).git("rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")) {
		t.Error("the rebase crew was stopped in is gone")
	}
}

// A branch that merged its new base in holds the commit it's to be rebased onto
// before any rebase: one crew was stopped before is still made.
func TestBaseCheckMakesTheRebaseOfABranchThatMergedItsNewBase(t *testing.T) {
	for _, by := range []string{byCrewDrive, "crew restack"} {
		t.Run(by, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			f.workers("done", false)
			old := task.Get("base_sha")
			onto, base := parentMoves[1].move(t, f)
			f.mergeMainIn(t)
			f.enter(t, task, worker.Observing{})
			f.stoppedRestackBy(t, task, by, onto, base, func(*testing.T, gitRepo, string, string) string { return "" })
			if to := f.driveOn(t, task); to != "observing" {
				t.Fatalf("the driver came to the work of %q, want observing", to)
			}
			f.wantOn(t, task, onto, base, old, 2)
			f.wantOnOrigin(t, base)
		})
	}
}

// A stopped restack is settled only in the task's own worktree. While the task
// file names another, no step starts and nothing changes in either: a rebase in
// the other isn't crew's to abort.
func TestDriverSettlesNoRestackWhileTheTaskNamesAnotherWorktree(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	old := task.Get("base_sha")
	onto, base := parentMoves[0].move(t, f)
	f.enter(t, task, worker.Observing{})
	f.stoppedRestackBy(t, task, byCrewDrive, onto, base, restackStops[0].stop)
	elsewhere := gitRepo{t, filepath.Join(t.TempDir(), "elsewhere")}
	gitRepo{t, f.repo}.git("worktree", "add", "-q", "-b", "elsewhere", elsewhere.repo, testBranch)
	restackStops[0].stop(t, elsewhere, onto, "HEAD~1")
	f.set(t, task, "worktree", elsewhere.repo)

	a := watched(t)
	err := f.driveWith(task, a)
	if want := "only in the task's own worktree, " + f.worktree(); err == nil || !strings.Contains(err.Error(), want) || len(a.started) != 0 {
		t.Errorf("the driver says %v, after %d call(s); want %q in it, and none", err, len(a.started), want)
	}
	for _, wt := range []gitRepo{{t, f.worktree()}, elsewhere} {
		if !isDir(wt.git("rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")) {
			t.Errorf("the rebase in %s is gone", wt.repo)
		}
	}

	f.set(t, task, "worktree", f.worktree())
	if to := f.driveOn(t, task); to != "observing" {
		t.Fatalf("with its worktree named again, the driver came to the work of %q, want observing", to)
	}
	f.wantOn(t, task, onto, base, old, 2)
}

// A settled restack is recorded as crew would have ended it: pushed, when crew
// restack's rebase reached origin, whatever was committed since; with no push,
// when it didn't, when none was made, or when a base check made it.
func TestBaseCheckRecordsWhetherAStoppedRestackWasPushed(t *testing.T) {
	for name, c := range map[string]struct {
		by     string
		stop   int // of restackStops
		pushed bool
	}{
		"crew restack's": {"crew restack", 3, true},
		"crew restack's, never made, of a branch that merged its new base": {"crew restack", 0, false},
		"crew restack's, only on the branch here":                          {"crew restack", 1, false},
		"a base check's": {byCrewDrive, 3, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			f.workers("done", false)
			onto, base := parentMoves[1].move(t, f)
			wt := gitRepo{t, f.worktree()}
			if c.stop == 0 {
				wt.git("fetch", "-q", "origin")
				wt.git("merge", "-q", "--no-edit", "origin/main")
			}
			f.enter(t, task, worker.Observing{})
			f.stoppedRestackBy(t, task, c.by, onto, base, restackStops[c.stop].stop)
			stopped, _ := openRestack(recordsAfter(t, task, 0))
			if c.stop == 1 {
				wt.git("switch", "-q", "-C", testBranch)
				defer f.goAway(t)() // or the driver pushes the rebase first
			}
			if c.stop == 3 {
				wt.commit("since", "since.go", "package a // since\n")
				defer f.goAway(t)() // or the driver pushes that commit first
			}
			f.driveOn(t, task)
			ended, ok := newest(recordsAfter(t, task, 0), func(r Record) bool {
				return r.RestackEnded() != nil && r.RestackEnded().Restack == stopped.ID
			})
			if !ok || ended.RestackEnded().Pushed != c.pushed {
				t.Errorf("the stopped restack ended: %v, as %+v; want it ended, with pushed %v", ok, ended.RestackEnded(), c.pushed)
			}
		})
	}
}

// A task given another base once crew was stopped keeps it, and its branch goes
// to be moved there from where the stopped rebase left the task's own commits.
func TestBaseCheckKeepsABaseSetAfterItWasKilled(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	gitRepo{t, f.repo}.git("push", "-q", "origin", "main:refs/heads/release")
	onto, _ := parentMoves[0].move(t, f)
	f.enter(t, task, worker.Observing{})
	f.killAt(t, "\nbase_sha: "+onto+"\n", false).drive(task)
	f.set(t, task, "base", "release")
	f.wantToBeSettled(t, task, "the task's base is release now, and the branch doesn't start there: move it, keeping only the task's own commits, the ones after "+onto)
	if task.Base() != "release" {
		t.Errorf("the task's base is %s, want release, as it was set", task.Base())
	}
	restacks(t, task) // none left open
}

// A stopped rebase of a branch the task has left says nothing of where its
// new branch starts.
func TestBaseCheckRecordsNoBaseForABranchTheTaskLeft(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	gitRepo{t, f.repo}.git("branch", "other", testBranch)
	old := task.Get("base_sha")
	onto, _ := parentMoves[1].move(t, f)
	f.enter(t, task, worker.Observing{})
	f.killAt(t, "\nbase_sha: "+onto+"\n", false).drive(task)
	f.set(t, task, "branch", "other")
	if to := f.driveOn(t, task); to != "resolving" {
		t.Errorf("the driver came to the work of %q, want resolving", to)
	}
	if base, at := task.Base(), task.Get("base_sha"); base != parentBranch || at != old {
		t.Errorf("the task's base is %s at %s, want %s at %s, where its new branch starts", base, at, parentBranch, old)
	}
	restacks(t, task) // none left open
}

// awayFromItsBranch is where the worktree of a task may be after a stopped restack,
// other than on the task's branch.
var awayFromItsBranch = map[string]func(t *testing.T, f testCrew){
	"with its folder gone": func(t *testing.T, f testCrew) { f.losesItsFolder(t) },
	"on no branch": func(t *testing.T, f testCrew) {
		if wt := f.worktree(); !detached(wt) {
			gitRepo{t, wt}.git("switch", "-q", "--detach")
		}
	},
}

// A restack crew was stopped in is finished as its record says, once the worktree is
// back: both branches end at the commit it made when either had it, and the restack is
// made again when neither did.
func TestDriverFinishesAStoppedRestackByItsRecord(t *testing.T) {
	for name, c := range map[string]struct {
		stop  func(t *testing.T, wt gitRepo, onto, cut string) (rebased string)
		again bool   // no branch had the rebase, so it's made again
		only  string // who began the restack, when only one can have
		noPR  bool   // the task has no PR yet
	}{
		"none on record":          {stop: restackStops[0].stop, again: true},
		"on record, on no branch": {stop: restackStops[1].stop, again: true},
		"on record, on no branch, and origin never had the task's": {stop: func(t *testing.T, wt gitRepo, onto, cut string) string {
			wt.git("push", "-q", "origin", ":"+testBranch)
			return restackStops[1].stop(t, wt, onto, cut)
		}, again: true, only: byCrewDrive, noPR: true},
		"on origin's branch": {stop: restackStops[2].stop},
		"on both branches":   {stop: restackStops[3].stop},
		"on origin's branch, and the one here was moved back off it": {stop: func(t *testing.T, wt gitRepo, onto, cut string) string {
			from := wt.git("rev-parse", testBranch)
			made := restackStops[2].stop(t, wt, onto, cut)
			wt.git("update-ref", "refs/heads/"+testBranch, made)
			wt.git("update-ref", "refs/heads/"+testBranch, from)
			return made
		}},
		"on the branch here": {stop: func(t *testing.T, wt gitRepo, onto, cut string) string {
			made := restackStops[1].stop(t, wt, onto, cut)
			wt.git("switch", "-q", "-C", testBranch)
			return made
		}},
		"on the branch here, and origin's was behind": {stop: func(t *testing.T, wt gitRepo, onto, cut string) string {
			wt.git("push", "-q", "--force", "origin", testBranch+"~1:"+testBranch)
			made := restackStops[1].stop(t, wt, onto, cut)
			wt.git("switch", "-q", "-C", testBranch)
			return made
		}},
	} {
		for _, by := range []string{"crew restack", byCrewDrive} {
			if c.only != "" && by != c.only {
				continue
			}
			for where, leave := range awayFromItsBranch {
				t.Run(fmt.Sprintf("%s, by %s, %s", name, by, where), func(t *testing.T) {
					f, task := baseCheckedTask(t, !c.noPR)
					old := task.Get("base_sha")
					onto, base := parentMoves[1].move(t, f)
					var made string
					f.stoppedRestackBy(t, task, by, onto, base, func(t *testing.T, wt gitRepo, onto, cut string) string {
						made = c.stop(t, wt, onto, cut)
						return made
					})
					leave(t, f)
					f.enter(t, task, worker.Observing{})

					if to := f.driveOn(t, task); to != "observing" {
						t.Fatalf("the driver came to the work of %q, want observing; drive.log holds\n%s", to, f.driveLog(t))
					}
					began := 1
					if c.again {
						began = 2
					}
					f.wantOn(t, task, onto, base, old, began)
					f.wantOnOrigin(t, base)
					if at := f.originsBranch(t); !c.again && at != made {
						t.Errorf("the branches are at %s, want the rebase on record, %s", at, made)
					}
				})
			}
		}
	}
}

// A stopped restack whose record doesn't say where the branches are waits for a
// person, with neither of them moved, and says what to do.
func TestDriverLeavesAStoppedRestackItsRecordDoesntExplain(t *testing.T) {
	missing := strings.Repeat("1", 40)
	for name, c := range map[string]struct {
		rebased string // the commit on record for the rebase, when it isn't the one made
		then    func(t *testing.T, f testCrew, task Task)
		says    string
		lost    bool   // the task's branch is nowhere, which the command can't settle
		only    string // who began the restack, when the driver finishes the other's
	}{
		"of another branch": {then: func(t *testing.T, f testCrew, task Task) {
			gitRepo{t, f.repo}.git("branch", "renamed", testBranch)
			f.set(t, task, "branch", "renamed")
		}, says: "the task's branch is renamed now"},
		"with a commit since on the branch here": {then: func(t *testing.T, f testCrew, _ Task) {
			clone := gitRepo{t, f.repo}
			since := clone.git("commit-tree", "-p", testBranch, "-m", "since", testBranch+"^{tree}")
			clone.git("update-ref", "refs/heads/"+testBranch, since)
		}, says: testBranch + " here is at "},
		"with a commit since on origin's branch": {then: func(t *testing.T, f testCrew, _ Task) {
			f.pushFromElsewhere(t, testBranch, "since.go", "package a // since\n")
		}, says: "origin's " + testBranch + " is at "},
		"with its branch gone from origin": {then: func(t *testing.T, f testCrew, _ Task) {
			gitRepo{t, f.repo}.git("push", "-q", "origin", ":"+testBranch)
		}, says: "origin's " + testBranch + " is at no commit", only: "crew restack"},
		"with a rebase this machine doesn't have": {rebased: missing, says: "it made " + missing},
		"with its branch neither here nor on origin": {then: func(t *testing.T, f testCrew, _ Task) {
			gitRepo{t, f.worktree()}.git("switch", "-q", "--detach")
			gitRepo{t, f.repo}.git("update-ref", "-d", "refs/heads/"+testBranch)
			gitRepo{t, f.origin}.git("update-ref", "-d", "refs/heads/"+testBranch)
		}, says: "The task's branch, " + testBranch + ", is neither here nor on origin", lost: true},
		"of another branch, with the task's neither here nor on origin": {then: func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "branch", "renamed")
		}, says: "The task's branch, renamed, is neither here nor on origin", lost: true},
	} {
		for _, by := range []string{"crew restack", byCrewDrive} {
			if c.only != "" && by != c.only {
				continue
			}
			for where, leave := range awayFromItsBranch {
				t.Run(fmt.Sprintf("%s, by %s, %s", name, by, where), func(t *testing.T) {
					f, task := baseCheckedTask(t, true)
					onto, base := parentMoves[1].move(t, f)
					advises := "run crew restack " + task.ID() + " --finish"
					if c.lost {
						advises = "restack of " + testBranch + ", which it found at " + (gitRepo{t, f.repo}).git("rev-parse", testBranch)
					}
					f.stoppedRestackBy(t, task, by, onto, base, func(t *testing.T, wt gitRepo, onto, cut string) string {
						return cmp.Or(c.rebased, restackStops[1].stop(t, wt, onto, cut))
					})
					if c.then != nil {
						c.then(t, f, task)
					}
					leave(t, f)
					f.enter(t, task, worker.Observing{})
					tip := func() string {
						at, _ := git(f.repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+testBranch)
						return at
					}
					here, origins, pushes := tip(), f.originsBranch(t), countPushes(t, f)

					a := f.drives(t, task)
					if at := tip(); at != here || f.originsBranch(t) != origins || pushes() > 0 {
						t.Errorf("the branch is at %s here and %s on origin after %d pushes, want it left at %s and %s", at, f.originsBranch(t), pushes(), here, origins)
					}
					if len(a.started) > 0 {
						t.Error("a call started, want none until a person settles the restack")
					}
					if log := f.driveLog(t); !strings.Contains(log, "waits on a person: ") || !strings.Contains(log, c.says) {
						t.Errorf("drive.log holds\n%s\nwant it to wait on a person, and say %q", log, c.says)
					} else if !strings.Contains(log, advises) {
						t.Errorf("drive.log holds\n%s\nwant it to say %q", log, advises)
					}
				})
			}
		}
	}
}
