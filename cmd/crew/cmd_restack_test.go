package main

import (
	"cmp"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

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
	f.stoppedRestack(t, task, f.tipOf(t, parentBranch), parentBranch, restackStops[3].stop)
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

// While another crew command works in the task's worktree, crew restack
// refuses, to be run again later, and changes nothing.
func TestRestackWaitsWhileAnotherCrewCommandWorksInTheWorktree(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	parentMoves[0].move(t, f)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.worktreeLock(p, task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	before := contents(t, task.Doc)

	err = cmdRestack(f.Crew, []string{testTask})
	var waits *exitError
	if want := "another crew command is working in 001-task's worktree; this one can run once it's done"; !errors.As(err, &waits) || waits.code != exitNotYet || err.Error() != want {
		t.Errorf("restack = %v, want it to exit %d saying %q", err, exitNotYet, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the restack changed the task file to\n%s\nfrom\n%s", after, before)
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

// restackFinish runs crew restack --finish on the task, as a person does.
func (f testCrew) restackFinish() error {
	return cmdRestack(f.Crew, []string{testTask, "--finish"})
}

// A base someone gave the task is followed once crew restack --finish has finished a
// stopped restack there. The driver has no move to it left to make.
func TestARestackOntoAGivenBaseFollowsIt(t *testing.T) {
	f, task := stoppedOntoAGivenBase(t)
	if err := f.restackFinish(); err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	if given := items(recordsAfter(t, task, 0), kindBaseGiven); len(given) != 1 || given[0].Open() {
		t.Errorf("the bases given are %+v, want one, followed", given)
	}
}

// A restack's end and the given base it settles go on record together, or not at all.
func TestARestackEndsInOneWrite(t *testing.T) {
	f, task := stoppedOntoAGivenBase(t)
	recorded := len(recordsAfter(t, task, 0))
	failWrites(t, "restack_ended")
	if err := f.restackFinish(); err == nil {
		t.Fatal("the restack's end was written, want its write to fail")
	}
	if left := recordsAfter(t, task, recorded); len(left) != 0 {
		t.Errorf("the write that failed left %+v on record, want nothing", left)
	}
}

// stoppedOntoAGivenBase is a task whose driver was stopped in its restack onto a base
// that someone gave it, with the rebase on both branches.
func stoppedOntoAGivenBase(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, _ := handedOverOnAParent(t)
	parentSquashMerged(t, f)
	f.otherTask(t, otherBranch)
	f.giveBase(t, task, otherBranch)
	f.stoppedRestack(t, task, f.tipOf(t, otherBranch), otherBranch, restackStops[3].stop)
	return f, task
}

// A task given another branch once origin has the old one's rebase keeps its
// worktree on the new one, and its base: crew restack --finish ends the restack,
// and records nothing else.
func TestACutShortRestackLeavesATaskOnItsNewBranch(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	old := task.Get("base_sha")
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", testBranch)
	wt.git("switch", "-q", "-c", "renamed")
	f.set(t, task, "branch", "renamed")

	if err := f.restackFinish(); err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	if on := wt.git("symbolic-ref", "--short", "HEAD"); on != "renamed" {
		t.Errorf("the worktree is on %s, want it left on renamed", on)
	}
	if at := task.Get("base_sha"); at != old || task.Base() != parentBranch {
		t.Errorf("the task's base is %s at %s, want %s at %s", task.Base(), at, parentBranch, old)
	}
	if task.restacking() {
		t.Error("the restack is still open")
	}
}

// crew restack --finish leaves a restack it can't finish open, for the next one.
func TestARestackThatCantBeFinishedStaysOpen(t *testing.T) {
	for name, c := range map[string]struct {
		stop int // of restackStops
		but  func(t *testing.T, f testCrew, onto string)
		says string
	}{
		"the branch here went on once origin had the rebase": {2, func(t *testing.T, f testCrew, _ string) {
			wt := gitRepo{t, f.worktree()}
			wt.git("switch", "-q", testBranch)
			wt.commit("since", "since.go", "package a // since\n")
		}, "here may hold changes that origin's doesn't"},
		"the base can't be recorded": {3, func(t *testing.T, _ testCrew, onto string) {
			failWrites(t, "base_sha: "+onto)
		}, "couldn't record its base: no space left on device"},
		"its end can't be recorded": {3, func(t *testing.T, _ testCrew, _ string) {
			failWrites(t, "restack_ended")
		}, "couldn't record how " + testTask + "'s restack ended (no space left on device)"},
		"its end can't be recorded, with no rebase to keep": {1, func(t *testing.T, _ testCrew, _ string) {
			failWrites(t, "restack_ended")
		}, "couldn't record how " + testTask + "'s restack ended (no space left on device)"},
		"its end can't be committed": {3, func(t *testing.T, f testCrew, _ string) {
			gitHook(t, f.Home, "pre-commit", "exit 1")
		}, "couldn't record how " + testTask + "'s restack ended ("},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			onto, base := parentMoves[1].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[c.stop].stop)
			c.but(t, f, onto)

			if err := f.restackFinish(); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("restack --finish = %v, want %q in it", err, c.says)
			}
			if !task.restacking() || strings.Contains(contents(t, task.Doc), "gave it up") {
				t.Error("crew gave the restack up, want it left open")
			}
		})
	}
}

// Once the end of a restack it gave up is on record, crew restack --finish has done its
// work. When it can't log that then, it says so in a warning, and doesn't fail.
func TestRestackFinishOnlyWarnsWhenItCantLogWhatItGaveUp(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[1].stop)
	gitHook(t, f.Home, "post-commit", "echo laptop >host") // the crew moves once the end is committed

	said := watchTerminal(t)
	err := f.restackFinish()
	out := said()
	if err != nil || task.restacking() {
		t.Errorf("restack --finish = %v, with the restack open: %v; want no error, and it ended", err, task.restacking())
	}
	for _, want := range []string{"crew couldn't log ", "gave it up", "crew runs on laptop"} {
		if !strings.Contains(out, want) {
			t.Errorf("restack --finish said\n%s\nwant %q in it", out, want)
		}
	}
}

