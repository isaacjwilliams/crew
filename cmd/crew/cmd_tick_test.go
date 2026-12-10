package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

func TestTickHoldsAStackedTaskBackUntilItsParentHandsOver(t *testing.T) {
	for _, status := range firstRunStatuses {
		t.Run(string(status), func(t *testing.T) {
			f := newTestCrew(t, "git")
			stackedOnTask(t, f, status)
			steps := recordSteps(t)
			news := &tickNews{c: f.Crew}
			f.dispatchReady("", news)
			if got := steps(); len(got) != 0 {
				t.Errorf("tick ran the steps %q, want none", got)
			}
			if want := "002-child: dispatch waits: it comes after 001's hand-over"; len(news.held) != 1 || news.held[0].text != want {
				t.Errorf("tick held back %+v, want %q", news.held, want)
			}
		})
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

// Tick says crew restacked a task itself when the restack is done once its
// step is through, and that it sent the restack when a session has it to do.
func TestTickSaysWhoMadeARestack(t *testing.T) {
	for _, c := range []struct {
		name   string
		rebase bool // whether the step moves the branch onto the parent's tip
		news   string
	}{
		{"crew, itself", true, "restacked by crew (" + parentTask + " moved)"},
		{"a session", false, "restack sent to its worker (" + parentTask + " moved)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.workers("done", false)
			parentMoves[0].move(t, f)
			gitRepo{t, f.repo}.git("fetch", "-q", "origin") // as crew sync does first
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			as, err := f.listAgents()
			if err != nil {
				t.Fatal(err)
			}
			steps := recordSteps(t)
			if c.rebase {
				stepDoes(t, "git -C "+f.repo+" update-ref refs/heads/"+testBranch+" refs/remotes/origin/"+parentBranch)
			}
			f.tickTask(p, f.branches("p"), task, as, false, &tickNews{c: f.Crew})

			if got, want := steps(), []string{"restack " + task.Path}; !slices.Equal(got, want) {
				t.Errorf("tick ran the steps %q, want %q", got, want)
			}
			news, _ := filepath.Glob(f.path("news", "*.log"))
			if len(news) != 1 || !strings.HasSuffix(strings.TrimSpace(contents(t, Doc{news[0]})), "\tp\t001-task: "+c.news) {
				t.Errorf("tick's news is in %q; want one line saying %q", news, c.news)
			}
		})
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

func TestTickHoldsADependentTaskBackThoughItsDependencyHasHandedOver(t *testing.T) {
	f := newTestCrew(t, "git")
	dependingOnTask(t, f)
	steps := recordSteps(t)
	news := &tickNews{c: f.Crew}
	f.dispatchReady("", news)
	if got := steps(); len(got) != 0 {
		t.Errorf("tick ran the steps %q, want none", got)
	}
	if want := "002-child: dispatch waits: it comes after 001"; len(news.held) != 1 || news.held[0].text != want {
		t.Errorf("tick held back %+v, want %q", news.held, want)
	}
}

func TestTickDispatchesAStackedTaskWhoseParentHasHandedOver(t *testing.T) {
	for name, history := range parentsHandedOver {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			child := stackedOnTask(t, f, history...)
			steps := recordSteps(t)
			f.dispatchReady("", &tickNews{c: f.Crew})
			if got, want := steps(), []string{"dispatch " + child.Path + " --tick"}; !slices.Equal(got, want) {
				t.Errorf("tick ran the steps %q, want %q", got, want)
			}
		})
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

// When claude agents can't list the sessions, crew tick still runs the steps
// that only record, and holds back, saying why, everything that goes by the
// sessions: a round for a worker, a cleanup, a goal lead's input and a
// dispatch.
func TestTickHoldsBackWhatGoesByTheSessionsWhileClaudeCantListThem(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.gh.Login = "me"
			steps := recordSteps(t)
			g, _ := f.goalTask(t)
			if err := g.Set("unsent_notes", "1"); err != nil {
				t.Fatal(err)
			}
			round := f.task(t, "goal: 001-g", "status: pr-open", "pr: https://github.com/o/r/pull/7", "review_rounds: 1")
			reportTask(t, f.Crew, "p", "002-merged", false, "project: p", "status: merged", "worktree: "+t.TempDir(), "worker_job: w2")
			reportTask(t, f.Crew, "p", "003-ready", false, "project: p", "status: ready", "goal: 001-g")
			b.breaks(f.fakes)

			said := watchTerminal(t)
			err := cmdTick(f.Crew, nil)
			out := said()
			if err != nil {
				t.Fatalf("tick: %v\n%s", err, out)
			}
			if got, want := steps(), []string{"sync --quiet --all", "mcp sync", "feedback " + round.Path}; !slices.Equal(got, want) {
				t.Errorf("tick ran the steps %q, want %q", got, want)
			}
			held := "crew tick sent workers and goal leads nothing, cleaned up no worktree, marked no task waiting on you, closed no goal and dispatched nothing, since crew " + b.says
			if !strings.Contains(out, held+"\n") {
				t.Errorf("tick said\n%s\nwant it to say %q", out, held)
			}
			if got := f.heldBack(); !slices.Equal(got, []newsItem{{project: "p", text: held}}) {
				t.Errorf("tick recorded as held back %+v, want only %q for p", got, held)
			}
		})
	}
}

