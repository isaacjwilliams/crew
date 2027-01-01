package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// baseCheckedTask is handedOverOnAParent's task, with its PR open or none opened yet.
func baseCheckedTask(t *testing.T, withPR bool) (testCrew, Task) {
	t.Helper()
	nothingLeftRunning(t)
	f, task, _ := handedOverOnAParent(t)
	if !withPR {
		f.fakes.gh.PRs = nil
		f.set(t, task, "pr", "", "pr_base", "", "pr_state", "")
	}
	return f, task
}

// set sets the task's front matter keys to the values that follow them.
func (f testCrew) set(t *testing.T, task Task, kv ...string) {
	t.Helper()
	for i := 0; i < len(kv); i += 2 {
		if err := task.Set(kv[i], kv[i+1]); err != nil {
			t.Fatal(err)
		}
	}
}

// A baseCheckWay is how a base check finds its task and the world: with the task's PR
// open or with none, and with origin and GitHub answering or with neither.
type baseCheckWay struct {
	name              string
	withPR, answering bool
}

var (
	prAnswered   = baseCheckWay{"with a PR", true, true}
	prOriginAway = baseCheckWay{"with a PR, origin away", true, false}
	everyWay     = []baseCheckWay{prAnswered, prOriginAway, {"before its PR", false, true}, {"before its PR, origin away", false, false}}
)

// eachWay runs test in each of ways. A case that doesn't need everyWay has one: origin
// away in a test that then brings it back, which checks both, and answering in another.
func eachWay(t *testing.T, ways []baseCheckWay, test func(t *testing.T, withPR, answering bool)) {
	for _, way := range ways {
		t.Run(way.name, func(t *testing.T) { test(t, way.withPR, way.answering) })
	}
}

// goAway takes origin and GitHub out of reach, once crew has fetched origin as
// it is now. comeBack puts them back.
func (f testCrew) goAway(t *testing.T) (comeBack func()) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	wt.git("fetch", "-q", "origin")
	cutOff(wt)
	f.fakes.gh.Down = true
	return func() {
		f.reconnect(wt)
		f.fakes.gh.Down = false
	}
}

// onPush has origin run script before it takes a push, which it refuses when script fails.
func (f testCrew) onPush(t *testing.T, script string) (hook string) {
	t.Helper()
	hook = filepath.Join(f.origin, "hooks", "pre-receive")
	writeScript(t, hook, script)
	return hook
}

// refusePushes has origin refuse every push until it's told to accept them.
func (f testCrew) refusePushes(t *testing.T) (accept func()) {
	t.Helper()
	hook := f.onPush(t, "echo 'pushes are paused'\nexit 1")
	return func() {
		if err := os.Remove(hook); err != nil {
			t.Fatal(err)
		}
	}
}

// callSteps are the steps driveOn can come to whose work is a call the driver makes.
var callSteps = []string{"observing", "exhaling", "gathering-evidence", "reviewing", "addressing-review", "resolving", "resolving-restack"}

// driveOn drives the task, and gives the step whose own work the driver came
// to: a call of one of callSteps, which a usage limit ends, a hand-over,
// which makes a move of its own, or the work of a step crew can't run yet. It's
// "" when the driver stopped to wait.
func (f testCrew) driveOn(t *testing.T, task Task) string {
	t.Helper()
	a := watched(t, agenttest.EndsWith(limitOver))
	var startedAt string
	a.starting = func(agent.Spec) (err error) {
		startedAt, err = branchHead(task)
		return err
	}
	before := len(recordsAfter(t, task, 0))
	err := f.driveWith(task, a)
	// a can't resume the session of an earlier drive's agent, so a call that asks it
	// to does nothing, and crew starts the call again in a new session.
	a.started = slices.DeleteFunc(a.started, func(s agent.Spec) bool { return s.Resume })
	if head, _ := branchHead(task); startedAt != "" && startedAt != head {
		t.Errorf("the call started on %s, before crew moved the branch to %s", startedAt, head)
	}
	at := lastStep(t, task)
	handsOver := slices.ContainsFunc(recordsAfter(t, task, before), func(r Record) bool {
		s := r.Stepped()
		return s != nil && (s.Move == moveHandedOver || isRefusal(s.Move))
	})
	if n := len(f.fakes.claude.Launches); n != 0 {
		t.Errorf("crew started %d session(s), want none", n)
	}
	switch {
	case handsOver: // a refused one goes on to the call of the step it leads to
		return "handing-over"
	case slices.Contains(callSteps, at) && len(a.started) == 1:
		return at
	case len(a.started) != 0:
		t.Fatalf("the driver started %d call(s), and stopped at %s", len(a.started), at)
	case err != nil && strings.Contains(err.Error(), "'s step "+at+" yet"):
		return at
	case err != nil:
		t.Fatalf("at %s, the driver says %v", at, err)
	}
	return ""
}

// wantStarts has the task enter step, and checks that its own work starts.
func (f testCrew) wantStarts(t *testing.T, task Task, step worker.Step) {
	t.Helper()
	f.enter(t, task, step)
	if to := f.driveOn(t, task); to != step.Name() {
		t.Fatalf("the driver came to the work of %q, want %s", to, step.Name())
	}
}

// restacks is how many rebases the task's records say crew began. It fails the
// test when one of them has no end.
func restacks(t *testing.T, task Task) (n int) {
	t.Helper()
	records := recordsAfter(t, task, 0)
	if _, open := openRestack(records); open {
		t.Error("the task has a rebase with no end on record")
	}
	for _, r := range records {
		if r.Restack() != nil {
			n++
		}
	}
	return n
}

// wantOn checks that the branch here holds the task's own commits, and no
// others, on onto, and that the task's file says so, as crew restack leaves it,
// after `began` rebases of crew's own.
func (f testCrew) wantOn(t *testing.T, task Task, onto, base, oldBaseSHA string, began int) {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	if on := wt.git("symbolic-ref", "HEAD"); on != "refs/heads/"+testBranch {
		t.Errorf("the worktree is on %s, want the task's branch", on)
	}
	if st := wt.git("status", "--porcelain"); st != "" {
		t.Errorf("the worktree isn't clean:\n%s", st)
	}
	if own := wt.git("log", "--format=%s", onto+".."+testBranch); own != "sort\npage" || !gitOK(wt.repo, "merge-base", "--is-ancestor", onto, testBranch) {
		t.Errorf("the branch has\n%s\nover %s; want it there, with the task's own commits, sort and page", own, onto)
	}
	if task.Base() != base || task.Get("base_sha") != onto || task.Get("earlier_base_shas") != oldBaseSHA {
		t.Errorf("base %s, base_sha %s, earlier_base_shas %q; want %s, %s and %s", task.Base(), task.Get("base_sha"), task.Get("earlier_base_shas"), base, onto, oldBaseSHA)
	}
	if n := restacks(t, task); n != began {
		t.Errorf("crew began %d rebases, want %d", n, began)
	}
}

// wantPR checks what the task's PR targets, on GitHub, if it has one.
func (f testCrew) wantPR(t *testing.T, base string) {
	t.Helper()
	for _, pr := range f.fakes.gh.PRs {
		if pr.Branch != parentBranch && pr.Base != base {
			t.Errorf("the PR targets %s, want %s", pr.Base, base)
		}
	}
}

// wantOnOrigin checks that origin's branch is the branch here, and that the
// task's PR, if it has one, targets base.
func (f testCrew) wantOnOrigin(t *testing.T, base string) {
	t.Helper()
	if here := (gitRepo{t, f.repo}).git("rev-parse", testBranch); f.originsBranch(t) != here {
		t.Errorf("origin's branch is at %s, want it at %s, as here", f.originsBranch(t), here)
	}
	f.wantPR(t, base)
}

// wantUntouched checks that crew left the branch and the worktree as before,
// which is branchState's, and no rebase open.
func (f testCrew) wantUntouched(t *testing.T, task Task, before string) {
	t.Helper()
	if after := f.branchState(t); after != before {
		t.Errorf("the base check changed the branch or worktree to\n%s\nfrom\n%s", after, before)
	}
	restacks(t, task)
}

// A step whose parent moved starts with its branch rebased here, whether or not
// origin answers. Origin gets the rebase, and the PR its base, once they
// answer, with no second rebase.
func TestBaseCheckRebasesTheBranch(t *testing.T) {
	for _, m := range parentMoves {
		ways := []baseCheckWay{prOriginAway}
		if m.name == parentMoves[1].name { // it merged, which gives the PR another base
			ways = everyWay
		}
		t.Run(m.name, func(t *testing.T) {
			eachWay(t, ways, func(t *testing.T, withPR, answering bool) {
				f, task := baseCheckedTask(t, withPR)
				old, pushed := task.Get("base_sha"), f.originsBranch(t)
				onto, base := m.move(t, f)
				if !answering {
					comeBack := f.goAway(t)
					f.wantStarts(t, task, worker.Observing{})
					f.wantOn(t, task, onto, base, old, 1)
					f.wantPR(t, parentBranch)
					if at := f.originsBranch(t); at != pushed {
						t.Errorf("origin's branch moved to %s while it was away", at)
					}
					comeBack()
				}
				f.wantStarts(t, task, worker.Observing{})
				f.wantOn(t, task, onto, base, old, 1)
				f.wantOnOrigin(t, base)
			})
		})
	}
}

