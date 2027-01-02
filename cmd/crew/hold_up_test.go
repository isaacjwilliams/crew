package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Ages on either side of holdUpBound, and what a clause says of the later one.
const (
	underBound = holdUpBound - time.Hour
	pastBound  = holdUpBound + time.Hour
)

// tickTells runs crew tick with no driver started, and gives the news it wrote of what
// keeps work from origin or GitHub, and the project's line after it.
func (f testCrew) tickTells(t *testing.T) (news []string, line string) {
	t.Helper()
	recordSteps(t)
	news = f.newsOfDoing(func() { f.tickProjects("p", false, &tickNews{c: f.Crew, scope: "p"}) })
	return news, projectLine(readReport(f.another(), "p").Projects[0])
}

// wantHoldUpTold runs a tick, and checks its news and the project's line. Each wanted line of
// news and each part of the project's line is given as text it holds.
func (f testCrew) wantHoldUpTold(t *testing.T, news []string, line ...string) {
	t.Helper()
	told, shown := f.tickTells(t)
	if len(told) != len(news) {
		t.Errorf("the tick told\n%s\nwant %d line(s)", strings.Join(told, "\n"), len(news))
	} else {
		for i := range news {
			if !strings.Contains(told[i], news[i]) {
				t.Errorf("the tick told %q, want %q in it", told[i], news[i])
			}
		}
	}
	for _, part := range line {
		if !strings.Contains(shown, part) {
			t.Errorf("the project's line is %q, want %q in it", shown, part)
		}
	}
	if len(line) == 0 && shown != "p" {
		t.Errorf("the project's line is %q, want only its name", shown)
	}
}

// heldUp is what holds up the project's tasks now, in words.
func (f testCrew) heldUp(t *testing.T) string {
	t.Helper()
	p, err := f.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	return f.findHoldUp(p, f.tasks("p")).heldUp()
}

// returnedAgo puts the task in OpeningPR with a call that returned that long ago.
func (f testCrew) returnedAgo(t *testing.T, task Task, ago time.Duration) (since string) {
	t.Helper()
	at := time.Now().Add(-ago)
	f.movedAt(t, task, at, "dispatch", worker.OpeningPR{})
	call := f.startCall(t, task, "s", at)
	head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
	add(t, task, Record{At: at, Payload: &CallEnded{Call: call.ID, Outcome: callReturned, Result: []byte(prText), Head: head}})
	return sinceWhen(at)
}

// commitAgo commits a file to wt as if that long ago.
func commitAgo(t *testing.T, wt gitRepo, ago time.Duration, file string) (since string) {
	t.Helper()
	at := time.Now().Add(-ago)
	t.Setenv("GIT_COMMITTER_DATE", at.Format(time.RFC3339))
	wt.commit("add "+file, file, file)
	return sinceWhen(at)
}

// The user hears once that origin is gone, when a task has waited on it past the bound.
// Another task that joins it, and other words from git, change the project's line alone.
func TestALongWaitIsToldOnce(t *testing.T) {
	f, task := openingTask(t)
	wt := gitRepo{t, task.Worktree()}
	a := watched(t, agenttest.Returns(prText))
	drive := func() {
		t.Helper()
		if err := f.driveWith(task, a); err != nil {
			t.Fatal(err)
		}
	}
	cutOff(wt)

	f.returnedAgo(t, task, underBound)
	drive()
	f.wantHoldUpTold(t, nil)

	since := f.returnedAgo(t, task, pastBound)
	drive()
	held := "held up for over 2h: " + testTask + " waits on origin " + since
	gone := filepath.Join(filepath.Dir(wt.repo), "gone")
	tries, err := f.lastTries(task)
	if err != nil {
		t.Fatal(err)
	}
	f.wantHoldUpTold(t, []string{held + "; " + testTask + "'s last try (" + clock(tries.Step.At) + ") said: fatal: '" + gone + "'"}, held, gone)

	other := f.otherTask(t, otherBranch)
	movedAt := time.Now().Add(-pastBound)
	f.movedAt(t, other, movedAt, "dispatch", worker.HandingOver{})
	driver{Crew: f.Crew, task: other}.keepStepTry(gitHubWait("HTTP 401: Bad credentials"))
	f.wantHoldUpTold(t, nil, held+", 002-other waits on GitHub "+sinceWhen(movedAt)+"; 002-other's last try", "said: HTTP 401: Bad credentials")

	f.enter(t, other, worker.WithUser{})
	f.reconnect(wt)
	drive()
	f.wantHoldUpTold(t, nil)
}