// A rebase that origin has is finished from there, whatever the worktree holds: a
// worktree made again starts from the branch here, which may be older than origin's,
// as it may be on a machine the crew moved to.
func TestACutShortRestackThatOriginHasIsFinishedFromOrigin(t *testing.T) {
	for _, c := range []struct {
		name   string
		strand func(t *testing.T, f testCrew, wt gitRepo)
	}{
		{"with the worktree made again from the branch here", func(t *testing.T, f testCrew, wt gitRepo) {
			gitRepo{t, f.repo}.git("worktree", "remove", "--force", wt.repo)
		}},
		{"with the worktree on an older commit of the branch", func(t *testing.T, f testCrew, wt gitRepo) {
			wt.git("switch", "-q", "-C", testBranch, "HEAD~1")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			onto, base := parentMoves[0].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
			wt := gitRepo{t, f.worktree()}
			c.strand(t, f, wt)
			pushed := (gitRepo{t, f.origin}).git("rev-parse", testBranch)
			pushes := countPushes(t, f)

			if err := f.restackFinish(); err != nil {
				t.Fatalf("restack --finish: %v", err)
			}
			if got := (gitRepo{t, f.Home}).git("log", "-1", "--format=%s"); got != "drive "+testTask+": restack settled" {
				t.Errorf("the ledger's last commit is %q, want the restack's", got)
			}
			if records := recordsAfter(t, task, 0); records[len(records)-1].By != "crew restack" {
				t.Errorf("the restack's end is by %q, want crew restack", records[len(records)-1].By)
			}
			if n := pushes(); n != 0 {
				t.Errorf("crew pushed %d time(s), want none", n)
			}
			if here, there := wt.git("rev-parse", testBranch), (gitRepo{t, f.origin}).git("rev-parse", testBranch); here != pushed || there != pushed {
				t.Errorf("the branch is at %s here and %s on origin, want both at the commit pushed, %s", here, there, pushed)
			}
			if sha := task.Get("base_sha"); sha != onto {
				t.Errorf("base_sha is %s, want %s", sha, onto)
			}
			if task.restacking() {
				t.Error("the restack is still open")
			}
		})
	}
}

