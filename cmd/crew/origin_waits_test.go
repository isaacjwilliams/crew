package main

import (
	"cmp"
	"errors"
	"slices"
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
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.OpeningPR{})
	openingPRDoes(t, func(d driver) error {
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

// A step that waits before any call has waited since the task entered it. The row
// of one it doesn't wait in now says nothing of the wait.
func TestARowsWaitBeforeAnyCall(t *testing.T) {
	for name, c := range map[string]struct {
		then  func(t *testing.T, f testCrew, task Task)
		waits bool
	}{
		"nothing since": {func(*testing.T, testCrew, Task) {}, true},
		"its driver is at work on it": {func(t *testing.T, f testCrew, task Task) {
			f.holdDriverLock(t, task)
		}, false},
		"it entered the step again": {func(t *testing.T, f testCrew, task Task) {
			f.moves(t, task, "dispatch", worker.HandingOver{})
		}, false},
		"the project is paused": {func(t *testing.T, f testCrew, _ Task) { pause(t, f, "p") }, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, since := waitsToHandOver(t)
			c.then(t, f, task)
			if c.waits {
				f.wantRow(t, "handing over", "waits on GitHub since "+since.Local().Format("2 Jan 15:04"))
			} else {
				f.wantRow(t)
			}
		})
	}
}

// A step whose call has yet to start waits on nothing outside once a usage limit or
// the user holds the call, or once it runs.
func TestARowsWaitEndsAtItsCall(t *testing.T) {
	for name, then := range map[string]func(t *testing.T, f testCrew, task Task){
		"held for a usage limit": func(t *testing.T, f testCrew, _ Task) { f.holdAtALimit(t) },
		"the user stopped it": func(t *testing.T, f testCrew, task Task) {
			f.moves(t, task, moveStop, worker.Stop(worker.FixingCI{}))
		},
		"the call runs": func(t *testing.T, f testCrew, task Task) {
			f.holdDriverLock(t, task)
			f.startCall(t, task, "s", time.Now())
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _, _ := redTask(t)
			f.enter(t, task, worker.FixingCI{})
			f.fakes.gh.Down = true
			f.driveOn(t, task)
			f.wantRow(t, "waits on GitHub since ")
			then(t, f, task)
			f.wantRow(t)
		})
	}
}

// A kept return whose work now fails for a reason on this machine waits on nothing.
func TestARowDoesntCallAFaultHereAWait(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.OpeningPR{})
	var fails error = gitHubWait("error connecting to api.github.com")
	openingPRDoes(t, func(driver) error { return fails })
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

// The commits that origin lacks show whatever the task's step and call, but for a
// spike's, which stay off origin.
func TestARowCountsTheCommitsOnlyHere(t *testing.T) {
	for name, c := range map[string]struct {
		fields []string
		does   func(t *testing.T, f testCrew, task Task)
		want   []string
	}{
		"at a resting step": {nil, func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.WithUser{})
		}, []string{"3 commits only on this machine"}},
		"a call running": {nil, func(t *testing.T, f testCrew, task Task) {
			runsACall(t, f.Crew, task, worker.Implementing{})
		}, []string{"3 commits only on this machine"}},
		"pushed": {nil, func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.Observing{})
			gitRepo{t, task.Worktree()}.git("push", "-q", "origin", testBranch)
		}, nil},
		"a spike's": {[]string{"kind: spike"}, func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.Trying{})
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, c.fields...)
			for _, file := range []string{"a.txt", "b.txt", "c.txt"} {
				gitRepo{t, task.Worktree()}.commit("add "+file, file, file)
			}
			c.does(t, f, task)
			f.wantRow(t, c.want...)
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