// Every step that checks its base does so each time it's entered: here it
// starts on the first entry, on its parent's new commit, and on the next one
// its rebase conflicts, which is settled for that step. The steps before a task
// opens its PR need nothing of GitHub for that, which can't be reached.
func TestEveryBaseCheckedStepChecksItsBaseOnEachEntry(t *testing.T) {
	for _, c := range []struct {
		step   worker.BaseChecked
		withPR bool
	}{
		{worker.Exhaling{}, false},
		{worker.Observing{}, false},
		{worker.GatheringEvidence{}, false},
		{worker.Reviewing{}, true},
		{worker.HandingOver{}, true},
	} {
		t.Run(c.step.Name(), func(t *testing.T) {
			f, task := baseCheckedTask(t, c.withPR)
			old := task.Get("base_sha")
			onto, base := parentMoves[0].move(t, f)
			f.fakes.gh.Down = !c.withPR
			f.wantStarts(t, task, c.step)
			f.wantOn(t, task, onto, base, old, 1)
			f.wantOnOrigin(t, base)

			conflictingParent(t, f)
			f.enter(t, task, c.step)
			if to := f.driveOn(t, task); to != "resolving" {
				t.Fatalf("the driver came to the work of %q, want resolving", to)
			}
			if then := f.resolving(t, task).Then; then.Name() != c.step.Name() {
				t.Errorf("once it's settled the task goes to %s, want %s", then.Name(), c.step.Name())
			}
		})
	}
}

// resolving is the step the task is in, which has to settle its rebase.
func (f testCrew) resolving(t *testing.T, task Task) worker.Resolving {
	t.Helper()
	place, err := driver{Crew: f.Crew, task: task}.current()
	at, ok := place.step.(worker.Resolving)
	if err != nil || !ok {
		t.Fatalf("the task is at %+v (%v), want resolving", place.step, err)
	}
	return at
}

// A step checks its base only until its first call: the next one carries on
// from what that left, uncommitted changes and all.
func TestBaseCheckRunsOnlyAsAStepStarts(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.wantStarts(t, task, worker.Observing{})
	parentMoves[0].move(t, f)
	gitRepo{t, f.worktree()}.write("page.go", "package a // half done\n")
	before := f.branchState(t)
	if to := f.driveOn(t, task); to != "observing" {
		t.Errorf("the driver came to the work of %q, want observing's next call", to)
	}
	f.wantUntouched(t, task, before)
}

// A call's own commit enters its step again, but the next call still carries on
// from what the last one left, so the base isn't checked before it either.
func TestBaseCheckDoesNotRunAgainAfterACallsCommit(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.enter(t, task, worker.GatheringEvidence{})
	wt := gitRepo{t, f.worktree()}
	head := ""
	a := watched(t, agenttest.Exits(), agenttest.EndsWith(limitOver))
	a.starting = func(agent.Spec) error {
		if len(a.started) == 0 {
			head = wt.commit("a fix", "page.go", "package a\n")
			wt.write("page.go", "package a // half done\n")
			parentMoves[0].move(t, f)
		}
		return nil
	}
	if calls := f.driveTurns(t, task, a); len(calls) != 2 {
		t.Errorf("crew made %d calls, want a second after the one that committed", len(calls))
	}
	if moves := movesOf(t, task); moves[len(moves)-1] != moveCommitted {
		t.Errorf("the task made the moves %q, want the last to be %s", moves, moveCommitted)
	}
	if at, edits := wt.git("rev-parse", "HEAD"), wt.git("status", "--porcelain"); at != head || edits == "" {
		t.Errorf("the branch is at %s with the changes %q, want it left at %s with the call's edit", at, edits, head)
	}
}

// Nor is it checked over edits the lead has just answered about: the step's next
// call acts on the answer first.
func TestBaseCheckLeavesEditsToTheCallToldTheAnswer(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.enter(t, task, worker.GatheringEvidence{})
	wt := gitRepo{t, f.worktree()}
	head := wt.git("rev-parse", "HEAD")
	a := takingTurns(t, func() string {
		wt.write("page.go", "package a // half done\n")
		return noResult
	}, func() string { return asks })
	f.driveTurns(t, task, a)
	parentMoves[0].move(t, f)
	answerOpen(t, task, "Drop it.")
	if calls := f.driveTurns(t, task, a); len(calls) != 2 || !strings.Contains(calls[1].Prompt, "Drop it.") {
		t.Errorf("crew made the calls %+v, want a second that's told the answer", calls)
	}
	if at, edits := wt.git("rev-parse", "HEAD"), wt.git("status", "--porcelain"); at != head || edits == "" {
		t.Errorf("the branch is at %s with the changes %q, want it left at %s with the call's edit", at, edits, head)
	}
}

// The answer starts no call on a worktree off the task's branch.
func TestAnAnswerAboutEditsStartsNothingOffTheBranch(t *testing.T) {
	for how, off := range offTheBranch {
		t.Run(how, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			f.enter(t, task, worker.GatheringEvidence{})
			wt := gitRepo{t, f.worktree()}
			f.driveTurns(t, task, takingTurns(t, func() string {
				wt.write("page.go", "package a // half done\n")
				return noResult
			}))
			wt.git(off.leave...)
			answerOpen(t, task, "Drop it.")
			f.wantStopsOffBranch(t, task, worker.GatheringEvidence{}, wt, off.on)
		})
	}
}

// The user stopping a step and releasing it changes nothing about when its base
// is checked: before the step's first call, and not again after one.
func TestBaseCheckRunsOnceForAStepStoppedAndReleased(t *testing.T) {
	observing, gathering := worker.Observing{}, worker.GatheringEvidence{}
	t.Run("after a call", func(t *testing.T) {
		f, task := baseCheckedTask(t, true)
		f.wantStarts(t, task, observing)
		parentMoves[0].move(t, f)
		before := f.branchState(t)
		f.stopAndRelease(t, task, watched(t))
		if to := f.driveOn(t, task); to != "observing" {
			t.Errorf("the driver came to the work of %q, want observing's next call", to)
		}
		f.wantUntouched(t, task, before)
	})
	t.Run("before any call", func(t *testing.T) {
		f, task := baseCheckedTask(t, true)
		old := task.Get("base_sha")
		f.enter(t, task, observing)
		onto, base := parentMoves[0].move(t, f)
		f.stopAndRelease(t, task, watched(t))
		if to := f.driveOn(t, task); to != "observing" {
			t.Errorf("the driver came to the work of %q, want observing", to)
		}
		f.wantOn(t, task, onto, base, old, 1)
	})
	t.Run("after the lead's answer about the base", func(t *testing.T) {
		f, task := baseCheckedTask(t, true)
		old := task.Get("base_sha")
		f.enter(t, task, observing)
		f.asksItsBase(t, task, observing)
		answerOpen(t, task, "I set it.")
		f.moves(t, task, moveAnswered, observing)
		onto, base := parentMoves[0].move(t, f)
		f.stopAndRelease(t, task, watched(t))
		if to := f.driveOn(t, task); to != "observing" {
			t.Errorf("the driver came to the work of %q, want observing", to)
		}
		f.wantOn(t, task, onto, base, old, 1)
	})
	t.Run("after the lead's answer about edits", func(t *testing.T) {
		f, task := baseCheckedTask(t, true)
		f.enter(t, task, gathering)
		wt := gitRepo{t, f.worktree()}
		a := takingTurns(t, func() string {
			wt.write("page.go", "package a // half done\n")
			return noResult
		}, func() string { return asks })
		f.driveTurns(t, task, a)
		answerOpen(t, task, "Drop it.")
		f.moves(t, task, moveAnswered, gathering)
		parentMoves[0].move(t, f)
		before := f.branchState(t)
		f.stopAndRelease(t, task, a)
		if calls := f.driveTurns(t, task, a); len(calls) != 2 || !strings.Contains(calls[1].Prompt, "Drop it.") {
			t.Errorf("crew made the calls %+v, want a second that's told the answer", calls)
		}
		f.wantUntouched(t, task, before)
	})
}