// A tick past its limit is stopped with its steps, and each step with what it
// started, so the next tick can start on schedule. Here a step runs a shell that
// starts a sleep, and never ends.
func TestATickPastItsLimitIsStoppedWithItsSteps(t *testing.T) {
	recordSteps(t)
	pidsFile := filepath.Join(t.TempDir(), "pids")
	stepDoes(t, "sleep 600 & echo $PPID $$ $! > "+pidsFile+"; wait")
	shorten(t, &tickLimit, time.Second)
	t.Cleanup(func() {
		calls.Lock()
		defer calls.Unlock()
		calls.ending = false
	})
	said := watchTerminal(t)
	exited := make(chan int, 1)
	started := time.Now()
	defer watchTick(func(code int) { exited <- code })()

	go runStep(nil, "sync", "--quiet", "--all") // a step crew stops never returns
	pids := waitForPids(t, pidsFile)
	t.Logf("running, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(pids))
	var code int
	select {
	case code = <-exited:
	case <-time.After(30 * time.Second):
		t.Fatal("the tick still runs 30s after its limit")
	}
	t.Logf("stopped, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(pids))

	if code != 1 {
		t.Errorf("the tick exited %d, want 1", code)
	}
	for _, pid := range pids {
		if processRuns(pid) {
			t.Errorf("process %d (of the step, its shell, the shell's sleep) still runs", pid)
		}
	}
	proc.Kill(pids) // any left running hold the terminal open
	out := said()
	if want := "crew: crew tick ran past its 1s limit, so crew stopped it, with 'crew.test sync --quiet --all'\n"; !strings.Contains(out, want) {
		t.Errorf("the tick said\n%s\nwant it to say %q", out, want)
	}
}

// A claude agents that never answers is stopped at its limit, alone, and the
// tick holds back what goes by the sessions, as when the listing fails.
func TestTickStopsAListingThatNeverAnswers(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.gh.Login = "me"
	steps := recordSteps(t)
	reportTask(t, f.Crew, "p", "003-ready", false, "project: p", "status: ready")
	shorten(t, &agentsLimit, 50*time.Millisecond)
	f.fakes.hang("claude", "agents")

	said := watchTerminal(t)
	err := cmdTick(f.Crew, nil)
	out := said()
	if err != nil {
		t.Fatalf("tick: %v\n%s", err, out)
	}
	if got, want := steps(), []string{"sync --quiet --all", "mcp sync"}; !slices.Equal(got, want) {
		t.Errorf("tick ran the steps %q, want %q", got, want)
	}
	for _, want := range []string{
		"crew: stopped 'claude agents --json --all': it ran past its 50ms limit\n",
		"dispatched nothing, since crew couldn't list the sessions with claude agents: timed out after 50ms\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tick said\n%s\nwant it to say %q", out, want)
		}
	}
	f.sessionsLeftAlone(t)
}

// When claude agents can't list the sessions, a machine whose lease another
// took stands down all the same, but stops no session, and says so.
func TestStandDownStopsNoSessionWhileClaudeCantListThem(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			origin := t.TempDir()
			runIn(t, origin, "git", "init", "-q", "--bare")
			runIn(t, f.Home, "git", "remote", "add", "origin", origin)
			runIn(t, f.Home, "git", "push", "-q", "-u", "origin", "HEAD")
			f.fakes.claude.Jobs = []fakeJob{{ID: "w1", Name: "crew-p-001-task", State: "working", Status: "busy", Open: true, SessionID: "w1-session"}}
			b.breaks(f.fakes)

			said := watchTerminal(t)
			err := f.standDown("laptop", &tickNews{c: f.Crew})
			out := said()
			if err != nil {
				t.Fatalf("stand-down: %v\n%s", err, out)
			}
			if want := "crew: crew stopped none of its sessions here, so stop them in claude agents: " + b.says + "\n"; !strings.Contains(out, want) {
				t.Errorf("stand-down said\n%s\nwant it to say %q", out, want)
			}
			if want := "\nstood down: home reset to origin, services disabled\n"; !strings.Contains(out, want) || strings.Contains(out, "crew sessions stopped") {
				t.Errorf("stand-down said\n%s\nwant it to say %q", out, want)
			}
			f.sessionsLeftAlone(t)
		})
	}
}

// tick has crew restack retarget a pr-open task's PR. It holds one back,
// saying why, while the task isn't pr-open or the project is paused, and
// leaves alone one crew has already made or asked a worker for.
func TestTickRetargetsAPROnceItsTaskIsPROpenAndUnpaused(t *testing.T) {
	for _, c := range []struct {
		name   string
		status Status
		paused bool
		sent   string
		ran    bool
		held   string
	}{
		{name: "pr-open", status: PROpen, ran: true},
		{name: "in a review round", status: AddressingFeedback, held: "001-task: retarget (PR targets agent/old, not main) waits until the task is pr-open; it's addressing-feedback"},
		{name: "paused", status: PROpen, paused: true, held: "001-task: retarget (PR targets agent/old, not main) waits: p is paused"},
		{name: "made already", status: PROpen, sent: "main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverForRetarget(t, "agent/old")
			if c.status != PROpen {
				if err := task.SetStatus(c.status, "test"); err != nil {
					t.Fatal(err)
				}
			}
			if c.sent != "" {
				if err := task.Set("retarget_sent", c.sent); err != nil {
					t.Fatal(err)
				}
			}
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			steps := recordSteps(t)
			news := &tickNews{c: f.Crew}
			f.tickRetarget(p, f.branches("p"), task, c.paused, news)

			var want []string
			if c.ran {
				want = []string{"restack " + task.Path}
			}
			if got := steps(); !slices.Equal(got, want) {
				t.Errorf("tick ran the steps %q, want %q", got, want)
			}
			var held []string
			for _, h := range news.held {
				held = append(held, h.text)
			}
			if wantHeld := []string{c.held}; c.held == "" && len(held) != 0 || c.held != "" && !slices.Equal(held, wantHeld) {
				t.Errorf("tick held back %q, want %q", held, c.held)
			}
		})
	}
}
