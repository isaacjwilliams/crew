package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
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

func TestTickCleansUpASpikeOnceItIsDelivered(t *testing.T) {
	eachSpike(t, func(t *testing.T, f testCrew, _ Goal, spike Task, delivered bool) {
		steps := recordSteps(t)
		f.tickProjects("p", true, &tickNews{c: f.Crew})
		if cleans := slices.Contains(steps(), "cleanup "+spike.Path); cleans != delivered {
			t.Errorf("crew tick cleans up after it: %v, want %v", cleans, delivered)
		}
	})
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
// sessions: a cleanup and a goal lead's input. A dispatch doesn't.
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
			f.task(t, "goal: 001-g", "status: pr-open", "pr: "+testPR)
			f.fakes.gh.PRs = []fakePR{prOpen()}
			f.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way.")}
			reportTask(t, f.Crew, "p", "002-merged", false, "project: p", "status: merged", "worktree: "+t.TempDir(), "worker_session: w2-session")
			ready := reportTask(t, f.Crew, "p", "003-ready", false, "project: p", "status: ready", "goal: 001-g")
			b.breaks(f.fakes)

			said := watchTerminal(t)
			err := cmdTick(f.Crew, nil)
			out := said()
			if err != nil {
				t.Fatalf("tick: %v\n%s", err, out)
			}
			if got, want := steps(), []string{"dispatch " + ready.Path + " --tick"}; !slices.Equal(got, want) {
				t.Errorf("tick ran the steps %q, want %q", got, want)
			}
			if !strings.Contains(out, "001-task: review round 1 recorded\n") {
				t.Errorf("tick said\n%s\nwant it to have recorded the new comment", out)
			}
			held := "crew tick sent goal leads nothing, cleaned up no worktree and closed no goal, since crew " + b.says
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
		"closed no goal, since crew couldn't list the sessions with claude agents: timed out after 50ms\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("tick said\n%s\nwant it to say %q", out, want)
		}
	}
}

// A tick past its limit is stopped with the step it runs as a process, and that step
// with its calls and what they started, so the next tick starts on schedule. A launch's
// call is stopped alone: the daemon it started runs on, and so does the daemon's worker.
func TestATickPastItsLimitIsStoppedWithItsSteps(t *testing.T) {
	f := newTestCrew(t, "git")
	merged := reportTask(t, f.Crew, "p", "002-merged", false, "project: p", "status: merged", "worktree: "+t.TempDir())
	cleanup := "cleanup " + merged.Path
	steps := recordSteps(t)
	dir := t.TempDir()
	stepPids, launchPids := filepath.Join(dir, "step"), filepath.Join(dir, "launch")
	// The cleanup's call starts a child that ignores TERM, and never ends.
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
		t.Fatalf("the tick still runs 30s after its start, past its 3s limit; it said:\n%s", contents(t, Doc{Path: said.Name()}))
	}
	t.Logf("stopped, %s after the start:\n%s", time.Since(started).Round(time.Millisecond), psOf(all))

	if code := tick.ProcessState.ExitCode(); code != 1 {
		t.Errorf("the stopped tick exited %d, want 1", code)
	}
	stopped := contents(t, Doc{Path: said.Name()})
	t.Logf("the stopped tick said:\n%s", stopped)
	if want := "crew: crew tick ran past its 3s limit, so crew stopped it, with 'crew cleanup "; !strings.Contains(stopped, want) {
		t.Errorf("the stopped tick said\n%s\nwant it to say %q", stopped, want)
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
	if got, want := steps(), []string{cleanup, cleanup}; !slices.Equal(got, want) {
		t.Errorf("the ticks ran the steps %q, want the stopped one's cleanup and the next one's", got)
	}
}