// Whether or not the step checks its base, a release starts no call on a worktree
// the user left off the task's branch, even when what the stopped call committed
// has the step entered again.
func TestAReleaseStartsNothingOffTheBranch(t *testing.T) {
	for name, c := range map[string]struct {
		step    worker.Step
		commits bool // whether the stopped call committed
	}{
		"implementing":                       {worker.Implementing{}, false},
		"observing":                          {worker.Observing{}, false},
		"gathering evidence, after a commit": {worker.GatheringEvidence{}, true},
	} {
		for how, off := range offTheBranch {
			t.Run(name+", "+how, func(t *testing.T) {
				f, task := baseCheckedTask(t, true)
				f.enter(t, task, c.step)
				wt := gitRepo{t, f.worktree()}
				a := watched(t, agenttest.Exits())
				f.leaveACall(t, task, a, func() {
					if c.commits {
						wt.commit("a fix", "b.go", "package a\n")
					}
				})
				f.stopAndRelease(t, task, a)
				wt.git(off.leave...)
				f.wantStopsOffBranch(t, task, c.step, wt, off.on)
			})
		}
	}
}

// A step that settles a conflict makes its call after a release wherever the
// worktree is, since that can be what the call has to put right.
func TestAReleasedConflictIsSettledOffTheBranch(t *testing.T) {
	for name, step := range map[string]worker.Step{
		"a merge":   worker.Resolving{Then: worker.Observing{}},
		"a restack": worker.ResolvingRestack{},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			f.enter(t, task, step)
			a := watched(t, agenttest.Exits(), agenttest.Returns(asks))
			f.leaveACall(t, task, a, func() {})
			f.stopAndRelease(t, task, a)
			wt := gitRepo{t, f.worktree()}
			wt.git("switch", "-q", "--detach")
			a.during = func() { wt.git("switch", "-q", testBranch) }
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if len(a.started) != 2 {
				t.Errorf("the driver made %d calls, want a second one after the release", len(a.started))
			}
		})
	}
}

// While origin refuses the push of a rebase, steps start and drivers run, with
// no second rebase, and the PR stays where it is: retargeted now, it would show
// commits that aren't the task's. Once origin takes the push, the PR moves.
func TestBaseCheckGoesOnWhileOriginRefusesTheRebase(t *testing.T) {
	for _, m := range parentMoves {
		t.Run(m.name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			old, pushed := task.Get("base_sha"), f.originsBranch(t)
			onto, base := m.move(t, f)
			accept := f.refusePushes(t)
			for _, step := range []worker.Step{worker.Exhaling{}, worker.Observing{}} {
				f.wantStarts(t, task, step)
				f.wantOn(t, task, onto, base, old, 1)
				f.wantPR(t, parentBranch)
				if at := f.originsBranch(t); at != pushed {
					t.Errorf("origin's branch is at %s, want it left at %s", at, pushed)
				}
			}
			if log := f.driveLog(t); !strings.Contains(log, "pushes are paused") {
				t.Errorf("drive.log doesn't say why the push waits:\n%s", log)
			}
			accept()
			f.wantStarts(t, task, worker.HandingOver{})
			f.wantOn(t, task, onto, base, old, 1)
			f.wantOnOrigin(t, base)
		})
	}
}

// A step whose branch and PR are on its base starts on them as they are. A
// branch that isn't stacked is on its base even when that base has moved on.
func TestBaseCheckLeavesABranchOnItsBase(t *testing.T) {
	for name, unstacked := range map[string]bool{"on its parent": false, "on a base that moved on": true} {
		t.Run(name, func(t *testing.T) {
			eachWay(t, everyWay, func(t *testing.T, withPR, answering bool) {
				f, task := baseCheckedTask(t, withPR)
				if unstacked {
					wt := gitRepo{t, f.worktree()}
					wt.git("rebase", "-q", "--onto", "origin/main", task.Get("base_sha"))
					wt.git("push", "-q", "--force", "origin", "HEAD:"+testBranch)
					f.set(t, task, "base", "main", "base_sha", wt.git("rev-parse", "origin/main"))
					if withPR {
						f.prTargets(t, task, "main")
					}
					f.pushFromElsewhere(t, "main", "main.go", "package a // main moved on\n")
				}
				if !answering {
					f.goAway(t)
				}
				before, base, baseSHA := f.branchState(t), task.Base(), task.Get("base_sha")
				f.wantStarts(t, task, worker.Observing{})
				f.wantUntouched(t, task, before)
				f.wantOn(t, task, baseSHA, base, "", 0)
				f.wantOnOrigin(t, base)
			})
		})
	}
}

// prTargets has the task's PR target base, on GitHub and in the ledger.
func (f testCrew) prTargets(t *testing.T, task Task, base string) {
	t.Helper()
	f.fakes.gh.PRs[0].Base = base
	f.set(t, task, "pr_base", base)
}

// The ways a worktree can be off the task's branch.
var offTheBranch = map[string]struct {
	leave []string // git's arguments
	on    string   // what crew says the worktree is on
}{
	"on another branch":  {[]string{"switch", "-q", "-c", "elsewhere"}, "elsewhere"},
	"on a detached HEAD": {[]string{"switch", "-q", "--detach"}, "no branch"},
}

// offBranchSays is why the driver goes no further with the worktree wt on on.
func offBranchSays(wt, on string) string {
	return testTask + " goes no further: the worktree isn't on the task's branch, " + testBranch + "; " + wt + " is on " + on
}

// checkout is what the worktree wt has checked out, and its changes.
func checkout(wt gitRepo) string {
	return strings.Join([]string{wt.git("rev-parse", "--abbrev-ref", "HEAD"), wt.git("rev-parse", "HEAD"), wt.git("status", "--porcelain")}, "\n")
}

// wantStopsOffBranch drives the task, and checks that the driver starts no call,
// leaves the task at step and the checkout wt as it was, and says wt is on on.
func (f testCrew) wantStopsOffBranch(t *testing.T, task Task, step worker.Step, wt gitRepo, on string) {
	t.Helper()
	before := checkout(wt)
	a := watched(t)
	err := f.driveWith(task, a)
	if want := offBranchSays(wt.repo, on); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the driver says %v, want %s", err, want)
	}
	if len(a.started) != 0 || lastStep(t, task) != step.Name() {
		t.Errorf("the driver started %d call(s), and left the task at %s; want none, at %s", len(a.started), lastStep(t, task), step.Name())
	}
	if after := checkout(wt); after != before {
		t.Errorf("the checkout changed to\n%s\nfrom\n%s", after, before)
	}
}

// With the worktree off the task's branch and no rebase due, no step that
// checks its base starts, however often the task is driven, until the worktree
// is back on it. Origin gets the task's own commits meanwhile.
func TestNoBaseCheckedStepStartsOnAWorktreeOffItsBranch(t *testing.T) {
	// Each moves one side of the branch, and returns what origin's is to hold: every
	// commit made here, or what was pushed from elsewhere.
	origins := map[string]func(t *testing.T, f testCrew, wt gitRepo) string{
		"with origin level": func(_ *testing.T, _ testCrew, wt gitRepo) string {
			return wt.git("rev-parse", "HEAD")
		},
		"with origin behind": func(_ *testing.T, _ testCrew, wt gitRepo) string {
			wt.commit("more", "more.go", "package a // more\n")
			return wt.git("rev-parse", "HEAD")
		},
		"with origin ahead": func(t *testing.T, f testCrew, _ gitRepo) string {
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // pushed from elsewhere\n")
			return f.originsBranch(t)
		},
	}
	// Each place off the branch and each state of origin has a case at the first step.
	// The hand-over, which alone waits on origin, has two: with origin level and ahead.
	for _, c := range []struct {
		step   worker.Step
		off    string // which of offTheBranch
		origin string // which of origins
	}{
		{worker.Observing{}, "on another branch", "with origin level"},
		{worker.Observing{}, "on a detached HEAD", "with origin level"},
		{worker.Observing{}, "on another branch", "with origin behind"},
		{worker.Observing{}, "on another branch", "with origin ahead"},
		{worker.HandingOver{}, "on another branch", "with origin level"},
		{worker.HandingOver{}, "on a detached HEAD", "with origin ahead"},
	} {
		t.Run(c.step.Name()+", "+c.off+", "+c.origin, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			wt, off := gitRepo{t, f.worktree()}, offTheBranch[c.off]
			want := origins[c.origin](t, f, wt)
			wt.git(off.leave...)
			f.enter(t, task, c.step)
			for range 2 {
				f.wantStopsOffBranch(t, task, c.step, wt, off.on)
				if at := f.originsBranch(t); at != want {
					t.Errorf("origin's branch is at %s, want %s", at, want)
				}
			}

			wt.git("switch", "-q", testBranch)
			if to := f.driveOn(t, task); to != c.step.Name() {
				t.Errorf("back on its branch, the driver came to the work of %q, want %s", to, c.step.Name())
			}
		})
	}
}

