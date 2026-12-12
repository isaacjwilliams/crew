package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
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
	for _, args := range [][]string{{"p"}, {"--project"}, {"--project", "p", "x"}, {"--service", "x"}, {"--project", "p", "--service"}} {
		if err := cmdTick(c.Crew, args); err == nil || !strings.Contains(err.Error(), "usage: crew tick [--project P | --service]") {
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

// A claude agents that never answers is stopped at its limit, and the tick
// says why it holds back what goes by the sessions.
func TestTickStopsAListingThatNeverAnswers(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.gh.Login = "me"
	recordSteps(t)
	reportTask(t, f.Crew, "p", "003-ready", false, "project: p", "status: ready")
	shorten(t, &daemonLimit, 50*time.Millisecond)
	f.fakes.hang("claude", "agents")

	said := watchTerminal(t)
	began := time.Now()
	err := cmdTick(f.Crew, nil)
	finishedNear(t, time.Since(began), daemonLimit)
	out := said()
	if err != nil {
		t.Fatalf("tick: %v\n%s", err, out)
	}
	t.Logf("tick said:\n%s", out)
	for _, want := range []string{
		"crew: stopped 'claude agents --json --all': it ran past its 50ms limit\n",
		"dispatched nothing, since crew couldn't list the sessions with claude agents: timed out after 50ms\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tick said\n%s\nwant it to say %q", out, want)
		}
	}
}