// A tick past its limit in a step it calls itself ends the step's call, and says
// which step it was in. What the step had said by then, as its service's journal
// keeps it, is shown already.
func TestATickPastItsLimitSaysWhichStepItCalled(t *testing.T) {
	f := newTestCrew(t, "git")
	// Sync says it can't read project a's PR, then gh never answers about p's.
	env, err := os.ReadFile(f.path("projects", "p", "project.env"))
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, string(env), "projects", "a", "project.env")
	const unknownPR = "https://github.com/o/r/pull/7"
	reportTask(t, f.Crew, "a", "001-other", false, "project: a", "status: pr-open", "base: main", "pr: "+unknownPR)
	f.task(t, "status: pr-open", "pr: "+testPR)
	onlyOnPath(t, "git", "sleep") // sleep for gh's stand-in

	tick := exec.Command(os.Args[0])
	tick.Env = append(os.Environ(), "CREW_TEST_TICK="+f.Home, "CREW_TEST_TICK_LIMIT=3s",
		"CREW_TEST_TICK_HANGS=gh pr view "+testPR, "CREW_TEST_TICK_STAND_INS="+f.fakes.standIns)
	said, err := tick.CombinedOutput()

	if code := tick.ProcessState.ExitCode(); code != 1 {
		t.Errorf("the stopped tick exited %d (%v), want 1", code, err)
	}
	for _, want := range []string{
		"crew: 001-other: couldn't read " + unknownPR + "\n",
		"crew: crew tick ran past its 3s limit, so crew stopped it, with 'crew sync', 'gh pr view " + testPR,
	} {
		if !strings.Contains(string(said), want) {
			t.Errorf("the stopped tick said\n%s\nwant it to say %q", said, want)
		}
	}
	standIns := f.fakes.standInPids()
	if len(standIns) != 1 {
		t.Errorf("crew left gh unanswered %d times, want once", len(standIns))
	}
	for _, pid := range slices.Concat(standIns...) {
		if processRuns(pid) {
			t.Errorf("gh's process %d still runs after the tick was stopped", pid)
		}
	}
}

// tickAsCrew is what this binary does as a crew tick that a test runs as a
// process of its own, so it can be stopped as crew is: it ticks the crew home
// with tickLimit set to limit, on fakes, and exits. CREW_TEST_TICK_HANGS, when
// it's set, is a command that never answers, whose stand-in writes its pids to
// the file CREW_TEST_TICK_STAND_INS names.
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
	fakes := &fakes{gh: fakeGH{Login: "me"}, standIns: os.Getenv("CREW_TEST_TICK_STAND_INS")}
	if hangs := os.Getenv("CREW_TEST_TICK_HANGS"); hangs != "" {
		fakes.hang(strings.Fields(hangs)...)
	}
	c := &Crew{Home: home, Host: "here", Settings: s, tools: tools{toolset: fakes}}
	exit(exitCode(cmdTick(c, nil)))
}

