package main

import (
	"strings"
	"testing"
)

// refusedOnEveryPush has crew's restack of handedOverOnAParent's task,
// its parent having moved, refused by a pre-push hook on every push, and
// runs the tick whose push is refused first.
func refusedOnEveryPush(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	gitHook(t, f.repo, "pre-push", "echo 'pre-push: the build is broken' >&2; exit 1")
	f.tickAndRestack(t)
	if _, refused := refusedRestack(task, f.repo); !refused {
		t.Fatal("the first tick's push wasn't refused")
	}
	return f, task
}

// stuck is what crew status says of a restack the hook in refusedOnEveryPush
// holds up.
const stuck = "restack stuck (" + parentTask + " moved): push refused: pre-push: the build is broken"

// wantSessions checks that the ticks so far started n sessions.
func (f testCrew) wantSessions(t *testing.T, when string, n int) {
	t.Helper()
	if got := len(f.fakes.claude.Launches); got != n {
		t.Fatalf("%s, %d session(s) started; want %d", when, got, n)
	}
}

// prNote is what crew status's row says of the task's PR: its merge check
// while the task is pr-open, and its notes otherwise.
func (f testCrew) prNote(task Task) string {
	pr := clearPR
	pr.Base = task.Base()
	reads := statusReads{workers: &workerList{}, branches: f.readBranches([]string{"p"})}
	s := &statusView{Crew: f.Crew, reads: reads, prs: map[string]prRead{task.PR(): {pr: pr}}}
	s.branches = f.branches("p")
	if m := s.mergeCheck(task, Agent{}); m != nil {
		return m.wording().text
	}
	return strings.Join(texts(s.prNotes(task)), "; ")
}

// wantNote checks that crew status's row says of the task's PR what it
// should, and nothing it shouldn't.
func (f testCrew) wantNote(t *testing.T, task Task, when, want, not string) {
	t.Helper()
	if note := f.prNote(task); !strings.Contains(note, want) || not != "" && strings.Contains(note, not) {
		t.Errorf("%s, crew status says %q of %s's PR (%s); want %q in it", when, note, task.ID(), task.Status(), want)
	}
}

// A restack whose push git refuses every time goes to a session on the 10th
// tick after the first refusal, counting the ticks whose busy worker held
// the push back, and the session is told what git said.
func TestARestackWhosePushIsAlwaysRefusedGoesToASessionOnTheTenthTick(t *testing.T) {
	f, _ := refusedOnEveryPush(t)
	for n := 1; n <= 9; n++ {
		if n%3 == 0 {
			f.workers("working", true)
		} else {
			f.workers("done", false)
		}
		f.tickAndRestack(t)
	}
	f.wantSessions(t, "by the 9th tick", 0)

	f.workers("done", false)
	f.tickAndRestack(t)
	f.wantSessions(t, "on the 10th tick", 1)
	for _, want := range []string{"git refused its push each time, for 10 ticks", "> pre-push: the build is broken"} {
		if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
			t.Errorf("the session's prompt is\n%s\nwant it to say %q", prompt, want)
		}
	}
	f.tickAndRestack(t)
	f.wantSessions(t, "on the 11th tick", 1)
}

// countTicksUpTo brings the count of ticks that task's refused push has held
// its restack up from 0 to n. The push refused first isn't one of them. It runs
// only crew restack --tick, which counts the tick, and not the restack, which would
// try the push again.
func (f testCrew) countTicksUpTo(t *testing.T, task Task, n int) {
	t.Helper()
	for range n {
		if err := f.restackTick(); err != nil {
			t.Fatalf("counting a refused tick: %v", err)
		}
	}
	if run, _ := refusedRestack(task, f.repo); run.ticks != n {
		t.Fatalf("crew counted %d refused ticks, want %d", run.ticks, n)
	}
}

// sessionGetsTheRefusedRestack has the 10th tick send refusedOnEveryPush's
// restack to a session.
func (f testCrew) sessionGetsTheRefusedRestack(t *testing.T, task Task) {
	t.Helper()
	f.countTicksUpTo(t, task, refusedPushTicks-1)
	f.tickAndRestack(t)
	f.wantSessions(t, "on the 10th tick", 1)
}