// When git can't say what the worktree is on, the driver doesn't either.
func TestNoBaseCheckedStepStartsOnAHeadGitCantRead(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	wt := gitRepo{t, f.worktree()}
	head := wt.git("rev-parse", "--path-format=absolute", "--git-path", "HEAD")
	if err := os.WriteFile(head, []byte("ref: refs/heads/a..b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := f.driveWith(f.enter(t, task, worker.Observing{}), watched(t))
	want := testTask + " goes no further: crew couldn't check that the worktree is on the task's branch: exit status 128"
	if err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
}

// A task pointed at a checkout of another branch while git or GitHub works for
// its base check starts no step there. A rebase still due is a call's to make,
// told the worktree is off the branch; otherwise every driver fails.
func TestBaseCheckStopsAtAWorktreeMovedMeanwhile(t *testing.T) {
	for name, c := range map[string]struct {
		withPR bool
		move   func(t *testing.T, f testCrew)
		hold   func(t *testing.T, f testCrew) (started, release func())
		due    bool // whether the rebase is still due, not made
	}{
		"while crew rebases":               {withPR: true, move: parentGetsCommits, hold: holdBranchRebase, due: true},
		"while crew's rebase conflicts":    {withPR: true, move: conflictingParent, hold: holdBranchRebase, due: true},
		"while crew pushes, before its PR": {withPR: false, move: parentGetsCommits, hold: holdPush, due: false},
		"while GitHub retargets the PR":    {withPR: true, move: parentSquashMerged, hold: holdRetarget, due: false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, c.withPR)
			elsewhere := gitRepo{t, filepath.Join(t.TempDir(), "elsewhere")}
			gitRepo{t, f.repo}.git("worktree", "add", "-q", "-b", "elsewhere", elsewhere.repo)
			before, was := f.branchState(t), checkout(elsewhere)
			c.move(t, f)
			done := f.changeWhile(t, c.hold, func() { f.set(t, task, "worktree", elsewhere.repo) })
			f.enter(t, task, worker.Observing{})
			if c.due {
				f.wantToBeSettled(t, task, parentTask+" moved, and "+string(offItsBranch))
				done()
				// The branch is as it was in the worktree crew rebased it in.
				f.wantUntouched(t, task, before)
			} else {
				f.wantStopsOffBranch(t, task, worker.Observing{}, elsewhere, "elsewhere")
				done()
				f.wantStopsOffBranch(t, task, worker.Observing{}, elsewhere, "elsewhere")
				if here := (gitRepo{t, f.repo}).git("rev-parse", testBranch); f.originsBranch(t) != here {
					t.Errorf("origin's branch is at %s, want it at %s, as here", f.originsBranch(t), here)
				}
			}
			if now := checkout(elsewhere); now != was {
				t.Errorf("the other checkout changed to\n%s\nfrom\n%s", now, was)
			}
		})
	}
}

// A hand-over fails on every fault on this machine whether or not origin and
// GitHub answer.
func TestHandingOverFailsOnALocalFaultWhileOriginIsAway(t *testing.T) {
	for name, fault := range map[string]func(t *testing.T, f testCrew, wt gitRepo){
		"a worktree off its branch": func(_ *testing.T, _ testCrew, wt gitRepo) { wt.git("switch", "-q", "-c", "elsewhere") },
		"a worktree off its branch, with origin ahead": func(t *testing.T, f testCrew, wt gitRepo) {
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // pushed from elsewhere\n")
			wt.git("switch", "-q", "-c", "elsewhere")
		},
		"a branch that can't be fast-forwarded": func(t *testing.T, f testCrew, wt gitRepo) {
			f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // pushed from elsewhere\n")
			wt.write("theirs.go", "package a // in the way\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			wt := gitRepo{t, f.worktree()}
			fault(t, f, wt)
			wt.git("fetch", "-q", "origin")
			f.enter(t, task, worker.HandingOver{})

			err := f.driveWith(task, watched(t))
			if err == nil || !strings.Contains(err.Error(), testBranch) {
				t.Fatalf("with both there, the driver says %v, want the fault", err)
			}
			want := err.Error()
			for away, both := range map[string]struct{ origin, github bool }{
				"origin": {origin: true}, "GitHub": {github: true}, "both": {true, true},
			} {
				if both.origin {
					cutOff(wt)
				}
				f.fakes.gh.Down = both.github
				if err := f.driveWith(task, watched(t)); err == nil || err.Error() != want {
					t.Errorf("with %s away, the driver says %v, want %s", away, err, want)
				}
				f.reconnect(wt)
				f.fakes.gh.Down = false
			}
		})
	}
}

// A PR on another branch than the task's base is moved there, with nothing else
// changed. While GitHub is away, a step starts all the same, but a hand-over,
// which puts the PR before the user, waits for it.
func TestBaseCheckRetargetsThePR(t *testing.T) {
	for _, step := range []worker.Step{worker.Observing{}, worker.HandingOver{}} {
		for name, answering := range map[string]bool{"GitHub answers": true, "GitHub is away": false} {
			t.Run(step.Name()+", "+name, func(t *testing.T) {
				f, task := baseCheckedTask(t, true)
				f.prTargets(t, task, "agent/old")
				before := f.branchState(t)
				if !answering {
					comeBack := f.goAway(t)
					f.wantWaitsOnlyToHandOver(t, task, step, forGitHub)
					f.wantPR(t, "agent/old")
					comeBack()
				}
				f.wantStarts(t, task, step)
				f.wantOnOrigin(t, parentBranch)
				f.wantUntouched(t, task, before)
				if on := task.Get("pr_base"); on != parentBranch {
					t.Errorf("pr_base is %s, want %s", on, parentBranch)
				}
			})
		}
	}
}

// wantWaitsOnlyToHandOver has the task enter step while its base check has to
// leave something for later: a hand-over waits on what's named, and any other step starts.
func (f testCrew) wantWaitsOnlyToHandOver(t *testing.T, task Task, step worker.Step, on string) {
	t.Helper()
	if step.Name() != "handing-over" {
		f.wantStarts(t, task, step)
		return
	}
	f.enter(t, task, step)
	if to := f.driveOn(t, task); to != "" || !strings.Contains(f.driveLog(t), "handing-over waits on "+on+": ") {
		t.Errorf("the driver came to the work of %q, want the hand-over to wait, and drive.log to say so:\n%s", to, f.driveLog(t))
	}
}

// A rebase that needs judgment goes to the step that settles it, told what
// stopped crew, with the branch, the worktree and the PR as they were.
func TestBaseCheckSendsAHardRebaseToBeSettled(t *testing.T) {
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew)
		faces stopReason
		ways  []baseCheckWay
	}{
		"a conflict": {conflictingParent, inConflict + ": page.go", everyWay},
		"uncommitted changes": {func(t *testing.T, f testCrew) {
			gitRepo{t, f.worktree()}.write("page.go", "package a // half done\n")
		}, uncommittedWork, []baseCheckWay{prAnswered}},
		"a worktree off its branch": {func(t *testing.T, f testCrew) {
			gitRepo{t, f.worktree()}.git("switch", "-q", "-c", "elsewhere")
		}, offItsBranch, []baseCheckWay{prAnswered}},
		"a change made in a merge": {func(t *testing.T, f testCrew) { f.changeInAMerge(t) }, workChanged, []baseCheckWay{prAnswered}},
		"git": {func(t *testing.T, f testCrew) { gitHook(t, f.repo, "pre-rebase", "exit 1") },
			stoppedByGit + ": error: The pre-rebase hook refused to rebase", []baseCheckWay{prAnswered}},
	} {
		t.Run(name, func(t *testing.T) {
			eachWay(t, c.ways, func(t *testing.T, withPR, answering bool) {
				f, task := baseCheckedTask(t, withPR)
				c.ready(t, f)
				parentMoves[0].move(t, f)
				if !answering {
					f.goAway(t)
				}
				wt := gitRepo{t, f.worktree()}
				before, on, baseSHA := f.branchState(t), wt.git("symbolic-ref", "HEAD"), task.Get("base_sha")
				f.wantToBeSettled(t, f.enter(t, task, worker.Observing{}), parentTask+" moved, and "+string(c.faces))
				f.wantUntouched(t, task, before)
				if now := wt.git("symbolic-ref", "HEAD"); now != on {
					t.Errorf("the worktree is on %s, want %s", now, on)
				}
				if task.Base() != parentBranch || task.Get("base_sha") != baseSHA {
					t.Errorf("base is %s, and base_sha %s; want both as they were", task.Base(), task.Get("base_sha"))
				}
				f.wantPR(t, parentBranch)
			})
		})
	}
}