// crew restack --finish on a machine without the task's worktree makes it there, on the
// branch as origin has it, or from its base when origin has none of it. The Log says which.
func TestRestackFinishMakesAMissingWorktree(t *testing.T) {
	for name, c := range map[string]struct {
		tool     string
		unpushed bool // origin has no branch of the task's
		says     string
	}{
		"with git":       {tool: "git", says: "recreated worktree from origin/" + testBranch},
		"with Worktrunk": {tool: "worktrunk", says: "recreated worktree from origin/" + testBranch},
		"never pushed":   {tool: "git", unpushed: true, says: "started over: " + testBranch + " was never pushed from another machine"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.setting(t, "WORKTREE_TOOL="+c.tool)
			onto, base := parentMoves[0].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
			f.movesHere(t, task)
			start := f.originsBranch(t)
			if c.unpushed {
				gitRepo{t, f.origin}.git("update-ref", "-d", "refs/heads/"+testBranch)
				start = f.tipOf(t, parentBranch)
			}

			if err := f.restackFinish(); err != nil {
				t.Fatalf("restack --finish: %v", err)
			}
			f.wantWorktree(t, task, start)
			if !logged(task, c.says) {
				t.Errorf("the Log doesn't say %q:\n%s", c.says, task.Section("## Log"))
			}
			if c.unpushed && task.Get("base_sha") != start {
				t.Errorf("base_sha is %q, want where the branch started over, %s", task.Get("base_sha"), start)
			}
		})
	}
}

// When origin doesn't answer, crew restack --finish says so, and makes a missing
// worktree from what crew last fetched.
func TestRestackFinishMakesAMissingWorktreeWhileOriginIsSilent(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
	f.losesItsFolder(t)
	gitRepo{t, f.repo}.git("remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
	shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)

	said := watchTerminal(t)
	err := f.restackFinish()
	if out, want := said(), "git fetch origin failed: origin didn't answer within 300ms; using local refs"; err != nil || !strings.Contains(out, want) {
		t.Errorf("restack --finish = %v, saying\n%s\nwant no error, and %q", err, out, want)
	}
	f.wantWorktree(t, task, f.originsBranch(t))
	if says := "recreated worktree on the local branch " + testBranch; !logged(task, says) {
		t.Errorf("the Log doesn't say %q:\n%s", says, task.Section("## Log"))
	}
}

// A missing worktree that can't be made leaves the restack open, and crew restack
// --finish says why.
func TestRestackFinishWhenTheWorktreeCantBeMade(t *testing.T) {
	for tool, c := range map[string]struct {
		breaks func(t *testing.T, f testCrew)
		says   string
	}{
		"git": {func(t *testing.T, f testCrew) {
			gitRepo{t, f.repo}.git("worktree", "add", "-q", filepath.Join(t.TempDir(), "other"), testBranch)
		}, "git couldn't create the worktree: fatal: '" + testBranch + "' is already used by worktree at"},
		"worktrunk": {func(_ *testing.T, f testCrew) { f.fakes.wt.Unapproved = true },
			"✗ Cannot prompt for approval in non-interactive environment"},
	} {
		t.Run(tool, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.setting(t, "WORKTREE_TOOL="+tool)
			onto, base := parentMoves[0].move(t, f)
			f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
			f.losesItsFolder(t)
			c.breaks(t, f)

			if err := f.restackFinish(); err == nil || !strings.Contains(err.Error(), c.says) {
				t.Errorf("restack --finish = %v, want %q in it", err, c.says)
			}
			f.wantNoWorktree(t)
			if !task.restacking() {
				t.Error("the restack has ended")
			}
		})
	}
}