// sessionPushes has the session settle the hook refusedOnEveryPush set, make
// the restack its prompt gives, push it and hand the task over.
func (f testCrew) sessionPushes(t *testing.T, task Task) {
	t.Helper()
	gitHook(t, f.repo, "pre-push", "exit 0")
	wt := gitRepo{t, f.worktree()}
	lease := wt.git("rev-parse", "origin/"+testBranch)
	wt.git("rebase", "-q", "--onto", wt.git("rev-parse", "origin/"+parentBranch), task.Get("base_sha"))
	if err := cmdForcePush(f.Crew, []string{testTask, lease}); err != nil {
		t.Fatalf("the session's push: %v", err)
	}
	f.unlock()
	if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	f.workers("done", false)
}

// crew status says a restack is stuck from the first refusal, through the
// session that gets it, until a push goes through: once the session's push
// has, and the parent moves again, the restack is only due.
func TestCrewStatusSaysARestackIsStuckUntilAPushGoesThrough(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	f.wantNote(t, task, "after the first refusal", stuck, "")
	f.sessionGetsTheRefusedRestack(t, task)
	f.wantNote(t, task, "after the session started", stuck, "")
	f.sessionPushes(t, task)
	parentMoves[0].move(t, f)
	gitRepo{t, f.repo}.git("fetch", "-q", "origin")
	f.wantNote(t, task, "once the session pushed and the parent moved again", "needs restack: "+parentTask+" moved", "stuck")
}

// A session's push ends a run of refusals: the next refusal starts a fresh
// count of 10 ticks.
func TestASessionsPushStartsAFreshCountOfRefusedTicks(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	f.sessionGetsTheRefusedRestack(t, task)
	f.sessionPushes(t, task)
	parentMoves[0].move(t, f)
	gitHook(t, f.repo, "pre-push", "echo 'pre-push: the build is broken' >&2; exit 1")
	f.tickAndRestack(t) // its push is refused, which starts a fresh count
	f.countTicksUpTo(t, task, refusedPushTicks-1)
	f.wantSessions(t, "by the 9th tick after a refusal that followed the session's push", 1)
	f.tickAndRestack(t)
	f.wantSessions(t, "on the 10th tick after it", 2)
}

// The parent moving between refusals carries the count on: the session
// still starts on the 10th tick after the first refusal.
func TestARefusedPushsTicksCountOnWhenTheParentMoves(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	for n := 1; n <= 9; n++ {
		if n == 4 {
			parentMoves[0].move(t, f)
		}
		f.tickAndRestack(t)
	}
	f.wantSessions(t, "by the 9th tick", 0)
	f.wantNote(t, task, "by the 9th tick", stuck, "")
	f.tickAndRestack(t)
	f.wantSessions(t, "on the 10th tick", 1)
}

// A worker busy on the 10th tick gets the session on the next tick that
// finds it free.
func TestARefusedPushsSessionWaitsForABusyWorker(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	f.countTicksUpTo(t, task, refusedPushTicks-1)
	f.workers("working", true)
	for range 5 {
		f.tickAndRestack(t)
	}
	f.wantSessions(t, "while the worker is busy", 0)
	f.workers("done", false)
	f.tickAndRestack(t)
	f.wantSessions(t, "once the worker is free", 1)
}

// Ticks a refused push holds a restack up are counted up to the 10th: from
// then on, however long the restack waits, they add no records.
func TestRefusedTicksAreCountedUpToTheTenth(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	for range refusedPushTicks + 3 {
		if err := f.countRefusedTick(p, f.branches("p"), task); err != nil {
			t.Fatal(err)
		}
		f.unlock()
	}
	if run, _ := refusedRestack(task, f.repo); run.ticks != refusedPushTicks {
		t.Errorf("after %d ticks, crew counted %d; want %d", refusedPushTicks+3, run.ticks, refusedPushTicks)
	}
}