// When claude agents can't list the sessions, a machine whose lease another
// took stands down all the same, but stops no session, and says so.
func TestStandDownStopsNoSessionWhileClaudeCantListThem(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.homeOrigin(t)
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

// A check of what the reset would discard that fails, here a status that
// runs past its limit, stops the stand-down, with the home as it was.
func TestStandDownKeepsTheHomeWhenItCantTellWhatItHolds(t *testing.T) {
	f := newTestCrew(t, "git")
	f.homeOrigin(t)
	mine := filepath.Join(f.Home, "mine.txt")
	writeFile(t, f.Crew, "kept\n", "mine.txt")
	runIn(t, f.Home, "git", "add", "mine.txt")
	runIn(t, f.Home, "git", "commit", "-qm", "mine")
	runIn(t, f.Home, "git", "push", "-q")
	writeFile(t, f.Crew, "changed\n", "mine.txt")
	// A file system monitor that never answers, the first time it's asked,
	// keeps status waiting. The reset, if it went ahead, would find it quiet.
	dir := t.TempDir()
	monitor := filepath.Join(dir, "monitor")
	writeScript(t, monitor, "[ -e "+filepath.Join(dir, "asked")+" ] && exit 0\n: > "+filepath.Join(dir, "asked")+"\n/bin/sleep 600")
	runIn(t, f.Home, "git", "config", "core.fsmonitor", monitor)
	shorten(t, &gitHookLimit, 300*time.Millisecond)
	t.Cleanup(quietStops())

	err := f.standDown("laptop", &tickNews{c: f.Crew})
	if err == nil || !strings.Contains(err.Error(), "so it isn't reset") {
		t.Errorf("stand-down = %v, want it to refuse to reset", err)
	}
	if got, _ := os.ReadFile(mine); string(got) != "changed\n" {
		t.Errorf("mine.txt holds %q after the stand-down, want its uncommitted change", got)
	}
}

func TestStandDownKeepsTheHomeWhenItCantListWhatOriginLacks(t *testing.T) {
	f := newTestCrew(t, "git")
	// No upstream, so there's no telling which commits origin lacks.
	t.Cleanup(quietStops())

	err := f.standDown("laptop", &tickNews{c: f.Crew})
	if err == nil || !strings.Contains(err.Error(), "commits origin lacks, so it isn't reset") {
		t.Errorf("stand-down = %v, want it to refuse to reset", err)
	}
}

// The scratch index saveLostWork writes runs the repo's post-index-change
// hook, which has the hook limit, not the local one.
func TestSaveLostWorkLetsAHookTakeAsLongAsAHookMay(t *testing.T) {
	f := newTestCrew(t, "git")
	gitHook(t, f.Home, "post-index-change", "/bin/sleep 0.6")
	writeFile(t, f.Crew, "mine\n", "mine.txt")
	shorten(t, &gitLocalLimit, 300*time.Millisecond)

	if err := f.saveLostWork("lost/laptop"); err != nil {
		t.Fatalf("saveLostWork = %v, want the work saved", err)
	}
	if got, _ := git(f.Home, "show", "lost/laptop:mine.txt"); got != "mine" {
		t.Errorf("lost/laptop:mine.txt = %q, want the uncommitted file", got)
	}
}

// A tick starts no driver for a task with no step on record, and leaves its status as it
// is, whatever has happened to it.
func TestTickStartsNoDriverForATaskWithNoStepOnRecord(t *testing.T) {
	for name, made := range map[string]makesTask{
		"a round it hasn't had": func(t *testing.T) (testCrew, Task) {
			f := newTestCrew(t, "git")
			return f, f.task(t, "status: pr-open", "pr: "+testPR, "review_rounds: 1")
		},
		"an open question": func(t *testing.T) (testCrew, Task) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which page?"})
			return f, task
		},
		"a parent that moved": func(t *testing.T) (testCrew, Task) {
			f, task, _ := handedOverOnAParent(t)
			parentMoves[0].move(t, f)
			return f, task
		},
		"a PR that targets another branch": func(t *testing.T) (testCrew, Task) {
			f, task, _ := handedOverForRetarget(t, "agent/old")
			return f, task
		},
		"a worktree on another machine": func(t *testing.T) (testCrew, Task) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.movesHere(t, task)
			return f, task
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := made(t)
			before := task.Status()
			if drivers := f.startsDrivers(t); len(drivers) > 0 {
				t.Errorf("the tick started the drivers %q, want none", drivers)
			}
			if got := task.Status(); got != before {
				t.Errorf("the tick left the task %s, want %s", got, before)
			}
		})
	}
}

// The timer's crew tick records a round with stderr that no lead reads, so a
// round past MAX_REVIEW_ROUNDS reaches the lead's note with its next message.
func TestTickTellsTheLeadOfARoundPastTheLimit(t *testing.T) {
	f := newTestCrew(t, "git")
	f.setting(t, "MAX_REVIEW_ROUNDS=0")
	task := f.task(t, "status: pr-open", "pr: "+testPR)
	if err := task.AppendToSection("## Review rounds", ""); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.PRs = []fakePR{prOpen()}
	f.fakes.gh.Comments = []fakeComment{userComment(100, "Not this way.")}
	f.leadNews("lead", "p", "", false, 10000)

	if failed := f.tick(t); failed != "" {
		t.Fatalf("tick failed:\n%s", failed)
	}

	want := testTask + " has had 1 rounds of review (MAX_REVIEW_ROUNDS=0)"
	if msg := f.leadNews("lead", "p", "", false, 10000); !strings.Contains(msg, want) {
		t.Errorf("the lead's note says %q, want %q in it", msg, want)
	}
}

// A tick fails when its sync does, and only then: one task's step that fails,
// a cleanup say, fails nothing. Which projects sync fails on is sync's to say
// (TestSyncStopsAFetchThatNeverAnswers, and crew-e2e.sh's tick beside a
// project with no clone).
func TestTickFailsOnlyWhenItsSyncDoes(t *testing.T) {
	cases := []struct {
		name  string
		setUp func(t *testing.T, f testCrew)
		// failing is the step that fails, or "" for none.
		failing string
	}{
		{"its sync reads the one PR", func(t *testing.T, f testCrew) {
			f.task(t, "status: pr-open", "pr: "+testPR)
			f.fakes.gh.PRs = []fakePR{prOpen()}
		}, ""},
		{"one task's cleanup fails", func(t *testing.T, f testCrew) {
			f.task(t, "status: merged", "pr: "+testPR)
			// Of this tick's steps, only cleanup reads the worktree tool, so
			// sync works and cleanup fails.
			f.setting(t, "WORKTREE_TOOL=neither")
		}, "crew cleanup "},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			tc.setUp(t, f)
			failed, err := f.tickEnded(t)
			t.Logf("the steps that failed:\n%s", failed)
			if tc.failing != "" && !strings.Contains(failed, tc.failing) {
				t.Errorf("no step %q failed, want it to have", tc.failing)
			}
			if err != nil {
				t.Errorf("tick = %v, want it to succeed", err)
			}
		})
	}
}