// A rebase that fails with nothing for a call to settle stops the driver. The restack
// ends when the branch is as it was. It stays open, for the next driver to settle, when
// crew couldn't put the worktree back on the branch, move it, or record its base.
func TestBaseCheckStopsWhenItsRebaseFails(t *testing.T) {
	hook := func(name, script string) func(*testing.T, testCrew, string) {
		return func(t *testing.T, f testCrew, _ string) { gitHook(t, f.repo, name, script) }
	}
	for name, c := range map[string]struct {
		fault func(t *testing.T, f testCrew, onto string)
		says  string
		// What it leaves: the branch here moved, its new base recorded, the restack open.
		moved, recorded, open bool
	}{
		"git won't leave the branch": {fault: hook("post-checkout", "git symbolic-ref HEAD refs/heads/"+testBranch),
			says: "can't restack " + testTask + ": git switch --detach failed in "},
		"git won't check the branch out again": {fault: hook("pre-rebase", lockIndexHook+"; exit 1"),
			says: "crew's rebase of " + testBranch + " stopped, and crew couldn't check the branch out again: read git status in ", open: true},
		"git won't move the branch to the rebase": {fault: hook("post-rewrite", lockIndexHook),
			says: "rebased " + testTask + ", but couldn't move " + testBranch + " here to ", open: true},
		"the task file can't be written": {fault: func(t *testing.T, _ testCrew, onto string) {
			failWrites(t, "base_sha: "+onto)
		}, says: "rebased " + testTask + " onto " + parentBranch + ", but couldn't record its base: ", moved: true, open: true},
		"the restack's end can't be written": {fault: func(t *testing.T, _ testCrew, _ string) { failWrites(t, `"restack_ended"`) },
			says: "couldn't record how " + testTask + "'s rebase ended: ", moved: true, recorded: true, open: true},
		"git won't move the branch back when the base changes": {fault: func(t *testing.T, f testCrew, _ string) {
			task := filepath.Join(f.Home, "projects", "p", "tasks", testTask+".md")
			// Both happen once the branch here has moved to the rebase.
			gitHook(t, f.repo, "post-checkout", "! git symbolic-ref -q HEAD || { PATH=/usr/bin:/bin sed -i.was 's/^base: .*/base: main/' '"+task+"'; "+lockIndexHook+"; }")
		}, says: "where " + testTask + "'s branch belongs changed while crew rebased it, and crew couldn't move " + testBranch + " here back to ", moved: true, open: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			onto, _ := parentMoves[0].move(t, f)
			repo := gitRepo{t, f.repo}
			here, baseSHA := repo.git("rev-parse", testBranch), task.Get("base_sha")
			f.enter(t, task, worker.Observing{})
			c.fault(t, f, onto)

			a := watched(t)
			err := f.driveWith(task, a)
			if err == nil || !strings.Contains(err.Error(), c.says) || len(a.started) != 0 {
				t.Errorf("the driver says %v, after %d call(s); want %q in it, and none", err, len(a.started), c.says)
			}
			if open := task.restacking(); open != c.open {
				t.Errorf("the restack is open: %v, want %v", open, c.open)
			}
			if now := repo.git("rev-parse", testBranch); (now != here) != c.moved {
				t.Errorf("the branch here is at %s, from %s; want it moved: %v", now, here, c.moved)
			}
			if sha := task.Get("base_sha"); (sha == onto) != c.recorded || !c.recorded && sha != baseSHA {
				t.Errorf("base_sha is %s, from %s; want it recorded as %s: %v", sha, baseSHA, onto, c.recorded)
			}
		})
	}
}

// failWrites fails each write that leaves text in a ledger file, at the rename that
// puts the file in place.
func failWrites(t *testing.T, text string) {
	t.Cleanup(func() { rename = os.Rename })
	rename = func(old, new string) error {
		if b, err := os.ReadFile(old); err == nil && strings.Contains(string(b), text) {
			return errors.New("no space left on device")
		}
		return os.Rename(old, new)
	}
}

// holdBranchRebase holds crew's rebase of the branch, in the hook git runs once crew
// has switched the worktree off it, until the test lets it go.
func holdBranchRebase(t *testing.T, f testCrew) (started, release func()) {
	t.Helper()
	hold, started, release := shellHold(t, "crew never began the rebase")
	gitHook(t, f.repo, "post-checkout", hold)
	return started, release
}

// changeWhile has another crew command make change, under the ledger lock,
// while the call hold holds is running. done waits until it has.
func (f testCrew) changeWhile(t *testing.T, hold func(t *testing.T, f testCrew) (started, release func()), change func()) (done func()) {
	t.Helper()
	started, release := hold(t, f)
	changed := make(chan struct{})
	go func() {
		defer close(changed)
		defer release()
		started()
		other := f.another()
		if err := other.lock(); err != nil {
			t.Errorf("another crew command can't change the ledger meanwhile: %v", err)
			return
		}
		defer other.unlock()
		change()
	}()
	return func() { <-changed }
}

// A task given another base while git or GitHub works for its base check, which
// keeps no other crew command from the ledger, doesn't start its step on the
// old one: the check starts over, and the branch goes to be moved to the new
// base. A rebase onto the old one leaves the branch as it was.
func TestBaseCheckStartsOverWhenTheBaseChangesMeanwhile(t *testing.T) {
	for name, c := range map[string]struct {
		withPR  bool
		move    func(t *testing.T, f testCrew)
		hold    func(t *testing.T, f testCrew) (started, release func())
		rebased bool // whether the rebase was made before the base changed
	}{
		"while crew rebases":               {true, parentGetsCommits, holdBranchRebase, false},
		"while crew's rebase conflicts":    {true, conflictingParent, holdBranchRebase, false},
		"while crew pushes, before its PR": {false, parentGetsCommits, holdPush, true},
		"while GitHub retargets the PR":    {true, parentSquashMerged, holdRetarget, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, c.withPR)
			gitRepo{t, f.repo}.git("push", "-q", "origin", "main:refs/heads/release")
			before := f.branchState(t)
			c.move(t, f)
			var startsAt string
			done := f.changeWhile(t, c.hold, func() {
				startsAt = task.Get("base_sha")
				f.set(t, task, "base", "release")
			})
			to := f.driveOn(t, f.enter(t, task, worker.Observing{}))
			done()
			f.wantSettling(t, task, to, "the task's base is release now, and the branch doesn't start there: move it, keeping only the task's own commits, the ones after "+startsAt)
			if task.Base() != "release" {
				t.Errorf("the task's base is %s, want release, as it was set", task.Base())
			}
			if n := restacks(t, task); n != 1 {
				t.Errorf("crew began %d rebases, want 1", n)
			}
			if !c.rebased {
				f.wantUntouched(t, task, before)
			}
		})
	}
}

// While the driver moves a branch or its PR, no other crew command works in the task's
// worktree.
func TestBaseCheckKeepsTheWorktreeToItself(t *testing.T) {
	for name, hold := range map[string]func(t *testing.T, f testCrew) (started, release func()){
		"while crew rebases":            holdBranchRebase,
		"while crew pushes":             holdPush,
		"while GitHub retargets the PR": holdRetarget,
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			parentSquashMerged(t, f)
			done := f.changeWhile(t, hold, func() {
				if held, err := f.worktreeLock(p, task); err == nil {
					held.Close()
					t.Error("another crew command can work in the worktree meanwhile")
				}
			})
			f.driveOn(t, f.enter(t, task, worker.Observing{}))
			done()
		})
	}
}

// While another crew command works in the task's worktree, the driver moves nothing
// there and starts no call.
func TestBaseCheckWaitsWhileAnotherCrewCommandWorksInTheWorktree(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	parentGetsCommits(t, f)
	f.enter(t, task, worker.Observing{})
	before := f.branchState(t)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.worktreeLock(p, task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	starts, err := f.whereCallsStart(t, task)
	if exitCode(err) != exitNotYet || len(starts) != 0 {
		t.Errorf("the driver started %d call(s), and says %v; want none, and that it has to wait", len(starts), err)
	}
	f.wantUntouched(t, task, before)
}

// parentGetsCommits, parentSquashMerged and parentRebased are parentMoves'
// moves, for a test that doesn't need where they lead.
func parentGetsCommits(t *testing.T, f testCrew)  { parentMoves[0].move(t, f) }
func parentSquashMerged(t *testing.T, f testCrew) { parentMoves[1].move(t, f) }
func parentRebased(t *testing.T, f testCrew)      { parentMoves[2].move(t, f) }

// parentNeedsRestack stacks the parent on another task, without moving its branch there.
func parentNeedsRestack(t *testing.T, f testCrew) {
	t.Helper()
	f.otherTask(t, otherBranch)
	f.set(t, f.parent(), "base", otherBranch)
	gitRepo{t, f.repo}.git("branch", parentBranch, "origin/"+parentBranch)
}

// parentMergeCommitted merges the parent into main with a merge commit, and
// deletes its branch.
func parentMergeCommitted(t *testing.T, f testCrew) {
	t.Helper()
	f.mergeCommit(t, parentBranch)
	if err := f.parent().SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
}

// mergeCommit merges branch into origin's main with a merge commit, and deletes
// the branch there.
func (f testCrew) mergeCommit(t *testing.T, branch string) {
	t.Helper()
	g := gitRepo{t, filepath.Join(t.TempDir(), "merger")}
	runIn(t, f.origin, "git", "clone", "-q", "-b", "main", f.origin, g.repo)
	g.git("merge", "-q", "--no-ff", "origin/"+branch)
	g.git("push", "-q", "origin", "main", ":"+branch)
}

// A task whose parent is abandoned while crew rebases it onto that parent
// waits on the lead, as one whose parent was abandoned before, with its branch
// as it was.
func TestBaseCheckAsksWhenTheParentIsAbandonedMeanwhile(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	before := f.branchState(t)
	parentGetsCommits(t, f)
	done := f.changeWhile(t, holdBranchRebase, func() {
		if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
			t.Error(err)
		}
	})
	to := f.driveOn(t, f.enter(t, task, worker.Observing{}))
	done()
	if to != "" {
		t.Fatalf("the driver came to the work of %q, want it to ask", to)
	}
	f.wantAsked(t, task, "lead")
	f.wantUntouched(t, task, before)
}