// crew lets go of the ledger lock while it pushes, so what changed while git
// refused the 10th tick's push is checked again before a session gets the
// restack: the task, its parent, its worktree and the project.
func TestARefusedPushStartsNoSessionForWhatChangedDuringThePush(t *testing.T) {
	changed := testTask + "'s restack onto "
	for _, c := range []struct {
		name, status, want string
		change             func(t *testing.T, f testCrew, task Task)
	}{
		{"the task abandoned", "abandoned", testTask + " is abandoned now; not restacking it",
			func(t *testing.T, f testCrew, task Task) {
				if err := task.SetStatus(Abandoned, "crew abandon"); err != nil {
					t.Fatal(err)
				}
			}},
		{"the parent abandoned", "pr-open", parentTask + " is abandoned; give " + testTask + " another base with 'crew set " + testTask + " base <branch>' and tell its worker",
			func(t *testing.T, f testCrew, task Task) {
				if err := f.parent().SetStatus(Abandoned, "crew abandon"); err != nil {
					t.Fatal(err)
				}
			}},
		{"the worktree moved", "pr-open", changed,
			func(t *testing.T, f testCrew, task Task) {
				task.Set("worktree", t.TempDir())
			}},
		{"the project paused", "pr-open", "p is paused; 'crew resume --project p' lets its work go on",
			func(t *testing.T, f testCrew, task Task) {
				writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused")
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task := refusedOnEveryPush(t)
			// The 10th tick is counted too, so the restack below is the one
			// that would send the session.
			f.countTicksUpTo(t, task, refusedPushTicks)
			hold, started, release := shellHold(t, "crew never pushed")
			gitHook(t, f.repo, "pre-push", hold+"; echo 'pre-push: the build is broken' >&2; exit 1")
			restacked := f.restackInBackground()
			started()
			other := f.another()
			if err := other.lock(); err != nil {
				t.Fatal(err)
			}
			c.change(t, f, task)
			other.unlock()

			release()
			if err := restacked(); err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("the restack = %v, want it to start %q", err, c.want)
			}
			f.wantSessions(t, "after the push", 0)
			if st := task.Status(); string(st) != c.status {
				t.Errorf("the task is %s, want %s", st, c.status)
			}
		})
	}
}

// crew tries the push once more before a session gets the restack: when git
// takes it on the 10th tick, crew makes the restack itself.
func TestARefusedPushThatGoesThroughOnTheTenthTickNeedsNoSession(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	f.countTicksUpTo(t, task, refusedPushTicks-1)
	gitHook(t, f.repo, "pre-push", "exit 0")
	f.tickAndRestack(t)
	f.wantSessions(t, "on the 10th tick", 0)
	if why := f.branches("p").restackReason(task, f.repo); why != "" {
		t.Errorf("after the 10th tick crew says %q, want it restacked", why)
	}
}

// A restack whose push fails follows the parent when it moves again before a
// push goes through: once git takes the push, a tick makes the restack onto
// where the parent is then, with only the task's own commits on it, and no
// session.
func TestARestackWhosePushFailsFollowsAParentThatMovesAgain(t *testing.T) {
	for _, m := range []int{0, 2} { // new commits, a rebase
		t.Run(parentMoves[m].name, func(t *testing.T) {
			f, task := refusedOnEveryPush(t)
			onto, _ := parentMoves[m].move(t, f)
			f.tickAndRestack(t)
			gitHook(t, f.repo, "pre-push", "exit 0")
			f.tickAndRestack(t)
			if why := f.branches("p").restackReason(task, f.repo); why != "" || task.Get("base_sha") != onto {
				t.Errorf("after the tick crew says %q, with base_sha %s; want it restacked onto %s", why, task.Get("base_sha"), onto)
			}
			if own := (gitRepo{t, f.origin}).git("log", "--format=%s", onto+".."+testBranch); own != "sort\npage" {
				t.Errorf("origin's branch has\n%s\nover %s; want the task's own commits, sort and page", own, onto)
			}
			f.wantSessions(t, "once git took the push", 0)
		})
	}
}