// A tick whose sync fails holds back none of its other work: when sync can't
// fetch a project for its task in flight, the tick still cleans up the
// project's merged task, then fails with sync's reason, which the
// service's journal keeps as why (tickService).
func TestTickDoesItsOtherWorkBeforeItFailsWithSyncsReason(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t, "status: pr-open", "pr: "+testPR)
	merged := filepath.Join(f.work, "p", "002-merged")
	runIn(t, f.repo, "git", "worktree", "add", "-q", "-b", "agent/merged", merged)
	reportTask(t, f.Crew, "p", "002-merged", false, "project: p", "status: merged", "base: main",
		"branch: agent/merged", "worktree: "+merged, "pr: "+testPR)
	runIn(t, f.repo, "git", "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
	failed, err := f.tickEnded(t)
	t.Logf("the steps that failed:\n%s", failed)
	if want := "couldn't sync p: git fetch failed"; err == nil || err.Error() != want {
		t.Errorf("tick = %v, want %q", err, want)
	}
	if _, err := os.Stat(merged); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the merged task's worktree is still there (%v), want the tick to have cleaned it up", err)
	}
}

// A task that waited on origin or GitHub does its step's work and moves on with the first
// tick after they answer again, whether it waited before the step's call or after it. The
// step takes one call in all, and GitHub is asked once for what the step does there.
func TestATaskMovesOnATickAfterAnOutage(t *testing.T) {
	gitHubGone := func(t *testing.T, f testCrew) (back func()) {
		f.fakes.gh.Down = true
		return func() { f.fakes.gh.Down = false }
	}
	originGone := func(t *testing.T, f testCrew) (back func()) {
		clone := gitRepo{t, f.repo}
		cutOff(clone)
		return func() { f.reconnect(clone) }
	}
	const createsPR, comments = "gh pr create ", "gh api --silent repos/{owner}/{repo}/issues/12/comments "
	// Its call writes the PR's text, and then crew needs both.
	opensPR := func(t *testing.T) (testCrew, Task, []func() string) {
		f, task := openingTask(t)
		return f, task, []func() string{func() string { return prText }}
	}
	for name, c := range map[string]struct {
		task   func(t *testing.T) (testCrew, Task, []func() string) // and what its calls do
		step   worker.Step
		gone   func(t *testing.T, f testCrew) (back func())
		called int    // the step's, during the outage
		asks   string // what the step asks of GitHub
		moves  []string
	}{
		"origin, after the call": {opensPR, worker.OpeningPR{}, originGone, 1, createsPR, []string{moveNoReview, moveHandedOver}},
		"GitHub, after the call": {opensPR, worker.OpeningPR{}, gitHubGone, 1, createsPR, []string{moveNoReview, moveHandedOver}},
		"origin, before the call": {func(t *testing.T) (testCrew, Task, []func() string) {
			s := judgedSettling(t, settlings["a round"])
			s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task)))
			settled := gitRepo{t, s.f.worktree()}.git("rev-parse", "HEAD")
			s.f.movesHere(t, s.task) // so the call needs the settled branch from origin
			s.f.forgets(t, settled)
			return s.f, s.task, []func() string{replies(returning(verdict(false)))}
		}, worker.JudgingResolution{}, originGone, 0, comments, []string{moveNoReview}},
		"GitHub, before the call": {func(t *testing.T) (testCrew, Task, []func() string) {
			f, task, wt, red := redTask(t)
			gitHubGone(t, f) // so the task enters the step and makes no call
			f.driveTurns(t, task, takingTurns(t))
			turns, _ := fixesRedCI(wt, red)
			return f, task, turns
		}, worker.FixingCI{}, gitHubGone, 0, comments, fixedMoves[1:]},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, turns := c.task(t)
			a := takingTurns(t, turns...)
			before, had := movesOf(t, task), len(endsOf(t, task, c.step))
			calls := func() int { return len(endsOf(t, task, c.step)) - had }
			back := c.gone(t, f)
			for range 2 {
				f.driveTurns(t, task, a)
			}
			if moves := movesOf(t, task); !slices.Equal(moves, before) || calls() != c.called {
				t.Fatalf("during the outage, the task made the moves %q and %d calls, want it to wait after %q and %d", moves, calls(), before, c.called)
			}

			back()
			f.startsADriver(t, task)
			f.driveTurns(t, task, a)
			if moves, want := movesOf(t, task), slices.Concat(before, c.moves); !slices.Equal(moves, want) || calls() != 1 {
				t.Errorf("after the tick, the task has made the moves %q and %d calls at the step, want %q and 1", moves, calls(), want)
			}
			asked := slices.DeleteFunc(slices.Clone(f.fakes.ran), func(line string) bool { return !strings.HasPrefix(line, c.asks) })
			if len(asked) != 1 {
				t.Errorf("crew asked GitHub %q, want %q once", asked, c.asks)
			}
		})
	}
}