// The goal lead is asked for the base of a goal's task.
func TestAGoalsAbandonedParentIsAskedOfItsLead(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.set(t, task, "goal", "004-dates")
	if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.Observing{})
	f.driveOn(t, task)
	f.wantAsked(t, task, "goal-lead")
}

// A rebase that cut where the task's base_sha no longer says to is made again,
// from the branch as it was, whether or not git could make it.
func TestBaseCheckRebasesAgainWhenTheCutChangesMeanwhile(t *testing.T) {
	t.Run("a rebase git made", func(t *testing.T) {
		f, task := baseCheckedTask(t, true)
		first := gitRepo{t, f.worktree()}.git("rev-parse", task.Get("base_sha")+"^")
		onto, base := parentMoves[2].move(t, f)
		done := f.changeWhile(t, holdBranchRebase, func() { f.set(t, task, "base_sha", first) })
		f.wantStarts(t, task, worker.Observing{})
		done()
		f.wantOn(t, task, onto, base, first, 2)
	})
	t.Run("a rebase that conflicts on the parent's own commit", func(t *testing.T) {
		f, task := baseCheckedTask(t, true)
		_, base := parentMoves[1].move(t, f)
		f.pushFromElsewhere(t, "main", "parent2.go", "package a // main changes the parent's second\n")
		g := gitRepo{t, f.repo}
		g.git("fetch", "-q", "--prune", "origin") // so crew can't correct the cut from the parent's branch
		onto, last := g.git("rev-parse", "origin/main"), task.Get("base_sha")
		f.set(t, task, "base_sha", g.git("rev-parse", last+"^"))
		done := f.changeWhile(t, holdBranchRebase, func() { f.set(t, task, "base_sha", last) })
		f.wantStarts(t, task, worker.Observing{})
		done()
		f.wantOn(t, task, onto, base, last, 2)
	})
}

// A rebase of the branch the task had doesn't count for the one it's given
// meanwhile: the first goes back to where it was, and the move of the other goes
// to be settled.
func TestBaseCheckKeepsNoRebaseOfABranchTheTaskHasLeft(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	gitRepo{t, f.repo}.git("branch", "other", testBranch)
	before := f.branchState(t)
	parentGetsCommits(t, f)
	done := f.changeWhile(t, holdBranchRebase, func() { f.set(t, task, "branch", "other") })
	to := f.driveOn(t, f.enter(t, task, worker.Observing{}))
	done()
	if to != "resolving" {
		t.Errorf("the driver came to the work of %q, want resolving", to)
	}
	f.wantUntouched(t, task, before)
}

// wantToBeSettled drives the task, and checks that it goes from observing to
// resolving with no call, told why.
func (f testCrew) wantToBeSettled(t *testing.T, task Task, why string) {
	t.Helper()
	f.wantSettling(t, task, f.driveOn(t, task), why)
}

// wantSettling checks that the driver, which came to the work of the step to,
// went from observing to resolving, told why.
func (f testCrew) wantSettling(t *testing.T, task Task, to, why string) {
	t.Helper()
	if to != "resolving" || f.resolving(t, task).Then.Name() != "observing" {
		t.Fatalf("the driver came to the work of %q, want resolving, for observing", to)
	}
	at, _ := lastDriverRecord(recordsAfter(t, task, 0), func(r Record) bool { return r.Stepped() != nil })
	if s := at.Stepped(); s.Move != "Conflicted" || s.Why != why {
		t.Errorf("the move is %s, told %q; want Conflicted, told %q", s.Move, s.Why, why)
	}
}

// settleByCall has a call settle the task's rebase, and return.
func (f testCrew) settleByCall(t *testing.T, task Task) {
	t.Helper()
	at := f.resolving(t, task)
	gitRepo{t, f.worktree()}.settle(at.Conflict)
	f.enter(t, task, at.Resolved(worker.Resolved{}))
}

// A rebase that conflicts is settled by one call, and the task goes on from the step it
// left: its base check records where the branch starts, and origin gets the branch, with
// no rebase of crew's own. A hand-over is then refused the evidence from before it.
func TestAStepGoesOnOnceItsRebaseIsSettled(t *testing.T) {
	for name, move := range map[string]func(t *testing.T, f testCrew) (onto, base string){
		"on a parent that moved": func(t *testing.T, f testCrew) (string, string) {
			conflictingParent(t, f)
			return gitRepo{t, f.origin}.git("rev-parse", parentBranch), parentBranch
		},
		"on what a parent merged into": func(t *testing.T, f testCrew) (string, string) {
			f.pushFromElsewhere(t, "main", "page.go", "package a // main pages its own way\n")
			return parentMoves[1].move(t, f) // squash-merged into main
		},
		"on a merge commit": func(t *testing.T, f testCrew) (string, string) {
			f.pushFromElsewhere(t, "main", "page.go", "package a // main pages its own way\n")
			parentMergeCommitted(t, f)
			return gitRepo{t, f.origin}.git("rev-parse", "main"), "main"
		},
	} {
		for step, then := range map[worker.BaseChecked][]string{
			worker.Exhaling{}:    {"resolving", "exhaling"},
			worker.HandingOver{}: {"resolving", "handing-over", "gathering-evidence"},
		} {
			t.Run(name+", at "+step.Name(), func(t *testing.T) {
				f, task := baseCheckedTask(t, true)
				old := task.Get("base_sha")
				onto, base := move(t, f)
				f.enter(t, task, step)
				f.driveTurns(t, task, takingTurns(t, f.settles(t, task)))
				wantSteps(t, task, then...)
				f.wantOn(t, task, onto, base, old, 1) // the rebase that conflicted
				f.wantOnOrigin(t, base)
			})
		}
	}
}

// Only the lead can say where a branch belongs once its parent is abandoned.
// Once the lead has, moving it there is a call's work, which keeps the task's
// own commits alone; then the step starts, with nothing more asked or called,
// even on the commit the parent itself started from.
func TestAStepLeavesAnAbandonedParent(t *testing.T) {
	const other = "agent/other"
	for name, c := range map[string]struct {
		base    string
		ready   func(t *testing.T, f testCrew)
		unasked bool // the lead set the base before crew could ask
		ways    []baseCheckWay
	}{
		"for the commit it started from":  {"main", func(*testing.T, testCrew) {}, false, everyWay},
		"for a base set before crew asks": {"main", func(*testing.T, testCrew) {}, true, []baseCheckWay{prOriginAway}},
		"for a base that moved on": {"main", func(t *testing.T, f testCrew) {
			f.pushFromElsewhere(t, "main", "main.go", "package a // main moved on\n")
		}, false, []baseCheckWay{prOriginAway}},
		"for another task": {other, func(t *testing.T, f testCrew) { f.otherTask(t, other) }, false, []baseCheckWay{prOriginAway}},
		"for the task the parent was itself on": {other, func(t *testing.T, f testCrew) {
			gitRepo{t, f.origin}.git("branch", other, parentBranch+"~1")
			reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: pr-open", "base: main", "branch: "+other)
			f.set(t, f.parent(), "base", other)
		}, false, []baseCheckWay{prOriginAway}},
	} {
		t.Run(name, func(t *testing.T) {
			eachWay(t, c.ways, func(t *testing.T, withPR, answering bool) {
				f, task := baseCheckedTask(t, withPR)
				c.ready(t, f)
				if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
					t.Fatal(err)
				}
				comeBack := func() {}
				if !answering {
					comeBack = f.goAway(t)
				}
				before, old := f.branchState(t), task.Get("base_sha")
				f.enter(t, task, worker.Observing{})
				questions := 0
				if !c.unasked {
					questions = 1
					if to := f.driveOn(t, task); to != "" {
						t.Fatalf("the driver came to the work of %q, want it to ask", to)
					}
					f.wantAsked(t, task, "lead")
					answerOpen(t, task, "I set it.")
				}
				f.giveBase(t, task, c.base)
				onto := f.tipOf(t, c.base)
				f.wantToBeSettled(t, task, "the task's base is "+c.base+" now, and the branch doesn't start there: move it onto "+onto+", keeping only the task's own commits, which come after "+old)
				f.wantUntouched(t, task, before)
				f.wantPR(t, parentBranch)

				f.settleByCall(t, task)
				if to := f.driveOn(t, task); to != "observing" {
					t.Fatalf("the driver came to the work of %q, want observing", to)
				}
				f.wantOn(t, task, onto, c.base, old, 0)
				if asked, err := task.Questions(); err != nil || len(asked) != questions {
					t.Errorf("crew asked %d question(s) (%v), want %d", len(asked), err, questions)
				}
				if !answering {
					f.wantPR(t, parentBranch)
					comeBack()
					f.wantStarts(t, task, worker.Observing{})
					f.wantOn(t, task, onto, c.base, old, 0)
				}
				f.wantOnOrigin(t, c.base)
			})
		})
	}
}

