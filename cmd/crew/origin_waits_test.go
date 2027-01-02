package main

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// rows are what the task's row says after its ID, plain and live.
func (f testCrew) rows(t *testing.T) (plain, live string) {
	t.Helper()
	r := readReport(f.Crew, "p")
	_, plain, _ = strings.Cut(words(rowText(t, r, testTask)), testTask+" ")
	m := liveOn(r)
	m.Update(tea.WindowSizeMsg{Width: 250, Height: 60})
	goTo(t, m, testTask)
	return plain, words(ansi.Strip(strings.Join(screen(m), " ")))
}

// wantRow checks that the row ends with these notes, both plain and live, and says
// nothing else of a wait or of commits that are only here.
func (f testCrew) wantRow(t *testing.T, notes ...string) {
	t.Helper()
	plain, live := f.rows(t)
	for name, row := range map[string]string{"plain": plain, "live": live} {
		for _, note := range notes {
			if !strings.Contains(row, note) {
				t.Errorf("the %s row is %q, want %q in it; drive.log holds\n%s", name, row, note, f.driveLog(t))
			}
		}
		for _, says := range []string{"waits on", "only on this machine"} {
			if !slices.ContainsFunc(notes, func(n string) bool { return strings.Contains(n, says) }) && strings.Contains(row, says) {
				t.Errorf("the %s row is %q, want no %q in it", name, row, says)
			}
		}
	}
}

// waitsToHandOver is a task whose hand-over, which makes no call, has waited on
// GitHub since a day ago.
func waitsToHandOver(t *testing.T) (f testCrew, task Task, since time.Time) {
	t.Helper()
	f, task, _ = handedOverOnAParent(t)
	since = time.Now().Add(-24 * time.Hour)
	f.movedAt(t, task, since, "dispatch", worker.HandingOver{})
	f.fakes.gh.Down = true
	f.driveOn(t, task)
	return f, task, since
}

// A task's row says which of origin, the evidence repo and GitHub its step waits on,
// one after the other, since when, and what of its work only this machine has.
func TestARowSaysWhatItsStepWaitsOn(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.OpeningPR{})
	f.openingPRDoes(func(d driver) error {
		return cmp.Or(d.branchOnOrigin(), d.evidenceOnOrigin(), listsPRs(d))
	})
	wt := gitRepo{t, task.Worktree()}
	wt.commit("unpushed", "a.txt", "a")
	remote, clone := f.evidenceRepo(t)
	clone.commit(testTask+": shot.png", "shot.png", "PNG")
	cutOff(clone)
	cutOff(wt)
	f.fakes.gh.Down = true
	a := watched(t, agenttest.Returns(prText))
	drive := func() {
		t.Helper()
		if err := f.driveWith(task, a); err != nil && err.Error() != cantRunReviewing {
			t.Fatal(err)
		}
	}

	drive()
	end, _ := newest(recordsAfter(t, task, 0), func(r Record) bool { return r.CallEnded() != nil })
	since := " since " + end.At.Local().Format("15:04")
	f.wantRow(t, "working", "opening the PR", "waits on origin"+since, "1 commit only on this machine")
	f.reconnect(wt)
	drive()
	f.wantRow(t, "working", "opening the PR", "waits on the evidence repo"+since)
	clone.git("remote", "set-url", "origin", remote)
	drive()
	f.wantRow(t, "working", "opening the PR", "waits on GitHub"+since)
	f.fakes.gh.Down = false
	drive()
	f.wantRow(t, "reviewing")
}

// A step that waits before any call has waited since the task entered it. While its driver
// is at work on it again, the row says nothing of the wait.
func TestARowsWaitBeforeAnyCall(t *testing.T) {
	t.Parallel()
	f, task, since := waitsToHandOver(t)
	f.wantRow(t, "handing over", "waits on GitHub since "+since.Local().Format("2 Jan 15:04"))
	f.holdDriverLock(t, task)
	f.wantRow(t)
}

// The driver keeps a wait on any of what's outside this machine. Any other wait clears the
// one kept before it.
func TestTheDriverKeepsAWaitOnWhatsOutside(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.HandingOver{})
	for _, c := range []struct {
		wait wait
		kept bool
	}{
		{originWait("origin is gone"), true},
		{evidenceRepoWait("the evidence repo is gone"), true},
		{gitHubWait("GitHub is down"), true},
		{wait{forCI, "the runs haven't finished"}, true},
		{personWait("someone else pushed"), false},
		{worktreeWait("it's in use"), false},
	} {
		d := driver{Crew: f.Crew, task: task}
		d.keepStepTry(gitHubWait("an earlier try failed"))
		d.keepStepTry(c.wait)
		var want wait
		if c.kept {
			want = c.wait
		}
		if w := f.waitsOutside(task); (wait{w.On, w.Why}) != want {
			t.Errorf("after a wait on %s, the task waits outside on %+v, want %+v", c.wait.on, w, want)
		}
	}
}