// With GitHub or origin out of reach, a tick still starts the drivers and dispatches the
// ready tasks, and a driver's call runs. Work reaches an origin that answers.
func TestTickGoesOnThroughAnOutage(t *testing.T) {
	const noGitHub = "this tick reads no PR's comments, checks or conflicts: "
	for name, c := range map[string]struct {
		begin func(t *testing.T, f testCrew)
		says  string // what the tick says didn't answer
		// takesPushes is whether origin still answers.
		takesPushes bool
	}{
		"GitHub refuses": {func(t *testing.T, f testCrew) { f.fakes.gh.Down = true }, noGitHub, true},
		"GitHub never answers": {func(t *testing.T, f testCrew) {
			shorten(t, &ghLimit, 100*time.Millisecond)
			shorten(t, &ghLoginLimit, 100*time.Millisecond)
			f.fakes.hang("gh")
		}, noGitHub, true},
		"origin refuses": {func(t *testing.T, f testCrew) {
			cutOff(gitRepo{t, f.repo})
		}, "couldn't sync p: git fetch failed", false},
		"origin never answers": {func(t *testing.T, f testCrew) {
			shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
			gitRepo{t, f.repo}.git("remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
		}, "couldn't sync p: git fetch failed", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := withACommit(atStep(worker.Observing{}))(t)
			f.set(t, task, "base_sha", f.tipOf(t, "main"))
			ready := reportTask(t, f.Crew, "p", "002-ready", false, "project: p", "status: ready", "base: main", "branch: agent/ready", "go_ahead: 003-other merged")
			reportTask(t, f.Crew, "p", "003-other", false, "status: merged")
			f.setting(t, "MAX_WORKERS=5")
			had := f.originsBranch(t)
			c.begin(t, f)

			drivers := recordSteps(t)
			said := watchTerminal(t)
			_, err := f.tickEnded(t)
			if err == nil { // crew status shows that the tick is failing by this
				t.Fatal("the tick succeeds, want it to fail once it has done the rest")
			}
			if out := said() + err.Error(); !strings.Contains(out, c.says) {
				t.Errorf("the tick says\n%s\nwant it to say %q", out, c.says)
			}
			waitUntil(t, "both drivers start", func() bool { return len(drivers()) == 2 })
			for _, id := range []Task{task, ready} {
				if !slices.Contains(drivers(), "drive "+id.Path) {
					t.Errorf("the tick started the drivers %q, want %s's among them", drivers(), id.ID())
				}
			}

			a := watched(t, agenttest.Returns(foundNone))
			f.driveWith(task, a) // it fails at the next step, whose call this test has no return for
			if len(a.started) == 0 || a.started[0].Role != agent.Observer {
				t.Errorf("the task's driver started the calls %+v, want the observer's", a.started)
			}
			want := had
			if c.takesPushes {
				want = gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
			}
			if at := f.originsBranch(t); at != want {
				t.Errorf("origin's branch is at %s, want %s", at, want)
			}
		})
	}
}