// otherTask adds a task with a commit of its own on branch, off main.
func (f testCrew) otherTask(t *testing.T, branch string) Task {
	t.Helper()
	gitRepo{t, f.origin}.git("branch", branch, "main")
	f.pushFromElsewhere(t, branch, "other.go", "package a // another task's\n")
	return reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: pr-open", "base: main", "branch: "+branch)
}

// wantAsked checks that the task, at observing, waits on a question for who about
// its abandoned parent, on its records and in its file.
func (f testCrew) wantAsked(t *testing.T, task Task, who string) {
	t.Helper()
	place, err := driver{Crew: f.Crew, task: task}.current()
	waiting, ok := place.step.(worker.BaseQuestion)
	if err != nil || !ok || waiting.Then.Name() != "observing" {
		t.Fatalf("the task is at %+v (%v), want base-question, to go back to observing", place.step, err)
	}
	open, err := task.OpenQuestions()
	if err != nil || len(open) != 1 || open[0].ID != waiting.Question {
		t.Fatalf("the open questions are %+v (%v), want one, %s", open, err, waiting.Question)
	}
	q := open[0].Question()
	if q.Kind != QuestionBase || q.For != who || !strings.Contains(q.Text, parentTask) || !strings.Contains(q.Text, "crew set "+testTask+" base") {
		t.Errorf("the question is %+v, want the %s asked to set the base %s's end leaves open", q, who, parentTask)
	}
	if section := task.Section(questionsHeading); strings.Count(section, "- [ ] ") != 1 {
		t.Errorf("the task file doesn't list the question once:\n%s", section)
	}
}

// driverAt is a driver of the task, which has just entered step, and its place
// there. It has fetched nothing: origin may have moved since it began.
func (f testCrew) driverAt(t *testing.T, task Task, step worker.Step) (driver, taskPlace) {
	t.Helper()
	f.enter(t, task, step)
	d := driver{Crew: f.Crew, task: task}
	place, err := d.current()
	if err != nil {
		t.Fatal(err)
	}
	return d, place
}

// passBaseCheck makes one base check of the task, as observing starts, with no
// fetch before it (driverAt).
func (f testCrew) passBaseCheck(t *testing.T, task Task) {
	t.Helper()
	d, place := f.driverAt(t, task, worker.Observing{})
	if leftStep, err := d.checkBase(place, place.step.(worker.BaseChecked)); leftStep || err != nil {
		t.Fatalf("the base check moved the task (%v), and says %v; want neither", leftStep, err)
	}
}

// commitsOnOneSide add a commit of more.go to the task's branch on one side alone.
var commitsOnOneSide = map[string]func(t *testing.T, f testCrew){
	"only origin has it": func(t *testing.T, f testCrew) { f.pushFromElsewhere(t, testBranch, "more.go", "package a // more\n") },
	"only the branch here has it": func(t *testing.T, f testCrew) {
		gitRepo{t, f.worktree()}.commit("more", "more.go", "package a // more\n")
	},
}

// A rebase loses no commit: one that only origin's branch has, as it is now,
// comes here first, and one that only the branch here has reaches origin.
func TestBaseCheckRebasesCommitsFromBothSides(t *testing.T) {
	for name, unsettle := range commitsOnOneSide {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			unsettle(t, f)
			onto, base := parentMoves[1].move(t, f) // squash-merged into main
			f.passBaseCheck(t, task)
			if files := (gitRepo{t, f.worktree()}).git("diff", "--name-only", onto, testBranch); files != "more.go\npage.go\nsort.go" {
				t.Errorf("over %s the branch changes\n%s\nwant more.go, page.go and sort.go", onto, files)
			}
			f.wantOnOrigin(t, base)
		})
	}
}

// When someone else's commits on origin aren't in the branch here, and the
// branch here has its own, crew rebases here, and leaves origin's branch and
// the PR alone.
func TestBaseCheckNeverPushesOverSomeoneElsesCommits(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	f.pushFromElsewhere(t, testBranch, "theirs.go", "package a // theirs\n")
	gitRepo{t, f.worktree()}.commit("ours", "ours.go", "package a // ours\n")
	theirs := f.originsBranch(t)
	onto, base := parentMoves[1].move(t, f) // squash-merged into main
	f.wantStarts(t, task, worker.Observing{})
	if files := (gitRepo{t, f.worktree()}).git("diff", "--name-only", onto, testBranch); files != "ours.go\npage.go\nsort.go" || task.Base() != base {
		t.Errorf("on %s, over %s the branch changes\n%s\nwant ours.go, page.go and sort.go, on %s", task.Base(), onto, files, base)
	}
	if at := f.originsBranch(t); at != theirs {
		t.Errorf("origin's branch is at %s, want it left at %s", at, theirs)
	}
	f.wantPR(t, parentBranch)
}

// A parent can be rebased, then merge, while a call settles the task's rebase
// onto it. Origin has deleted the parent's branch by the time a driver runs,
// and the rebase onto the merge still takes no commit of the parent's with it.
func TestBaseCheckFollowsAParentThatMergedSinceTheLastFetch(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	wt, old := gitRepo{t, f.worktree()}, task.Get("base_sha")
	parentTip, _ := parentMoves[2].move(t, f) // rebased
	wt.git("fetch", "-q", "origin")
	wt.git("rebase", "-q", "--onto", parentTip, old)
	onto, base := parentMoves[1].move(t, f) // squash-merged into main
	f.wantStarts(t, task, worker.Observing{})
	f.wantOn(t, task, onto, base, parentTip+" "+old, 1)
	f.wantOnOrigin(t, base)
}

// A parent can have merged while crew can't fetch the merge. The branch then
// stays on the parent, whose work a rebase onto the base as it was would drop,
// until crew has the merge. A step starts meanwhile, but a hand-over waits.
func TestBaseCheckLeavesAMergeItCantFetch(t *testing.T) {
	const parentPR = "https://github.com/o/r/pull/11"
	for name, recorded := range map[string]bool{"a merge the ledger has": true, "a merge GitHub reports": false} {
		for _, step := range []worker.Step{worker.Observing{}, worker.HandingOver{}} {
			t.Run(name+", "+step.Name(), func(t *testing.T) {
				f, task := baseCheckedTask(t, true)
				old, wt := task.Get("base_sha"), gitRepo{t, f.worktree()}
				cutOff(wt)
				onto, base := parentMoves[1].move(t, f) // squash-merged into main
				waitsOn := forOrigin
				if recorded {
					f.fakes.gh.Down = true
					waitsOn = forGitHub // it's met first
				} else {
					f.set(t, f.parent(), "status", "pr-open", "pr", parentPR)
					f.fakes.gh.PRs = append(f.fakes.gh.PRs, fakePR{URL: parentPR, Branch: parentBranch, State: "MERGED", Base: "main"})
				}
				holdsParentsWork := func() {
					t.Helper()
					if files := wt.git("ls-tree", "--name-only", testBranch, "parent.go", "parent2.go"); files != "parent.go\nparent2.go" {
						t.Errorf("of the parent's files the branch holds %q, want parent.go and parent2.go", files)
					}
				}
				before := f.branchState(t)
				f.wantWaitsOnlyToHandOver(t, task, step, waitsOn)
				f.wantUntouched(t, task, before)
				holdsParentsWork()
				f.wantPR(t, parentBranch)
				if st := f.parent().Status(); st != Merged {
					t.Errorf("the parent is %s, want merged", st)
				}

				f.reconnect(wt)
				f.fakes.gh.Down = false
				f.wantStarts(t, task, step)
				f.wantOn(t, task, onto, base, old, 1)
				holdsParentsWork()
				f.wantOnOrigin(t, base)
			})
		}
	}
}