// A driver pushes its rebase only once the restack has ended. So a rebase the branch here
// doesn't have was never pushed, and crew restack --finish gives it up without waiting for
// origin: the branch and the task's base stay where they were. It says that it went by
// what crew last fetched.
func TestACutShortRestackThatWasNeverPushedDoesntWaitForOrigin(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[0].move(t, f)
	before := f.whereItIs(t, task)
	reason := f.stoppedRestack(t, task, onto, base, restackStops[1].stop)
	f.goAway(t)

	said := watchTerminal(t)
	err := f.restackFinish()
	if out := said(); err != nil || !strings.Contains(out, "git fetch origin failed: ") {
		t.Errorf("restack --finish = %v, saying\n%s\nwant no error, and a warning that it couldn't fetch", err, out)
	}
	if n := restacks(t, task); n != 1 {
		t.Errorf("%d restacks are on record, want one", n)
	}
	if at := f.whereItIs(t, task); at != before {
		t.Errorf("the work is at %s, want it left at %s", at, before)
	}
	if says := "restack (" + reason + "): crew was stopped partway, and gave it up: neither the branch here nor origin's, as last fetched, has its rebase"; !strings.Contains(contents(t, task.Doc), says) {
		t.Errorf("the Log doesn't say %q", says)
	}
}

// A rebase the branch here has is kept while origin is away, as the next driver keeps
// it: crew restack --finish records the task's base for it, and moves neither branch.
func TestACutShortRestackTheBranchHereHasDoesntWaitForOrigin(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[1].stop)
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", "-C", testBranch)
	here, there := wt.git("rev-parse", testBranch), f.originsBranch(t)
	comeBack := f.goAway(t)

	if err := f.restackFinish(); err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	comeBack()
	if at, on := wt.git("rev-parse", testBranch), f.originsBranch(t); at != here || on != there {
		t.Errorf("the branch is at %s here and %s on origin, want it left at %s and %s", at, on, here, there)
	}
	if task.Base() != base || task.Get("base_sha") != onto || task.restacking() {
		t.Errorf("the task's base is %s at %s, with the restack open: %v; want %s at %s, and it ended", task.Base(), task.Get("base_sha"), task.restacking(), base, onto)
	}
}

// Someone else can rebase the branch onto the same commit, and push it, once
// crew was stopped before its own push. Origin's branch then has the shape of
// crew's rebase, and isn't it: crew restack --finish gives the restack up, and
// neither branch moves.
func TestACutShortRestackIsntTakenForSomeoneElsesRebase(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	old := task.Get("base_sha")
	onto, base := parentMoves[1].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[1].stop)
	wt := gitRepo{t, f.worktree()}
	here := wt.git("rev-parse", testBranch)

	theirs := gitRepo{t, filepath.Join(t.TempDir(), "theirs")}
	wt.git("clone", "-q", "--branch", testBranch, f.origin, theirs.repo)
	theirs.git("rebase", "-q", "--signoff", "--onto", onto, old) // no commit has crew's SHA
	theirs.git("push", "-q", "--force", "origin", testBranch)
	there := f.originsBranch(t)

	if err := f.restackFinish(); err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	if n := restacks(t, task); n != 1 {
		t.Errorf("%d restacks are on record, want one", n)
	}
	if at, on := wt.git("rev-parse", testBranch), f.originsBranch(t); at != here || on != there {
		t.Errorf("the branch is at %s here and %s on origin, want it left at %s and %s", at, on, here, there)
	}
	if at := task.Get("base_sha"); at != old {
		t.Errorf("base_sha is %s, want it left at %s", at, old)
	}
}

