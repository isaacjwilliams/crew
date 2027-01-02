package main

import (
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

// An observer that edits, commits and pushes, against all it's told, leaves the
// task's branch and worktree as they were, and what it did is gone by the time
// the next call starts. That call is the worker's, in its own session.
func TestObserverChangesNothingOfTheTasks(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
	wt := gitRepo{t, task.Worktree()}
	wt.commit("work", "a.go", "package a\n")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	was := func() string {
		return strings.Join([]string{wt.git("rev-parse", "HEAD"), wt.git("status", "--porcelain"), wt.git("for-each-ref"), f.originsBranch(t)}, "\n")
	}
	before := was()

	var copied, after string
	var left error
	a := watched(t)
	a.starting = func(spec agent.Spec) error {
		if len(a.started) == 0 {
			copied = spec.Group.Dir
			theirs := gitRepo{t, copied}
			theirs.commit("sneak", "a.go", "package b\n", "b.go", "package b\n")
			if gitOK(copied, "push", "origin", "HEAD:"+testBranch) || gitOK(copied, "push") {
				t.Error("the observer's copy has somewhere to push to")
			}
			a.Then(agenttest.Returns(foundOne))
			return nil
		}
		after = was()
		_, left = os.Stat(copied)
		a.Then(agenttest.EndsWith(limitOver))
		return nil
	}
	calls := f.driveTurns(t, task, a)

	if len(calls) != 2 || calls[1].Group.Dir != wt.repo || calls[1].Session == calls[0].Session {
		t.Fatalf("the calls were %+v, want the observer's, then one in another session in the worktree", calls)
	}
	if after != before {
		t.Errorf("after the observer the task has\n%s\nwant what it had before\n%s", after, before)
	}
	if !os.IsNotExist(left) {
		t.Errorf("the observer's copy was there for the next call (%v)", left)
	}
}

// The observer has no shell to read the change with, so its copy holds the task's
// own commits and their diff, wherever origin/<base> has gone since.
func TestObserversCopyHoldsTheTasksOwnChange(t *testing.T) {
	for _, m := range parentMoves {
		t.Run(m.name, func(t *testing.T) {
			f, task := baseCheckedTask(t, false)
			m.move(t, f)
			wt := gitRepo{t, task.Worktree()}
			wt.git("fetch", "-q", "--prune", "origin")
			t.Setenv("GIT_EXTERNAL_DIFF", "false") // a diff tool of the user's own
			if err := (driver{Crew: f.Crew, task: task}).freshObserversCopy(); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(observersCopy(task), observersChange))
			if err != nil {
				t.Fatal(err)
			}
			change := string(b)
			for _, want := range []string{"    page\n", "    sort\n", "2 files changed", "+package a // pages\n", "+package a // sorts\n"} {
				if !strings.Contains(change, want) {
					t.Errorf("the change lacks %q:\n%s", want, change)
				}
			}
			if strings.Contains(change, "parent") {
				t.Errorf("the change holds the parent's work too:\n%s", change)
			}
		})
	}
}

// The observer is told the base and what the change is for, in the implementing
// call's words, and nothing else about the task.
func TestObserverIsToldOnlyTheBaseAndThePurpose(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := implemented(t, f.task(t))
	withText(t, task, "## Goal\nLong lists load slowly.\n\n## Plan\nCut them by cursor.\n\n## Log\n")
	f.enter(t, task, worker.Observing{})
	prompt := f.driveTurns(t, task, takingTurns(t))[0].Prompt
	for _, want := range []string{"`origin/main`", "`" + observersChange + "`", "What the change is for: People page through a long list.\n"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("the observer's prompt lacks %q:\n%s", want, prompt)
		}
	}
	// The implementing call's summary is Pages.
	for _, not := range []string{"Long lists load slowly.", "Cut them by cursor.", "Pages.", testTask, f.Home} {
		if strings.Contains(prompt, not) {
			t.Errorf("the observer's prompt holds %q:\n%s", not, prompt)
		}
	}
}

// What the observer left running ends before its copy goes, though it returned,
// so nothing of it is still at work there.
func TestObserversLeftoversEndBeforeItsCopyGoes(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.enter(t, implemented(t, f.task(t)), worker.Observing{})
	a := takingTurns(t, replies(foundOne))
	f.stopsAtReviewing()
	var ended []string
	restoreGroupCalls(t)
	endCallGroup = func(g proc.Group, _ time.Duration) ([]int, error) {
		if exists(observersCopy(task)) {
			ended = append(ended, g.Name)
		}
		return nil, nil
	}
	if err := f.drive(task, a, stepPrompt); err != nil {
		t.Fatal(err)
	}
	if want := []string{a.started[0].Group.Name}; !slices.Equal(ended, want) {
		t.Errorf("the groups ended while the observer's copy was there are %q, want %q", ended, want)
	}
}