// A task whose dependency merged while origin was out of reach waits for the merge, and
// the tick says why. The first tick that can fetch it starts the task on it.
func TestTickStartsATaskOnItsDependencysMergeOnceOriginAnswers(t *testing.T) {
	f := newTestCrew(t, "git")
	child := dependingOnTask(t, f)
	f.pushFromElsewhere(t, "main", "merged.go", "package a\n")
	pr := prOpen()
	pr.State, pr.MergeCommit = "MERGED", f.tipOf(t, "main")
	f.fakes.gh.PRs = []fakePR{pr}
	needed, err := f.resolveTask(testTask)
	if err != nil {
		t.Fatal(err)
	}
	f.set(t, needed, "pr", testPR)
	repo := gitRepo{t, f.repo}
	cutOff(repo)

	drivers := recordSteps(t)
	said := watchTerminal(t)
	f.tick(t)
	if out, want := said(), "002-child: dispatch held back: 002-child needs 001-task, whose merge isn't on origin/main as crew last fetched it, and crew couldn't fetch it now"; !strings.Contains(out, want) {
		t.Errorf("the tick says\n%s\nwant it to say %q", out, want)
	}
	wantNotBegun(t, child)
	f.reconnect(repo)
	f.tick(t)
	waitUntil(t, "the task's driver starts", func() bool { return slices.Contains(drivers(), "drive "+child.Path) })
	if got := child.Get("base_sha"); got != pr.MergeCommit {
		t.Errorf("the task starts at %s, want the merge, %s", got, pr.MergeCommit)
	}
}

// A question on a task that's with the user, from a red CI round past the limit
// say, waits on the user beside its PR: the task stays pr-open, and no tick tries
// to set another status.
func TestTickLeavesADrivenTaskItsStatus(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{}, "pr: "+testPR)
	f.fakes.gh.PRs = []fakePR{prOpen()}
	opened(t, task, Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Text: "CI is still red. What now?", Head: "0a1b2c3"})
	for range 2 {
		if refused := f.tick(t); refused != "" {
			t.Errorf("a step of the tick was refused: %s", refused)
		}
	}
	if set := statusRecords(recordsAfter(t, task, 0)); len(set) > 0 {
		t.Errorf("the ticks recorded the statuses %+v, want none", set)
	}
	if got := task.Status(); got != PROpen {
		t.Errorf("the task reads as %s, want pr-open", got)
	}
}

// The tick changes nothing of a driven task whose status crew can't tell, and says
// why: it only starts its driver, which leaves the reason in drive.log.
func TestTickLeavesATaskWhoseStatusItCantTell(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithUser{}, "pr: "+testPR)
	addUnchecked(t, task, Stepped{Step: "waiting", Move: "Implemented"})
	before := ledgerFiles(t, task)
	said := watchTerminal(t)
	f.tick(t)
	if out, want := said(), testTask+`: crew tick only tries its driver, since crew can't tell its status: crew can't load the step it's in: no step is named "waiting"`; !strings.Contains(out, want) {
		t.Errorf("crew tick says\n%s\nwant %s", out, want)
	}
	if after := ledgerFiles(t, task); after != before {
		t.Errorf("crew tick changed the task to\n%s\nfrom\n%s", after, before)
	}
}

// prReadOnce is a task's open PR with a comment of the user's recorded, whose
// updatedAt is older than that read. It runs on synctest's clock.
func prReadOnce(t *testing.T) *roundsHistory {
	t.Helper()
	h := newRoundsHistory(t)
	h.updated()
	time.Sleep(time.Minute)
	h.fakes.gh.Comments = []fakeComment{userComment(1, "First.")}
	h.tick(t)
	if !hasComment(t, h, 1) {
		t.Fatal("the first comment wasn't recorded")
	}
	// A comment posted in the second of that read wouldn't be after it.
	time.Sleep(time.Minute)
	return h
}

// hasComment says whether a review round of the task holds comment id.
func hasComment(t *testing.T, h *roundsHistory, id int) bool {
	t.Helper()
	return holding(t, h.task, func(r *Round) bool {
		return slices.ContainsFunc(r.Comments, func(cm UserComment) bool { return cm.ID == strconv.Itoa(id) })
	}) > 0
}

func TestTickRecordsACommentAtOnceWhenItsPRsUpdatedAtMoves(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)
		time.Sleep(3 * time.Minute)
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, userComment(2, "Second."))
		h.updated()

		h.tick(t)

		if !hasComment(t, h, 2) {
			t.Error("the comment wasn't recorded by the next tick")
		}
	})
}

// commentReads runs run, and gives back how many times crew asked GitHub for a
// PR's conversation comments meanwhile: once for each read. The PR is testPR,
// number 12.
func commentReads(t *testing.T, h *roundsHistory, run func()) int {
	t.Helper()
	log := logCalls(t, h.fakes)
	log.skip(t)
	run()
	n := 0
	for _, call := range log.next(t) {
		if strings.Contains(call, "/issues/12/comments") {
			n++
		}
	}
	return n
}