// The driver leaves a restack to a person when its record doesn't explain the branches.
// The crew restack --finish it tells them to run gives that restack up, and moves neither
// branch.
func TestRestackFinishGivesUpARestackItsRecordDoesntExplain(t *testing.T) {
	for name, c := range map[string]struct {
		rebased string // the commit on record for the rebase, when it isn't the one made
		then    func(t *testing.T, f testCrew, task Task)
	}{
		"of another branch": {then: func(t *testing.T, f testCrew, task Task) {
			gitRepo{t, f.repo}.git("branch", "renamed", testBranch)
			f.set(t, task, "branch", "renamed")
		}},
		"with a commit since on the branch here": {then: func(t *testing.T, f testCrew, _ Task) {
			clone := gitRepo{t, f.repo}
			since := clone.git("commit-tree", "-p", testBranch, "-m", "since", testBranch+"^{tree}")
			clone.git("update-ref", "refs/heads/"+testBranch, since)
		}},
		"with a rebase this machine doesn't have": {rebased: strings.Repeat("1", 40)},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			old := task.Get("base_sha")
			onto, base := parentMoves[1].move(t, f)
			f.stoppedRestack(t, task, onto, base, func(t *testing.T, wt gitRepo, onto, cut string) string {
				return cmp.Or(c.rebased, restackStops[1].stop(t, wt, onto, cut))
			})
			if c.then != nil {
				c.then(t, f, task)
			}
			clone := gitRepo{t, f.repo}
			here, there := clone.git("rev-parse", testBranch), f.originsBranch(t)

			if err := f.restackFinish(); err != nil {
				t.Fatalf("restack --finish: %v", err)
			}
			if at, on := clone.git("rev-parse", testBranch), f.originsBranch(t); at != here || on != there {
				t.Errorf("the branch is at %s here and %s on origin, want it left at %s and %s", at, on, here, there)
			}
			if task.restacking() || detached(f.worktree()) || task.Get("base_sha") != old {
				t.Errorf("the restack is open: %v, the worktree is on no branch: %v, and base_sha is %s; want it given up, on a branch, with %s", task.restacking(), detached(f.worktree()), task.Get("base_sha"), old)
			}
		})
	}
}

// crew restack --finish on a machine that doesn't run the crew leaves the
// worktree alone: a rebase crew was stopped in stays where it stopped.
func TestACutShortRestackWaitsForTheMachineThatRunsTheCrew(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
	writeFile(t, f.Crew, "laptop\n", "host")

	err := f.restackFinish()
	if want := "crew runs on laptop; this machine can only read (crew host up --take moves it here)"; err == nil || err.Error() != want {
		t.Errorf("restack --finish = %v, want %q", err, want)
	}
	wt := gitRepo{t, f.worktree()}
	if !isDir(wt.git("rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")) {
		t.Error("the rebase crew was stopped in is gone")
	}
}

// A restack crew was stopped in is finished in the task's worktree, even when
// the task file names another by the time crew has fetched to see whether
// origin has it.
func TestACutShortRestackStaysInTheTasksWorktree(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	onto, base := parentMoves[0].move(t, f)
	f.stoppedRestack(t, task, onto, base, restackStops[0].stop)
	elsewhere := filepath.Join(t.TempDir(), "elsewhere")
	gitRepo{t, f.repo}.git("worktree", "add", "-q", "-b", "elsewhere", elsewhere)
	started, release := holdFetch(t, f)
	finished := make(chan error, 1)
	go func() { finished <- f.restackFinish() }()
	started()
	other := f.another()
	if err := other.lock(); err != nil {
		t.Fatal(err)
	}
	if err := task.Set("worktree", elsewhere); err != nil {
		t.Fatal(err)
	}
	other.unlock()

	release()
	if err := <-finished; err != nil {
		t.Fatalf("restack --finish: %v", err)
	}
	wt := gitRepo{t, f.worktree()}
	if isDir(wt.git("rev-parse", "--path-format=absolute", "--git-path", "rebase-merge")) {
		t.Error("the rebase crew was stopped in is still there")
	}
	if head, _ := git(wt.repo, "symbolic-ref", "--quiet", "--short", "HEAD"); head != testBranch {
		t.Errorf("the task's worktree is on %q, want %s", head, testBranch)
	}
	if head := (gitRepo{t, elsewhere}).git("symbolic-ref", "--short", "HEAD"); head != "elsewhere" {
		t.Errorf("the other worktree is on %s, want elsewhere", head)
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