// A driver that's held back tries nothing at the step, so the last try stands as it was,
// even when the driver did something else first.
func TestAHeldBackDriverKeepsTheLastTry(t *testing.T) {
	t.Parallel()
	for name, holdBack := range map[string]func(t *testing.T, f testCrew, task Task){
		"by a pause": func(t *testing.T, f testCrew, _ Task) { pause(t, f, "p") },
		"by a pause, once it made the worktree": func(t *testing.T, f testCrew, task Task) {
			pause(t, f, "p")
			gitRepo{t, f.repo}.git("worktree", "remove", task.Worktree())
		},
		"by a usage limit": func(t *testing.T, f testCrew, _ Task) { f.holdAtALimit(t) },
		"when it can't tell of a usage limit": func(t *testing.T, f testCrew, _ Task) {
			garble(t, reportTask(t, f.Crew, "p", "002-second", false), "usage_limited, but no record")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.FixingCI{})
			driver{Crew: f.Crew, task: task}.keepStepTry(gitHubWait("GitHub is down"))
			last, _ := f.lastTries(task)
			holdBack(t, f, task)
			_ = f.driveWith(task, watched(t)) // it fails when it can't tell of a usage limit
			if now, _ := f.lastTries(task); now.Step != last.Step || now.Step.On != forGitHub {
				t.Errorf("the last try is now %+v, want %+v", now.Step, last.Step)
			}
		})
	}
}

// What a step's last try waited on holds until the task moves, or something here holds
// the step.
func TestWhatEndsAWaitOutside(t *testing.T) {
	t.Parallel()
	fixing := worker.FixingCI{}
	for name, then := range map[string]func(t *testing.T, f testCrew, task Task){
		"it entered the step again": func(t *testing.T, f testCrew, task Task) { f.moves(t, task, "dispatch", fixing) },
		"the project is paused":     func(t *testing.T, f testCrew, _ Task) { pause(t, f, "p") },
		"held for a usage limit":    func(t *testing.T, f testCrew, _ Task) { f.holdAtALimit(t) },
		"the user stopped it":       func(t *testing.T, f testCrew, task Task) { f.moves(t, task, moveStop, worker.Stop(fixing)) },
		"its call runs":             func(t *testing.T, f testCrew, task Task) { f.startCall(t, task, "s", time.Now()) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, fixing)
			driver{Crew: f.Crew, task: task}.keepStepTry(gitHubWait("GitHub is down"))
			if w := f.waitsOutside(task); w.On != forGitHub {
				t.Fatalf("the task waits outside on %+v, want GitHub", w)
			}
			then(t, f, task)
			if w := f.waitsOutside(task); w != (outsideWait{}) {
				t.Errorf("the task still waits outside on %+v", w)
			}
		})
	}
}

// A kept return whose work now fails for a reason on this machine waits on nothing.
func TestARowDoesntCallAFaultHereAWait(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.OpeningPR{})
	var fails error = gitHubWait("error connecting to api.github.com")
	f.openingPRDoes(func(driver) error { return fails })
	a := watched(t, agenttest.Returns(prText))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	f.wantRow(t, "waits on GitHub since ")
	fails = errors.New("the disk is full")
	if err := f.driveWith(task, a); err == nil {
		t.Fatal("the driver carried on past a full disk")
	}
	f.wantRow(t)
}

// The commits that origin lacks show at a resting step, and while a call runs.
func TestARowCountsTheCommitsOnlyHere(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{})
	wt := gitRepo{t, task.Worktree()}
	wt.commit("one", "a.txt", "a")
	wt.commit("two", "b.txt", "b")
	f.wantRow(t, "with you", "2 commits only on this machine")
	runsACall(t, f.Crew, task, worker.Implementing{})
	f.wantRow(t, "call running", "2 commits only on this machine")
}

// The work that's only here is what origin's branches lack, as old as its oldest commit.
// A spike's stays off origin, so it isn't counted.
func TestWorkOnlyHere(t *testing.T) {
	for name, c := range map[string]struct {
		fields  []string
		pushed  bool
		commits int
	}{
		"not pushed": {nil, false, 2},
		"pushed":     {nil, true, 0},
		"a spike's":  {[]string{"kind: spike"}, false, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, c.fields...)
			wt := gitRepo{t, task.Worktree()}
			commitAgo(t, wt, pastBound, "a.txt")
			oldest := wt.git("log", "-1", "--format=%ct")
			commitAgo(t, wt, underBound, "b.txt")
			if c.pushed {
				wt.git("push", "-q", "origin", testBranch)
			}
			w := workOnlyHere(task.Worktree(), task, testBranch)
			if w.commits != c.commits {
				t.Errorf("crew counts %d commits only here, want %d", w.commits, c.commits)
			}
			if made := strconv.FormatInt(w.oldest.Unix(), 10); c.commits > 0 && made != oldest {
				t.Errorf("the oldest was made at %s, want %s", made, oldest)
			}
		})
	}
}

// On a machine that doesn't run the crew, a row keeps to what the records say: what
// is kept on this machine, and its clone, may be of another time.
func TestARowOnAnotherMachineClaimsNoWait(t *testing.T) {
	f, _, _ := waitsToHandOver(t)
	gitRepo{t, f.worktree()}.commit("unpushed", "a.txt", "a")
	f.wantRow(t, "waits on GitHub since ", "1 commit only on this machine")
	f.Host = "laptop"
	f.wantRow(t, "handing over, 24h")
}
