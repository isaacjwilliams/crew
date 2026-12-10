package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// When claude agents can't list the sessions, crew can't tell whether the
// worker is still running in the worktree, so cleanup leaves the worktree and
// the task as they are, saying why.
func TestCleanupLeavesTheWorktreeWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, "status: merged")
			b.breaks(f.fakes)
			before := contents(t, task.Doc)

			said := watchTerminal(t)
			err := cmdCleanup(f.Crew, []string{testTask})
			out := said()
			var held *exitError
			if !errors.As(err, &held) || held.code != exitNotYet {
				t.Errorf("cleanup = %v, want it to exit %d", err, exitNotYet)
			}
			if want := "crew: 001-task: worktree stays: crew can't tell whether worker w1 is still running: " + b.says + "\n"; out != want {
				t.Errorf("cleanup said %q, want %q", out, want)
			}
			f.sessionsLeftAlone(t)
			if !isDir(f.worktree()) {
				t.Error("cleanup removed the worktree")
			}
			if after := contents(t, task.Doc); after != before {
				t.Errorf("cleanup changed the task file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// A clean restack works in the worktree without the ledger lock, so while
// crew restacks a task, cleanup leaves its worktree, saying why.
func TestCleanupLeavesTheWorktreeWhileCrewRestacksTheTask(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: merged")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.restackLock(p, task)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()

	said := watchTerminal(t)
	err = cmdCleanup(f.Crew, []string{testTask})
	out := said()
	var stays *exitError
	if !errors.As(err, &stays) || stays.code != exitNotYet {
		t.Errorf("cleanup = %v, want it to exit %d", err, exitNotYet)
	}
	if want := "crew: 001-task: worktree stays: crew is restacking 001-task already\n"; out != want {
		t.Errorf("cleanup said %q, want %q", out, want)
	}
	if !isDir(f.worktree()) {
		t.Error("cleanup removed the worktree")
	}
}

// cleanupWith runs crew cleanup with args, and gives back what it said and
// whether it left a task's worktree (exitNotYet).
func (f testCrew) cleanupWith(t *testing.T, args ...string) (out string, stays bool) {
	t.Helper()
	said := watchTerminal(t)
	err := cmdCleanup(f.Crew, args)
	out = said()
	var exit *exitError
	if err != nil && !(errors.As(err, &exit) && exit.code == exitNotYet) {
		t.Fatalf("cleanup: %v\n%s", err, out)
	}
	return out, err != nil
}

// While crew cleanup waits on the worker's session, the processes left in the
// worktree or the worktree tool's hooks, another crew command takes the ledger
// lock at once, and what it writes stays.
func TestNoCrewCommandWaitsOnWhatCleanupWaitsOn(t *testing.T) {
	for _, c := range []struct {
		name string
		tool string
		hold func(f testCrew, meanwhile func())
	}{
		{"while claude stops the worker", "git", func(f testCrew, meanwhile func()) {
			f.workers("working", true)
			f.whileRuns([]string{"claude", "stop"}, meanwhile)
		}},
		{"while the worker won't stop", "git", func(f testCrew, meanwhile func()) {
			f.workers("working", true)
			f.fakes.claude.Jobs[0].Stuck = true
			var once sync.Once
			f.fakes.onSleep = func(time.Duration) { once.Do(meanwhile) }
		}},
		{"while the worktree tool's hooks run", "worktrunk", func(f testCrew, meanwhile func()) {
			f.whileRuns([]string{"wt", "-C", f.repo, "remove"}, meanwhile)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, c.tool)
			task := f.task(t, "status: merged")
			var landed func()
			c.hold(f, func() { landed = f.logMeanwhile(t, task) })
			f.cleanupWith(t, testTask)
			if landed == nil {
				t.Fatal("cleanup never waited")
			}
			landed()
		})
	}
}

// While crew cleanup waits for a process in the worktree that ignores TERM,
// another crew command takes the ledger lock at once.
func TestNoCrewCommandWaitsOnTheProcessesCleanupStops(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: merged")
	grace := termGrace
	termGrace = 2 * time.Second
	t.Cleanup(func() { termGrace = grace })
	termed := filepath.Join(t.TempDir(), "termed")
	server := exec.Command("/bin/sh", "-c", `trap ': >"`+termed+`"' TERM; while :; do /bin/sleep 0.05; done`)
	server.Dir = f.worktree()
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { server.Wait(); close(exited) }()
	t.Cleanup(func() { server.Process.Kill(); <-exited })

	cleaned := make(chan string, 1)
	go func() { out, _ := f.cleanupWith(t, testTask); cleaned <- out }()
	for deadline := time.Now().Add(10 * time.Second); !isFile(termed); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("cleanup never sent the process TERM")
		}
	}
	landed := f.logMeanwhile(t, task)
	<-cleaned
	landed()
	select {
	case <-exited:
	case <-time.After(10 * time.Second):
		t.Error("cleanup left the process that ignored TERM running")
	}
}