// GitHub that refuses every call, and GitHub that refuses only to open a PR, hold up a
// task alike, and gh's words say which.
func TestALongWaitOnGitHubHoldsUp(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		refuse func(f testCrew)
		said   string
	}{
		"every call":        {func(f testCrew) { f.fakes.gh.Down = true }, "error connecting"},
		"only to open a PR": {func(f testCrew) { f.fakes.gh.CreateFails = "GraphQL: PRs are limited" }, "PRs are limited"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingTask(t)
			c.refuse(f)
			since := f.returnedAgo(t, task, pastBound)
			if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err != nil {
				t.Fatal(err)
			}
			waits := testTask + " waits on GitHub " + since
			if held := f.heldUp(t); !strings.Contains(held, waits) || !strings.Contains(held, c.said) {
				t.Errorf("the project is %q, want %q and %q in it", held, waits, c.said)
			}
		})
	}
}

// Old commits that origin lacks hold up a project only when origin doesn't take them. It
// isn't asked to while a call runs: then it has to answer, and the last try before the call
// can't have failed.
func TestLongUnpushedWorkHoldsUp(t *testing.T) {
	for name, c := range map[string]struct {
		age  time.Duration
		does func(t *testing.T, f testCrew, task Task, wt gitRepo)
		said string // what the last try said, "" when nothing is held up
	}{
		"origin gone": {pastBound, func(t *testing.T, f testCrew, task Task, wt gitRepo) {
			cutOff(wt)
			f.enter(t, task, worker.WithUser{})
			f.driveOn(t, task)
		}, "fatal: "},
		"origin gone, the commits recent": {underBound, func(t *testing.T, f testCrew, task Task, wt gitRepo) {
			cutOff(wt)
			f.enter(t, task, worker.WithUser{})
			f.driveOn(t, task)
		}, ""},
		"a call running, origin gone": {pastBound, func(t *testing.T, f testCrew, task Task, wt gitRepo) {
			cutOff(wt)
			runsACall(t, f.Crew, task, worker.Implementing{})
		}, "fatal: "},
		"a call running, origin answering": {pastBound, func(t *testing.T, f testCrew, task Task, _ gitRepo) {
			runsACall(t, f.Crew, task, worker.Implementing{})
		}, ""},
		"a call running, origin answering but not the fetch": {pastBound, func(t *testing.T, f testCrew, task Task, wt gitRepo) {
			wt.git("config", "--add", "remote.origin.fetch", "+refs/heads/gone:refs/remotes/origin/gone")
			f.enter(t, task, worker.WithUser{})
			f.driveOn(t, task)
			runsACall(t, f.Crew, task, worker.Implementing{})
		}, "couldn't find remote ref refs/heads/gone"},
		"a call running, origin answering but refusing pushes": {pastBound, func(t *testing.T, f testCrew, task Task, _ gitRepo) {
			f.refusePushes(t)
			f.enter(t, task, worker.WithUser{})
			f.driveOn(t, task)
			runsACall(t, f.Crew, task, worker.Implementing{})
		}, "pushes are paused"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			wt := gitRepo{t, task.Worktree()}
			since := commitAgo(t, wt, c.age, "a.txt")
			c.does(t, f, task, wt)
			held, want := f.heldUp(t), ""
			if c.said != "" {
				want = testTask + " has 1 commit only on this machine " + since + "; " + testTask + "'s last try ("
			}
			if !strings.Contains(held, want) || !strings.Contains(held, c.said) || (held != "") != (c.said != "") {
				t.Errorf("the project is %q, want %q and %q in it", held, want, c.said)
			}
		})
	}
}

// pushedFromElsewhere is a task whose branch on origin holds a commit that the branch
// here never had.
func pushedFromElsewhere(t *testing.T) (f testCrew, task Task, wt gitRepo) {
	t.Helper()
	f = newTestCrew(t, "git")
	task = f.task(t)
	wt = gitRepo{t, task.Worktree()}
	wt.commit("ours", "a.txt", "a")
	f.pushFromElsewhere(t, testBranch, "b.txt", "b")
	wt.git("fetch", "-q", "origin")
	f.enter(t, task, worker.WithUser{})
	return f, task, wt
}

// A branch that someone else pushed to is told at the first tick that finds it, and
// only then.
func TestABranchPushedFromElsewhereIsToldAtOnce(t *testing.T) {
	f, _, wt := pushedFromElsewhere(t)
	told := testTask + ": origin's " + testBranch + " is at " + wt.git("rev-parse", "origin/"+testBranch)
	f.wantHoldUpTold(t, []string{told}, told, "someone else pushed it")
	f.wantHoldUpTold(t, nil, told)
}