// A tick past its limit is stopped with its steps, and each step with its
// calls and what they started, so the next tick starts on schedule. A launch's
// call is stopped alone: the daemon it started runs on, and so does the
// daemon's worker.
func TestATickPastItsLimitIsStoppedWithItsSteps(t *testing.T) {
	f := newTestCrew(t, "git")
	steps := recordSteps(t)
	dir := t.TempDir()
	stepPids, launchPids := filepath.Join(dir, "step"), filepath.Join(dir, "launch")
	// The sync step's call starts a child that ignores TERM, and never ends.
	stepDoes(t, "(trap '' TERM; exec "+sleepPath+" 600) & echo $PPID $$ $! > "+stepPids+"; wait")
	// Meanwhile a launch's call starts the daemon, which starts a worker.
	t.Setenv("CREW_TEST_STEP_LAUNCHES", "/bin/sh -c '"+sleepPath+" 600 & echo $PPID $$ $! > "+launchPids+"; wait' & wait")

	tick := exec.Command(os.Args[0])
	// The step waits out its grace on the child that ignores TERM.
	tick.Env = append(os.Environ(), "CREW_TEST_TICK="+f.Home, "CREW_TEST_TICK_LIMIT=3s", "CREW_TEST_STOP_GRACE=500ms")
	// A file, not a pipe: the daemon left running holds what it inherited,
	// and Wait would wait for it to close a pipe.
	said, err := os.Create(filepath.Join(dir, "said"))
	if err != nil {
		t.Fatal(err)
	}
	defer said.Close()
	tick.Stdout, tick.Stderr = said, said
	started := time.Now()
	if err := tick.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- tick.Wait() }()
	// The step, its call and the call's child; the launch, the daemon and the
	// worker.
	step, launch := waitForPids(t, stepPids), waitForPids(t, launchPids)
	all := slices.Concat(step, launch)
	killAtCleanup(t, all...)
	t.Logf("running, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(all))
	select {
	case <-exited:
	case <-time.After(30 * time.Second):
		tick.Process.Kill()
		t.Fatalf("the tick still runs 30s after its start, past its 3s limit; it said:\n%s", contents(t, Doc{said.Name()}))
	}
	t.Logf("stopped, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(all))

	if code := tick.ProcessState.ExitCode(); code != 1 {
		t.Errorf("the stopped tick exited %d, want 1", code)
	}
	if out, want := contents(t, Doc{said.Name()}), "crew: crew tick ran past its 3s limit, so crew stopped it, with 'crew sync --quiet --all'\n"; !strings.Contains(out, want) {
		t.Errorf("the stopped tick said\n%s\nwant it to say %q", out, want)
	}
	if ticks, err := readServiceTicks(f.serviceTicksFile()); err != nil || ticks.Stopped.At.Before(started) || !ticks.Finished.At.IsZero() {
		t.Errorf("after the stop, the service's record is %+v (%v), want it stopped since the tick started at %v, and none finished", ticks, err, started)
	}
	for _, pid := range []int{step[0], step[1], step[2], launch[0]} {
		if processRuns(pid) {
			t.Errorf("process %d still runs after the tick was stopped", pid)
		}
	}
	for _, pid := range launch[1:] {
		if !processRuns(pid) {
			t.Errorf("the launch's process %d was stopped with the tick", pid)
		}
	}

	t.Setenv("CREW_TEST_STEP_DOES", "")
	t.Setenv("CREW_TEST_STEP_LAUNCHES", "")
	f.fakes.gh.Login = "me"
	out, err := runCrew(t, f.Crew, "tick")
	if err != nil || strings.Contains(out, "another crew tick is running") {
		t.Fatalf("the next tick: %v\n%s", err, out)
	}
	if got := steps(); len(got) < 2 || got[0] != "sync --quiet --all" || !slices.Contains(got[1:], "sync --quiet --all") {
		t.Errorf("the ticks ran the steps %q, want the stopped one's sync and the next one's", got)
	}
}

// tickAsCrew is what this binary does as a crew tick that a test runs as a
// process of its own, so it can be stopped as crew is: it ticks the crew home
// with tickLimit set to limit, on fakes, and exits. It ticks as the service
// does, so it keeps the service's record.
func tickAsCrew(home, limit string) {
	endOnSignals()
	d, err := time.ParseDuration(limit)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	tickLimit.after = d
	s, err := sharedSettings(home)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	c := &Crew{Home: home, Host: "here", Settings: s, tools: tools{fake: &fakes{gh: fakeGH{Login: "me"}}}}
	exit(exitCode(cmdTick(c, []string{"--service"})))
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

// The timer's crew tick sends a round with stderr that no lead reads, so a
// round past MAX_REVIEW_ROUNDS reaches the lead's note with its next message.
func TestTickTellsTheLeadOfARoundPastTheLimit(t *testing.T) {
	f := newTestCrew(t, "git")
	f.setting(t, "MAX_REVIEW_ROUNDS=0")
	f.workers("done", false)
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	if err := task.AppendToSection("## Review rounds", ""); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.PRs = []fakePR{prOpen()}
	f.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way.")}
	f.leadNews("lead", "p", false, 10000)

	if failed := f.tick(t); failed != "" {
		t.Fatalf("tick failed:\n%s", failed)
	}

	want := testTask + " has had 1 rounds of review (MAX_REVIEW_ROUNDS=0)"
	if msg := f.leadNews("lead", "p", false, 10000); !strings.Contains(msg, want) {
		t.Errorf("the lead's note says %q, want %q in it", msg, want)
	}
}

// staleServiceTicks gives the test crew a record of the service's ticks whose
// last tick finished 2 hours ago, kept out of git as a home's .gitignore keeps
// it, and returns it.
func staleServiceTicks(t *testing.T, f testCrew) serviceTicks {
	t.Helper()
	old := time.Now().Add(-2 * time.Hour).Round(time.Second)
	ticks := serviceTicks{Started: moment{At: old.Add(-time.Minute)}, Ended: moment{At: old}, Finished: moment{At: old}}
	b, err := json.Marshal(ticks)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, string(b), ".crew-tick-service")
	writeFile(t, f.Crew, ".crew-tick-service\n", ".git", "info", "exclude")
	return ticks
}

// Only a service tick that makes its whole pass counts as the service's tick
// having run. One that bounces off the lock, or stops at an early exit, or a
// tick that isn't the service's, leaves the last finished tick where it was.
// A service tick that takes the lock records that it started and ended,
// however it ends, so status never takes it for one still running.
func TestOnlyAWholeServiceTickCountsAsTheServicesTick(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		// before readies the crew for the tick.
		before func(t *testing.T, f testCrew)
		said   string // what the tick says, or its error
		ran    bool   // the service's tick took the lock
		counts bool
	}{
		{name: "the service's tick", args: []string{"--service"}, ran: true, counts: true},
		{name: "a tick by hand", args: nil},
		{name: "a tick for one project", args: []string{"--project", "p"}},
		{name: "a service tick that bounces off the lock", args: []string{"--service"}, said: "another crew tick is running",
			before: func(t *testing.T, f testCrew) {
				held, err := flock(f.path(".crew-tick.lock"), 0, time.Sleep)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { held.Close() })
			}},
		{name: "a service tick on a machine whose lease is lost", args: []string{"--service"}, said: "crew has moved to another machine", ran: true,
			before: func(t *testing.T, f testCrew) { writeFile(t, f.Crew, "", ".crew-lease-lost") }},
		{name: "a service tick whose gh login has expired", args: []string{"--service"}, said: "gh is not authenticated", ran: true,
			before: func(t *testing.T, f testCrew) { f.fakes.gh.Login = "" }},
		{name: "a service tick that finds another machine has the lease", args: []string{"--service"}, said: "crew now runs on laptop; standing down here", ran: true,
			before: func(t *testing.T, f testCrew) {
				origin := t.TempDir()
				runIn(t, origin, "git", "init", "-q", "--bare")
				runIn(t, f.Home, "git", "remote", "add", "origin", origin)
				writeFile(t, f.Crew, "laptop\n", "host")
				runIn(t, f.Home, "git", "commit", "-qam", "laptop takes the lease")
				runIn(t, f.Home, "git", "push", "-q", "-u", "origin", "HEAD")
				runIn(t, f.Home, "git", "reset", "-q", "--hard", "@~")
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.gh.Login = "me"
			recordSteps(t)
			was := staleServiceTicks(t, f)
			if tc.before != nil {
				tc.before(t, f)
			}

			began := time.Now()
			out, err := runCrew(t, f.Crew, append([]string{"tick"}, tc.args...)...)
			if err != nil {
				out += err.Error()
			}
			if !strings.Contains(out, tc.said) {
				t.Errorf("the tick said\n%s\nwant it to say %q", out, tc.said)
			}
			got, err := readServiceTicks(f.serviceTicksFile())
			if err != nil {
				t.Fatal(err)
			}
			if tc.counts {
				if got.Finished.At.Before(began) {
					t.Errorf("after the tick, the service's last tick finished at %v, want after %v when the tick began", got.Finished.At, began)
				}
			} else if !got.Finished.At.Equal(was.Finished.At) {
				t.Errorf("after the tick, the service's last tick finished at %v, want it still %v", got.Finished.At, was.Finished.At)
			}
			if tc.ran {
				if got.Started.At.Before(began) || got.running() {
					t.Errorf("after the tick, the record says the newest started at %v and ended at %v, want both after %v when the tick began", got.Started.At, got.Ended.At, began)
				}
			} else if !got.Started.At.Equal(was.Started.At) || !got.Ended.At.Equal(was.Ended.At) {
				t.Errorf("after the tick, the record says the newest started at %v and ended at %v, want them still %v and %v", got.Started.At, got.Ended.At, was.Started.At, was.Ended.At)
			}
		})
	}
}