// crew cleanup reads the task again after each wait: a task set back while it
// waits keeps its branch, and keeps its worktree too if the worker hadn't
// stopped yet. A worktree a session made again meanwhile stays, and the task
// isn't recorded as cleaned up.
func TestCleanupActsOnTheTaskAsItIsAfterEachWait(t *testing.T) {
	wtRemove := func(f testCrew) []string { return []string{"wt", "-C", f.repo, "remove"} }
	setBack := func(t *testing.T, f testCrew, task Task) {
		if err := task.SetStatus(PROpen, "test"); err != nil {
			t.Error(err)
		}
	}
	for _, c := range []struct {
		name      string
		tool      string
		while     func(f testCrew) []string
		meanwhile func(t *testing.T, f testCrew, task Task)
		stays     string // what cleanup says of the worktree it leaves, with %s for the task's own path
		removed   bool   // the recorded worktree is gone
		cleanedUp bool   // the task records no worktree now
	}{
		{
			name:      "set back while the worker stops",
			tool:      "git",
			while:     func(testCrew) []string { return []string{"claude", "stop"} },
			meanwhile: setBack,
			stays:     "it is 'pr-open' (crew cleanup --force removes it)",
		},
		{
			name:      "set back while the worktree tool's hooks run",
			tool:      "worktrunk",
			while:     wtRemove,
			meanwhile: setBack,
			removed:   true,
			cleanedUp: true,
		},
		{
			name:  "made again while the worktree tool's hooks run",
			tool:  "worktrunk",
			while: wtRemove,
			meanwhile: func(t *testing.T, f testCrew, task Task) {
				os.MkdirAll(f.worktree(), 0o755)
			},
			stays:   "%s was made again while crew removed it",
			removed: true,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, c.tool)
			task := f.task(t, "status: merged")
			f.workers("working", true)
			// Recorded at another machine's path, which is here too, so crew
			// removes that one, and a session can make this machine's meanwhile.
			recorded := filepath.Join(t.TempDir(), testTask)
			g := gitRepo{t, f.repo}
			g.git("worktree", "remove", f.worktree())
			g.git("worktree", "add", "-q", recorded, testBranch)
			if err := task.Set("worktree", recorded); err != nil {
				t.Fatal(err)
			}
			f.whileRuns(c.while(f), func() { c.meanwhile(t, f, task) })

			out, stays := f.cleanupWith(t, testTask)
			if want := "crew: 001-task: worktree stays: " + strings.ReplaceAll(c.stays, "%s", f.worktree()) + "\n"; stays != (c.stays != "") || stays && !strings.HasSuffix(out, want) {
				t.Errorf("cleanup said %q, want it to leave the worktree: %v, saying %q", out, c.stays != "", want)
			}
			if gone := !isDir(recorded); gone != c.removed {
				t.Errorf("cleanup removed the worktree: %v, want %v", gone, c.removed)
			}
			if !gitOK(f.repo, "show-ref", "--verify", "--quiet", "refs/heads/"+testBranch) {
				t.Error("cleanup deleted the branch of a task it read as merged before it waited")
			}
			if cleanedUp := task.Worktree() == "" && lastLog(task) == "cleaned up worktree (pr-open)"; cleanedUp != c.cleanedUp {
				t.Errorf("the task records worktree %q, its Log ending %q; want it recorded as cleaned up: %v", task.Worktree(), lastLog(task), c.cleanedUp)
			}
		})
	}
}