// A restack that crew was stopped in may have left its rebase on origin's branch alone.
// The task's driver brings the one here to it, so the user isn't asked to.
func TestAStoppedRestackIsNoHoldUp(t *testing.T) {
	f, task := baseCheckedTask(t, true)
	onto, base := parentMoves[1].move(t, f)
	f.enter(t, task, worker.WithUser{})
	f.stoppedRestack(t, task, onto, base, restackStops[2].stop)
	f.wantHoldUpTold(t, nil)
}

// crew tries no step's work on a paused project. So a hold-up lasts through a pause, and
// isn't told again after it. It clears once a try works.
func TestAHoldUpLastsThroughAPause(t *testing.T) {
	f, task, _ := waitsToHandOver(t)
	held := testTask + " waits on GitHub"
	f.wantHoldUpTold(t, []string{held}, held)
	pause(t, f, "p")
	f.wantHoldUpTold(t, nil, "paused", held)
	unpause(t, f, "p")
	f.wantHoldUpTold(t, nil, held)
	f.fakes.gh.Down = false
	f.driveOn(t, task)
	f.wantHoldUpTold(t, nil)
}

// A machine that doesn't run the crew can't know whether a hold-up it once found has
// cleared, so its status shows none.
func TestAnotherMachineShowsNoHoldUp(t *testing.T) {
	f, _, _ := waitsToHandOver(t)
	if _, line := f.tickTells(t); !strings.Contains(line, "held up") {
		t.Fatalf("the project's line is %q, want what holds it up", line)
	}
	f.Host = "laptop"
	if line := projectLine(readReport(f.Crew, "p").Projects[0]); line != "p" {
		t.Errorf("the project's line is %q, want only its name", line)
	}
}

// What the last tick kept can be unreadable. The next tick writes it anew, also when
// nothing is held up by then.
func TestATickReplacesAHoldUpItCantRead(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	if err := keep(f.holdUpFile("p"), "no hold-up"); err != nil {
		t.Fatal(err)
	}
	f.wantHoldUpTold(t, nil)
}

// News that can't be recorded is told at the next tick, and meanwhile the project's line
// shows what it was to say.
func TestAHoldUpsNewsWaitsUntilItCanBeRecorded(t *testing.T) {
	for name, c := range map[string]struct {
		holdsUp func(t *testing.T) testCrew
		told    string
	}{
		"a long wait": {func(t *testing.T) testCrew {
			f, _, _ := waitsToHandOver(t)
			return f
		}, testTask + " waits on GitHub"},
		"a branch pushed from elsewhere": {func(t *testing.T) testCrew {
			f, _, _ := pushedFromElsewhere(t)
			return f
		}, "someone else pushed it"},
	} {
		t.Run(name, func(t *testing.T) {
			f := c.holdsUp(t)
			// No line can be added to a day's news that is a directory.
			today := f.path("news", time.Now().Format(newsDay)+".log")
			os.Remove(today)
			if err := os.MkdirAll(today, 0o755); err != nil {
				t.Fatal(err)
			}
			f.wantHoldUpTold(t, nil, c.told)
			if err := os.Remove(today); err != nil {
				t.Fatal(err)
			}
			f.wantHoldUpTold(t, []string{c.told}, c.told)
			f.wantHoldUpTold(t, nil, c.told)
		})
	}
}

// A try that failed soon after the wait began, or the commits were made, says nothing of
// how things stand hours later, when a pause or a call has kept crew from trying since.
func TestAnOldTryHoldsUpNothing(t *testing.T) {
	soonAfter := failedTry{"error connecting", time.Now().Add(-pastBound + time.Minute)}
	for name, tried := range map[string]func(t *testing.T, f testCrew, task Task) lastTries{
		"at the step's work": func(t *testing.T, f testCrew, task Task) lastTries {
			f.movedAt(t, task, time.Now().Add(-pastBound), "dispatch", worker.HandingOver{})
			entry := recordsAfter(t, task, 0)
			return lastTries{Step: stepTry{entry[len(entry)-1].ID, forGitHub, soonAfter}}
		},
		"at the push": func(t *testing.T, f testCrew, task Task) lastTries {
			f.enter(t, task, worker.WithUser{})
			return lastTries{Push: soonAfter}
		},
		"at the push, before the call that runs": func(t *testing.T, f testCrew, task Task) lastTries {
			runsACall(t, f.Crew, task, worker.Implementing{})
			return lastTries{Push: soonAfter}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			commitAgo(t, gitRepo{t, task.Worktree()}, pastBound, "a.txt")
			tries := tried(t, f, task)
			if err := keep(f.lastTriesFile(task), tries); err != nil {
				t.Fatal(err)
			}
			if held := f.heldUp(t); held != "" {
				t.Errorf("the project is %q, want nothing", held)
			}
		})
	}
}
