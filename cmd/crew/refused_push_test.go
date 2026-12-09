package main

import (
	"strings"
	"testing"
)

// refusedOnEveryPush has crew tick's restack of handedOverOnAParent's task,
// its parent having moved, refused by a pre-push hook on every push, and
// runs the tick whose push is refused first.
func refusedOnEveryPush(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, _ := handedOverOnAParent(t)
	f.workers("done", false)
	parentMoves[0].move(t, f)
	gitHook(t, f.repo, "pre-push", "echo 'pre-push: the build is broken' >&2; exit 1")
	f.tick(t)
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

// restackNote is what crew status says of the task's restack.
func (f testCrew) restackNote(task Task) string {
	return f.readBranches([]string{"p"})[task.Path].restackNote().text
}

// A restack whose push git refuses every time goes to a session on the 10th
// tick after the first refusal, counting the ticks whose busy worker held
// the push back, and the session is told what git said. crew status says the
// restack is stuck from the first refusal until a push goes through, and the
// session's push that does starts the count afresh.
func TestARestackWhosePushIsAlwaysRefusedGoesToASessionOnTheTenthTick(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	if note := f.restackNote(task); note != stuck {
		t.Errorf("after the first refusal, crew status says %q, want %q", note, stuck)
	}
	for n := 1; n <= 9; n++ {
		if n%3 == 0 {
			f.workers("working", true)
		} else {
			f.workers("done", false)
		}
		f.tick(t)
	}
	f.wantSessions(t, "by the 9th tick", 0)
	if note := f.restackNote(task); note != stuck {
		t.Errorf("by the 9th tick, crew status says %q, want %q", note, stuck)
	}

	f.workers("done", false)
	f.tick(t)
	f.wantSessions(t, "on the 10th tick", 1)
	for _, want := range []string{"git refused its push each time, for 10 ticks", "> pre-push: the build is broken"} {
		if prompt := f.lastPrompt(t); !strings.Contains(prompt, want) {
			t.Errorf("the session's prompt is\n%s\nwant it to say %q", prompt, want)
		}
	}
	if note := f.restackNote(task); note != stuck {
		t.Errorf("after the session started, crew status says %q, want %q", note, stuck)
	}

	f.tick(t)
	f.wantSessions(t, "on the 11th tick", 1)
	// The session settles the hook, and restacks as its prompt says.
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

	// The session's push ends the run: once the parent moves again, crew
	// status says only that the restack is due, and the next refusal starts
	// a fresh count of 10 ticks.
	parentMoves[0].move(t, f)
	gitRepo{t, f.repo}.git("fetch", "-q", "origin")
	if note, want := f.restackNote(task), "needs restack: "+parentTask+" moved"; note != want {
		t.Errorf("once the session pushed and the parent moved again, crew status says %q, want %q", note, want)
	}
	gitHook(t, f.repo, "pre-push", "echo 'pre-push: the build is broken' >&2; exit 1")
	for range 10 {
		f.tick(t)
	}
	f.wantSessions(t, "by the 9th tick after a refusal that followed the session's push", 1)
	f.tick(t)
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
		f.tick(t)
	}
	f.wantSessions(t, "by the 9th tick", 0)
	if note := f.restackNote(task); note != stuck {
		t.Errorf("by the 9th tick, crew status says %q, want %q", note, stuck)
	}
	f.tick(t)
	f.wantSessions(t, "on the 10th tick", 1)
}

// A worker busy on the 10th tick gets the session on the next tick that
// finds it free. Ticks stop being counted at the 10th, so a long wait adds
// no records.
func TestARefusedPushsSessionWaitsForABusyWorker(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	for range 9 {
		f.tick(t)
	}
	f.workers("working", true)
	for range 5 {
		f.tick(t)
	}
	f.wantSessions(t, "while the worker is busy", 0)
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	ticks := 0
	for _, r := range records {
		if r.RestackTick() != nil {
			ticks++
		}
	}
	if ticks != refusedPushTicks {
		t.Errorf("14 ticks after the first refusal, crew recorded %d of them; want %d", ticks, refusedPushTicks)
	}
	f.workers("done", false)
	f.tick(t)
	f.wantSessions(t, "once the worker is free", 1)
}

// crew tries the push once more before a session gets the restack: when git
// takes it on the 10th tick, crew makes the restack itself.
func TestARefusedPushThatGoesThroughOnTheTenthTickNeedsNoSession(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	for range 9 {
		f.tick(t)
	}
	gitHook(t, f.repo, "pre-push", "exit 0")
	f.tick(t)
	f.wantSessions(t, "on the 10th tick", 0)
	if why := f.branches("p").restackReason(task, f.repo); why != "" {
		t.Errorf("after the 10th tick crew says %q, want it restacked", why)
	}
}

// A push that goes through ends the run: a later refusal starts a fresh
// count of 10 ticks.
func TestARefusalAfterAPushWentThroughCountsAfresh(t *testing.T) {
	f, task := refusedOnEveryPush(t)
	for range 5 {
		f.tick(t)
	}
	gitHook(t, f.repo, "pre-push", "exit 0")
	f.tick(t)
	if why := f.branches("p").restackReason(task, f.repo); why != "" {
		t.Fatalf("once git took the push, crew says %q, want it restacked", why)
	}

	parentMoves[0].move(t, f)
	gitHook(t, f.repo, "pre-push", "echo 'pre-push: the build is broken' >&2; exit 1")
	f.tick(t)
	for range 9 {
		f.tick(t)
	}
	f.wantSessions(t, "on the 9th tick after the new refusal", 0)
	f.tick(t)
	f.wantSessions(t, "on the 10th tick after the new refusal", 1)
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
			f.tick(t)
			gitHook(t, f.repo, "pre-push", "exit 0")
			f.tick(t)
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
