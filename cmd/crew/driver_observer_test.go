package main

import (
	"os"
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
	f := newTestCrew(t, "git")
	task := f.enter(t, f.implemented(t, f.task(t)), worker.Observing{})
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
			if got, want := theirs.git("diff", "--name-only", "origin/main...HEAD"), "a.go"; got != want {
				t.Errorf("the observer reads a change to %q, want %q", got, want)
			}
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
	if copied == wt.repo || calls[0].Dirs != nil {
		t.Errorf("the observer ran in %s and may use %q, want neither the worktree nor the ledger", copied, calls[0].Dirs)
	}
	if after != before {
		t.Errorf("after the observer the task has\n%s\nwant what it had before\n%s", after, before)
	}
	if !os.IsNotExist(left) {
		t.Errorf("the observer's copy was there for the next call (%v)", left)
	}
}

// The observer is told the base and what the change is for, in the implementing
// call's words, and nothing else about the task.
func TestObserverIsToldOnlyTheBaseAndThePurpose(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.implemented(t, f.task(t))
	brief := strings.Replace(contents(t, task.Doc), "## Log\n", "## Goal\nLong lists load slowly.\n\n## Plan\nCut them by cursor.\n\n## Log\n", 1)
	if err := os.WriteFile(task.Path, []byte(brief), 0o644); err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.Observing{})
	prompt := f.driveTurns(t, task, takingTurns(t))[0].Prompt
	for _, want := range []string{"`origin/main`", "What the change is for: People page through a long list.\n"} {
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
	task := f.enter(t, f.implemented(t, f.task(t)), worker.Observing{})
	a := takingTurns(t, replies(foundOne))
	nothingLeftRunning(t)
	stopsAtReviewing(t)
	var ended []string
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