// tickFor runs crew tick every 3 minutes for d.
func tickFor(t *testing.T, h *roundsHistory, d time.Duration) {
	t.Helper()
	for range d / (3 * time.Minute) {
		time.Sleep(3 * time.Minute)
		h.tick(t)
	}
}

func TestTickDoesntReadAnUnchangedPRsCommentsEveryTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)

		if n := commentReads(t, h, func() { tickFor(t, h, 30*time.Minute) }); n != 0 {
			t.Errorf("crew read the comments %d times in half an hour, want none", n)
		}
	})
}

// Posted just after a read, the longest wait there is.
func TestTickRecordsACommentWithinAnHourThoughUpdatedAtStays(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, userComment(2, "Second."))

		tickFor(t, h, time.Hour)

		if !hasComment(t, h, 2) {
			t.Error("the comment wasn't recorded within an hour")
		}
	})
}

// GitHub's list may lag: the read just after a comment is posted leaves it out.
func TestTickRecordsACommentItsFirstReadLeftOutWithinAnHour(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)
		time.Sleep(commentsReadEvery)
		posted := time.Now()
		second := userComment(2, "Second.")
		time.Sleep(time.Second)
		if n := commentReads(t, h, func() { h.tick(t) }); n != 1 {
			t.Fatalf("crew read the comments %d times just after the comment was posted, want once", n)
		}
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, second)

		tickFor(t, h, time.Until(posted.Add(time.Hour)))

		if !hasComment(t, h, 2) {
			t.Error("the comment wasn't recorded within an hour")
		}
	})
}

// A read takes its time after the tick found it due. That mustn't put the next
// read off past the 19th tick.
func TestTickReadsAgain19TicksAfterAReadThatStartedLate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)
		time.Sleep(commentsReadEvery)
		due := time.Now()
		// crew sync's read of the PR comes before the read of its comments.
		h.whileRuns([]string{"gh", "pr", "view"}, func() { time.Sleep(time.Second) })
		if n := commentReads(t, h, func() { h.tick(t) }); n != 1 {
			t.Fatalf("the tick an hour on read the comments %d times, want once", n)
		}
		time.Sleep(time.Until(due.Add(19 * 3 * time.Minute)))

		if n := commentReads(t, h, func() { h.tick(t) }); n != 1 {
			t.Errorf("the 19th tick read the comments %d times, want once", n)
		}
	})
}

func TestTickReadsAQuietPRsCommentsHourlyAndCommitsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)
		commits := func() string { return gitRepo{t, h.Home}.git("rev-list", "--count", "HEAD") }
		before := commits()

		if n := commentReads(t, h, func() { tickFor(t, h, 3*time.Hour) }); n != 3 {
			t.Errorf("crew read the comments %d times in three hours, want 3", n)
		}
		if after := commits(); after != before {
			t.Errorf("the ledger went from %s commits to %s, want no more", before, after)
		}
	})
}

// However a comment was found, the hourly reads after it record it no more.
func TestTickRecordsACommentOnceThroughHoursOfReads(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)
		theirs := userComment(2, "Why?")
		theirs.Login, theirs.Collaborator = "them", true
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, theirs)

		tickFor(t, h, 4*time.Hour)

		if n := holding(t, h.task, func(*Round) bool { return true }); n != 1 {
			t.Errorf("the task has %d rounds, want 1", n)
		}
		if n := openCount(h.task); n != 1 {
			t.Errorf("the task has %d open questions, want 1", n)
		}
	})
}

func TestTickReadsAgainAtOnceWhenAPRsCommentsCouldntBeRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := prReadOnce(t)
		h.fakes.onRun = func(args []string) {
			if strings.Contains(strings.Join(args, " "), "/comments") {
				h.fakes.change(func() { h.fakes.gh.Down = true })
			}
		}
		time.Sleep(commentsReadEvery)
		h.tick(t)
		if !h.fakes.gh.Down {
			t.Fatal("the tick an hour on didn't read the comments")
		}
		h.fakes.onRun, h.fakes.gh.Down = nil, false

		if n := commentReads(t, h, func() { tickFor(t, h, 3*time.Minute) }); n != 1 {
			t.Errorf("the tick after a failed read read the comments %d times, want once", n)
		}
	})
}
