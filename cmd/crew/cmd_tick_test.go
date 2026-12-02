package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestWaitsForSaysWhatATaskWaitsForNext(t *testing.T) {
	c := goalLedger(t, boardsGoal...)
	deps := newDependencies(c, c.branches("p"))
	for id, want := range map[string]string{
		"166": "it comes after 242",
		"243": "it's stacked on 148, which hasn't been dispatched yet",
	} {
		task, err := c.resolveTask(id)
		if err != nil {
			t.Fatal(err)
		}
		if got := waitsFor(deps, task); got != want {
			t.Errorf("%s waits for %q, want %q", id, got, want)
		}
	}
}

func TestWaitsForNamesATaskInAnotherProjectWithItsProject(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready", "depends_on: q/1")
	if got, want := waitsFor(newDependencies(c, c.branches("")), waiting), "it comes after q/001"; got != want {
		t.Errorf("waits for %q, want %q", got, want)
	}
}

func TestTickDispatchesOnceAGoAheadInAnotherProjectIsMet(t *testing.T) {
	c := twoProjects(t)
	other := reportTask(t, c, "q", "001-checkout", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready", "go_ahead: q/001-checkout pr-open")
	if dispatches, err := c.tickDispatches(waiting); err != nil || dispatches {
		t.Errorf("tickDispatches while q's task is working = %v, %v; want false", dispatches, err)
	}
	if err := other.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	if dispatches, err := c.tickDispatches(waiting); err != nil || !dispatches {
		t.Errorf("tickDispatches once q's task is pr-open = %v, %v; want true", dispatches, err)
	}
}

// Before crew migrate, tick can't tell whether a stacked task that isn't
// pr-open has been handed over, so it holds its restack back, saying why,
// rather than take it as crew's to send or the worker's to run.
func TestTickHoldsBackARestackBeforeMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	child := stackedOnAMovedParent(t, f, AddressingFeedback)
	if err := os.Remove(ledgerFormatPath(child.projectDir())); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	g := gitRepo{t, p.Repo()}
	g.git("fetch", "-q", "origin") // as crew sync does first
	g.git("branch", "agent/child", "origin/agent/child")
	send, held := f.forWorker(p, f.branches("p"), child, nil)
	want := "restack (001-task moved) held back: crew can't tell whether the task has been handed over: p's ledger isn't migrated to this crew's records yet: run crew migrate"
	if send != nil || held != want {
		t.Errorf("forWorker = %+v, %q; want nothing sent, and %q", send, held, want)
	}
}

// Until q runs crew migrate, tick can't tell whether a go-ahead on q's task is
// met. It holds that dispatch back, saying why, and goes on to the other
// tasks: here, one it holds back since p is paused.
func TestTickHoldsBackADispatchWhoseGoAheadItCantRead(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	other := reportTask(t, f.Crew, "q", "001-checkout", false, "status: pr-open")
	reportTask(t, f.Crew, "p", "010-waiting", false, "project: p", "status: ready", "go_ahead: q/001-checkout pr-open")
	reportTask(t, f.Crew, "p", "011-done", false, "project: p", "status: merged")
	reportTask(t, f.Crew, "p", "012-next", false, "project: p", "status: ready", "go_ahead: 011-done merged")
	writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused")
	if err := os.Remove(ledgerFormatPath(other.projectDir())); err != nil {
		t.Fatal(err)
	}
	news := &tickNews{c: f.Crew}
	f.dispatchReady("", news)
	var held []string
	for _, h := range news.held {
		held = append(held, h.project+": "+h.text)
	}
	want := []string{
		"p: 010-waiting: dispatch held back: can't tell whether its go-ahead (q/001-checkout pr-open) is met: q's ledger isn't migrated to this crew's records yet: run crew migrate",
		"p: 012-next: dispatch waits: p is paused",
	}
	if !slices.Equal(held, want) {
		t.Errorf("tick held back\n%s\nwant\n%s", strings.Join(held, "\n"), strings.Join(want, "\n"))
	}
}

func TestTickRefusesAProjectCrewDoesntKnow(t *testing.T) {
	c := newTestCrew(t, "git")
	err := cmdTick(c.Crew, []string{"--project", "nope"})
	if err == nil || !strings.Contains(err.Error(), "unknown project 'nope'") {
		t.Fatalf("crew tick --project nope = %v, want a refusal naming the project", err)
	}
	if isDir(c.path("news")) {
		t.Error("the refused tick wrote news")
	}
}

func TestTickRefusesArgumentsItDoesntTake(t *testing.T) {
	c := newTestCrew(t, "git")
	for _, args := range [][]string{{"p"}, {"--project"}, {"--project", "p", "x"}} {
		if err := cmdTick(c.Crew, args); err == nil || !strings.Contains(err.Error(), "usage: crew tick [--project P]") {
			t.Errorf("crew tick %v = %v, want its usage", args, err)
		}
	}
}