// handedOverForRetarget is prTask's task handed over, its PR body written by
// the hand-over, then left with its PR on prBase, a branch other than the one
// it belongs on, as crew sync last read it. It gives back the PR's body.
func handedOverForRetarget(t *testing.T, prBase string) (testCrew, Task, string) {
	t.Helper()
	f, task, sha := prTask(t)
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	recordPRBody(t, task, "Adds paging.\n\n## Risk\nMedium: read the paging.\n")
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	f.unlock()
	body := f.fakes.gh.PRs[0].Body
	f.fakes.gh.PRs[0].Base = prBase
	for k, v := range map[string]string{"pr_base": prBase, "base_sha": gitRepo{t, f.repo}.git("rev-parse", "origin/main"), "pr_state": "open"} {
		if err := task.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	return f, task, body
}

// retargetToMain points the task's PR at main and records it, holding the ledger lock as
// the driver does.
func (f testCrew) retargetToMain(t *testing.T, task Task) (recorded bool, refused, err error) {
	t.Helper()
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.lock(); err != nil {
		t.Fatal(err)
	}
	defer f.unlock()
	return f.retargetAndRecord(p, task, "PR targets agent/old, not main", "main")
}

// branchState is everything a retarget must leave as it was: the task's
// branch here and on origin, and what its worktree holds, uncommitted changes
// included.
func (f testCrew) branchState(t *testing.T) string {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	return strings.Join([]string{
		gitRepo{t, f.repo}.git("rev-parse", "refs/heads/"+testBranch),
		gitRepo{t, f.origin}.git("rev-parse", "refs/heads/"+testBranch),
		wt.git("status", "--porcelain"),
		wt.git("diff", "HEAD"),
	}, "\n")
}

// While GitHub retargets a PR, another crew command takes the ledger lock at
// once, and what it writes stays.
func TestNoCrewCommandWaitsOnARetarget(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	var landed func()
	f.whileRuns([]string{"gh", "pr", "edit", testPR, "--base"}, func() { landed = f.logMeanwhile(t, task) })
	if recorded, refused, err := f.retargetToMain(t, task); !recorded || refused != nil || err != nil {
		t.Fatalf("retargetAndRecord = %v, %v, %v; want it recorded", recorded, refused, err)
	}
	if landed == nil {
		t.Fatal("crew never retargeted the PR")
	}
	landed()
	if task.Get("pr_base") != "main" {
		t.Errorf("pr_base %q after the retarget, want main", task.Get("pr_base"))
	}
}

// Once GitHub has retargeted the PR, crew records what it did from the
// ledger as it is then: a task moved to another base meanwhile has its PR's
// target recorded and a retarget to its new base still due, and a task that
// left pr-open, or has another PR, gets nothing recorded of it.
func TestARetargetRecordsWhatGitHubDidFromTheLedgerAsItIsThen(t *testing.T) {
	for _, c := range []struct {
		name      string
		meanwhile func(t *testing.T, f testCrew, task Task)
		recorded  bool
		prBase    string // the task's pr_base after
		due       string // the retarget crew says is due after
	}{
		{"moved to another base", func(t *testing.T, f testCrew, task Task) {
			gitRepo{t, f.repo}.git("push", "-q", "origin", "origin/main:refs/heads/agent/other")
			if err := task.Set("base", "agent/other"); err != nil {
				t.Error(err)
			}
		}, true, "main", "PR targets main, not agent/other"},
		{"set back to its worker", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
				t.Error(err)
			}
		}, false, "agent/old", "PR targets agent/old, not main"},
		{"given another PR", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("pr", "https://github.com/o/r/pull/99"); err != nil {
				t.Error(err)
			}
		}, false, "agent/old", "PR targets agent/old, not main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverForRetarget(t, "agent/old")
			f.whileRuns([]string{"gh", "pr", "edit", testPR, "--base"}, func() {
				other := f.another()
				defer other.unlock()
				if err := other.lock(); err != nil {
					t.Error(err)
					return
				}
				c.meanwhile(t, f, task)
			})
			if recorded, refused, err := f.retargetToMain(t, task); recorded != c.recorded || refused != nil || err != nil {
				t.Errorf("retargetAndRecord = %v, %v, %v; want it recorded: %v", recorded, refused, err, c.recorded)
			}
			if got := f.fakes.gh.PRs[0].Base; got != "main" {
				t.Fatalf("the PR targets %s, want main", got)
			}
			if pb := task.Get("pr_base"); pb != c.prBase {
				t.Errorf("pr_base %q, want %q", pb, c.prBase)
			}
			if due := f.branches("p").retargetReason(task, f.repo); due != c.due {
				t.Errorf("crew says %q is due, want %q", due, c.due)
			}
		})
	}
}

// A retarget is recorded in whatever status the task has, as long as it's the
// same once GitHub has answered.
func TestARetargetIsRecordedInAnyStatusThatStaysTheSame(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
		t.Fatal(err)
	}
	recorded, refused, err := f.retargetToMain(t, task)
	if !recorded || refused != nil || err != nil {
		t.Fatalf("retargetAndRecord = %v, %v, %v; want it recorded", recorded, refused, err)
	}
	if pb := task.Get("pr_base"); pb != "main" {
		t.Errorf("pr_base %q, want main", pb)
	}
	if says := "retarget (PR targets agent/old, not main): the PR targets main now"; !strings.Contains(contents(t, task.Doc), says) {
		t.Errorf("the Log doesn't say %q", says)
	}
}

// A retarget GitHub refuses records nothing, so it's still due.
func TestARetargetGitHubRefusesRecordsNothing(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	before := contents(t, task.Doc)
	f.fakes.gh.NoEdits = true
	recorded, refused, err := f.retargetToMain(t, task)
	if want := "GraphQL: Resource not accessible by integration (updatePullRequest)"; recorded || err != nil || refused == nil || refused.Error() != want {
		t.Errorf("retargetAndRecord = %v, %v, %v; want it refused, with %q", recorded, refused, err, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the refused retarget changed the task file to\n%s\nfrom\n%s", after, before)
	}
}

// A retarget whose crew command can't take the ledger lock back once GitHub has answered
// records nothing, so it's still due.
func TestARetargetThatCantTakeTheLockBackRecordsNothing(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	before := contents(t, task.Doc)
	other := f.another()
	defer other.unlock()
	f.whileRuns([]string{"gh", "pr", "edit", testPR, "--base"}, func() {
		if err := other.lock(); err != nil {
			t.Error(err)
		}
	})
	recorded, refused, err := f.retargetToMain(t, task)
	if want := "ledger is locked by another crew command"; recorded || refused != nil || err == nil || err.Error() != want {
		t.Errorf("retargetAndRecord = %v, %v, %v; want %q", recorded, refused, err, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the retarget changed the task file to\n%s\nfrom\n%s", after, before)
	}
}

// A retarget leaves what the task recorded for its PR, so the next hand-over,
// against the PR's new base, writes the same body.
func TestAHandOverAfterARetargetWritesTheSameBody(t *testing.T) {
	f, task, body := handedOverForRetarget(t, "agent/old")
	if recorded, refused, err := f.retargetToMain(t, task); !recorded || refused != nil || err != nil {
		t.Fatalf("retargetAndRecord = %v, %v, %v; want it recorded", recorded, refused, err)
	}
	f.fakes.gh.PRs[0].Body = ""
	// A review round takes the task out of pr-open.
	if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
		t.Fatal(err)
	}
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over after the retarget: %v", err)
	}
	f.unlock()
	if got := f.fakes.gh.PRs[0].Body; got != body {
		t.Errorf("the next hand-over wrote the PR body\n%s\nwant\n%s", got, body)
	}
}

// The driver notes the merge of a parent that crew sync hasn't seen, recording
// the change of status as its own, once.
func TestBaseCheckRecordsTheMergeOfAParentOnce(t *testing.T) {
	const parentPR = "https://github.com/o/r/pull/11"
	f, task := baseCheckedTask(t, true)
	parentSquashMerged(t, f)
	f.set(t, f.parent(), "status", "pr-open", "pr", parentPR)
	f.fakes.gh.PRs = append(f.fakes.gh.PRs, fakePR{URL: parentPR, Branch: parentBranch, State: "MERGED", Base: "main"})

	merges := func() (by []string) {
		t.Helper()
		history, err := f.parent().StatusHistory()
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range history {
			if r.StatusChanged().To == Merged {
				by = append(by, r.By)
			}
		}
		return by
	}
	before := len(merges())

	f.driveOn(t, f.enter(t, task, worker.Observing{}))
	f.driveOn(t, f.enter(t, task, worker.Observing{}))

	if merges := merges()[before:]; !slices.Equal(merges, []string{byCrewDrive}) {
		t.Errorf("the parent's merge is recorded by %q, want once, by %s", merges, byCrewDrive)
	}
}
