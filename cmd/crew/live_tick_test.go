package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// countsLiveRuns gives a function that runs crew tick so many times, and gives
// back how many runs of the live checks they started.
func (f testCrew) countsLiveRuns(t *testing.T) func(ticks int) int {
	t.Helper()
	steps := recordEveryStep(t)
	watchTerminal(t)
	total := 0
	return func(ticks int) int {
		t.Helper()
		before := total
		for range ticks {
			last := readLiveRecord().Started
			f.tick(t)
			if !readLiveRecord().Started.Equal(last) {
				total++
			}
		}
		runs := func() int {
			return len(slices.DeleteFunc(steps(), func(s string) bool { return s != liveRunStep }))
		}
		waitUntil(t, "each run started", func() bool { return runs() >= total })
		if got := runs(); got != total {
			t.Errorf("%d run(s) started, where %d are on record", got, total)
		}
		return total - before
	}
}

// lastRunWas makes the last run crew tick started that long ago.
func (f testCrew) lastRunWas(t *testing.T, ago time.Duration) {
	t.Helper()
	if err := f.changeLiveRecord(func(r *liveRecord) { r.Started = time.Now().Add(-ago) }); err != nil {
		t.Fatal(err)
	}
}

// waitedFor makes each check without a verdict have waited that long for one.
func (f testCrew) waitedFor(t *testing.T, long time.Duration) {
	t.Helper()
	err := f.changeLiveRecord(func(r *liveRecord) {
		for i := range r.Checks {
			if !r.Checks[i].WaitsSince.IsZero() {
				r.Checks[i].WaitsSince = time.Now().Add(-long)
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
}

// standIns are the live checks by their names, but each ends as end says at once.
func (f testCrew) standIns(end func(name string) error) []liveCheck {
	checks := f.liveChecks()
	for i := range checks {
		name := checks[i].name
		checks[i].run = func(context.Context, string) (bool, error) { return true, end(name) }
	}
	return checks
}

// On a machine with no record of a run, and after Claude Code or crew changes
// version, a tick starts one run of the live checks, which makes them all. Once
// they have a verdict, no later tick starts another, however long ago the run was.
func TestATickStartsOneRunOfTheLiveChecksForEachChangeOfVersion(t *testing.T) {
	f := newTestCrew(t, "git")
	runs := f.countsLiveRuns(t)
	for _, on := range []struct{ change, claude, crew string }{
		{"no run on record", "2.1.333", "0.41.0"},
		{"Claude Code's version changed", "2.1.334", "0.41.0"},
		{"crew's version changed", "2.1.334", "0.42.0"},
	} {
		f.installed(t, on.claude, on.crew)
		if got := runs(3); got != 1 {
			t.Fatalf("%s: three ticks started %d runs, want 1", on.change, got)
		}
		var mu sync.Mutex
		var made []string
		checks := f.standIns(func(name string) error {
			mu.Lock()
			defer mu.Unlock()
			made = append(made, name)
			return nil
		})
		if err := f.another().runLiveChecksFromTick(checks); err != nil {
			t.Fatal(err)
		}
		want := namesOf(f.liveChecks())
		slices.Sort(made)
		slices.Sort(want)
		if !slices.Equal(made, want) {
			t.Errorf("%s: the run made the checks %q, want %q", on.change, made, want)
		}
		f.lastRunWas(t, 48*time.Hour)
		if got := runs(3); got != 0 {
			t.Errorf("%s: %d more runs started once every check had a verdict", on.change, got)
		}
	}
}

// tickWithout takes tool off the machine and runs a tick, which fails for want of it.
func (f testCrew) tickWithout(t *testing.T, tool string) {
	t.Helper()
	f.fakes.missing = []string{tool}
	want := "'" + tool + "' is required but not installed"
	if _, err := f.tickEnded(t); err == nil || err.Error() != want {
		t.Fatalf("the tick = %v, want %q", err, want)
	}
}

// The checks don't need gh, so a tick that fails for want of it still starts their run.
func TestATickWithoutGhStartsTheLiveChecks(t *testing.T) {
	f := newTestCrew(t, "git")
	f.installed(t, "2.1.333", "0.41.0")
	steps := recordEveryStep(t)
	f.tickWithout(t, "gh")
	waitUntil(t, "the run started", func() bool { return slices.Equal(steps(), []string{liveRunStep}) })
}

// A project added later brings a check of its own, so a tick starts one more run.
func TestATickStartsARunForAProjectAddedLater(t *testing.T) {
	f := newTestCrew(t, "git")
	f.installed(t, "2.1.333", "0.41.0")
	runs := f.countsLiveRuns(t)
	pass := func() {
		if err := f.another().runLiveChecksFromTick(f.standIns(func(string) error { return nil })); err != nil {
			t.Fatal(err)
		}
		f.lastRunWas(t, retryLiveChecks)
	}
	runs(1)
	pass()
	writeFile(t, f.Crew, "REPO="+f.repo+"\nWORK_ROOT="+f.work+"\nDEFAULT_BRANCH=main\nWORKTREE_TOOL=git\n", "projects", "q", "project.env")
	if got := runs(2); got != 1 {
		t.Errorf("two ticks started %d run(s) once q was added, want 1", got)
	}
	pass()
	if got := runs(2); got != 0 {
		t.Errorf("%d more run(s) started once q's check had passed", got)
	}
}

// A check that failed has its verdict: crew doesn't run it again by itself.
func TestATickStartsNoRunForACheckThatFailed(t *testing.T) {
	f := newTestCrew(t, "git")
	f.installed(t, "2.1.333", "0.41.0")
	runs := f.countsLiveRuns(t)
	runs(1)
	if err := f.another().runLiveChecksFromTick(f.standIns(func(string) error { return errors.New("it broke") })); exitCode(err) != 1 {
		t.Fatalf("a run whose checks failed = %v, want exit 1", err)
	}
	f.lastRunWas(t, 48*time.Hour)
	if got := runs(2); got != 0 {
		t.Errorf("%d more runs started", got)
	}
}

// recordedCall is what Claude Code wrote in a recorded call.
func recordedCall(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("agent/claude/testdata/" + name + "/1.output")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// When Claude Code can't use its service, crew's own checks can't be judged by
// its calls. None shows as failed but the one that did in the same run, and crew
// tries again an hour after the last run started, and no sooner.
//
// No account reaches its limit on cue, so that call is written by hand. agent/claude's
// TestOnlyARejectedRateLimitEventEndsATurnAtAUsageLimitWhereverAReadStarts says where
// its lines come from.
func TestAnOutageLeavesTheLiveChecksToTryAgainInAnHour(t *testing.T) {
	const limited = `{"type":"rate_limit_event","rate_limit_info":{"status":"rejected","resetsAt":1797321600,"rateLimitType":"seven_day"},"session_id":"s"}` + "\n" +
		`{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"You've hit your weekly limit","session_id":"s"}` + "\n"
	for name, output := range map[string]string{
		"offline":          recordedCall(t, "offline"),
		"signed out":       recordedCall(t, "signed-out"),
		"at a usage limit": limited,
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.installed(t, "2.1.333", "0.41.0")
			runs := f.countsLiveRuns(t)
			runs(1)
			f.fakes.claude.StreamAnswers = func(string) string { return output }
			checks := f.liveChecks()
			// A17's calls are started by a crew process, which has no fakes.
			fails := slices.IndexFunc(agent.Contract, func(c agent.Check) bool { return c.Obligation == "A17" })
			checks[fails].run = failingCheck.run
			results := runLive(t.Context(), checks, 2*time.Second)
			if err := f.changeLiveRecord(func(r *liveRecord) { r.recordRun(results, f.installedVersions()) }); err != nil {
				t.Fatal(err)
			}

			var failed []string
			for _, r := range results {
				if r.failed != "" {
					failed = append(failed, r.name+": "+r.failed)
				} else if r.unjudged == "" {
					t.Errorf("%s passed", r.name)
				}
			}
			want := "1 of Claude Code's checks failed: crew doctor --with-agents runs them all again\n" +
				"  " + checks[fails].name + "\n    it broke\nworkers running: "
			if text := plainText(readReport(f.Crew, "p")); !strings.HasPrefix(text, want) || strings.Contains(text, "verdict") {
				t.Errorf("status shows:\n%s\nwant it to start:\n%s\nand to say nothing of the rest; what failed: %q", text, want, failed)
			}

			f.lastRunWas(t, 59*time.Minute)
			if got := runs(2); got != 0 {
				t.Errorf("%d run(s) started within the hour", got)
			}
			f.lastRunWas(t, time.Hour)
			if got := runs(2); got != 1 {
				t.Errorf("two ticks after the hour started %d run(s), want 1", got)
			}
		})
	}
}

// status names the checks that have gone a day without a verdict, with why when
// a run said, however they came to have none.
func TestStatusNamesTheChecksWithoutAVerdictForADay(t *testing.T) {
	for name, c := range map[string]struct {
		leave func(t *testing.T, f testCrew) // what became of the runs
		names func(f testCrew) []string
		why   string
	}{
		"no run could start": {func(t *testing.T, f testCrew) {
			writeFile(t, f.Crew, "", "logs") // where a run's directory of logs goes
			f.tick(t)
		}, nil, "no run has finished"},
		"Claude Code isn't on the service's PATH": {func(t *testing.T, f testCrew) {
			f.tickWithout(t, "claude")
		}, nil, "no run has finished"},
		"every project was paused": {func(t *testing.T, f testCrew) {
			pause(t, f, "p")
			f.tick(t)
		}, nil, "no run has finished"},
		"the run was killed partway": {func(t *testing.T, f testCrew) {
			recordSteps(t) // the run starts, and records nothing
			f.tick(t)
		}, nil, "no run has finished"},
		"one check had no service": {func(t *testing.T, f testCrew) {
			recordSteps(t)
			f.tick(t)
			first := f.liveChecks()[0].name
			f.checkAgents(t.Context(), f.standIns(func(name string) error {
				if name == first {
					return agent.NoService{Why: "Not logged in"}
				}
				return nil
			}))
		}, func(f testCrew) []string { return namesOf(f.liveChecks())[:1] }, agent.NoService{Why: "Not logged in"}.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.installed(t, "2.1.333", "0.41.0")
			recordSteps(t)
			watchTerminal(t)
			c.leave(t, f)

			f.waitedFor(t, 23*time.Hour)
			if text := plainText(readReport(f.Crew, "p")); strings.Contains(text, "verdict") {
				t.Errorf("after 23 hours, status shows:\n%s", text)
			}
			f.waitedFor(t, 24*time.Hour)
			names := namesOf(f.liveChecks())
			if c.names != nil {
				names = c.names(f)
			}
			want := "\n" + strconv.Itoa(len(names)) + " of Claude Code's checks without a verdict for a day: crew doctor --with-agents runs them all now\n"
			for _, name := range names {
				want += "  " + name + " — " + c.why + "\n"
			}
			if text := plainText(readReport(f.Crew, "p")); !strings.HasSuffix(text, want) {
				t.Errorf("after a day, status shows:\n%s\nwant it to end:\n%s", text, want)
			}
		})
	}
}

// A run that takes its time holds up nothing a tick does: with one under way, a
// round of review and a ready task go out as they do with no run due.
func TestATickDoesntWaitForTheLiveChecks(t *testing.T) {
	for _, due := range []bool{true, false} {
		t.Run(fmt.Sprintf("a run due: %v", due), func(t *testing.T) {
			f, round := withARound(t)
			ready := reportTask(t, f.Crew, "p", "002-ready", false, "project: p", "status: ready", "base: main", "branch: agent/ready", "go_ahead: 003-other merged")
			reportTask(t, f.Crew, "p", "003-other", false, "status: merged")
			f.installed(t, "2.1.333", "0.41.0")
			want := []string{"drive " + round.Path, "drive " + ready.Path}
			if due {
				want = append(want, liveRunStep)
			} else if err := f.checkAgents(t.Context(), f.standIns(func(string) error { return nil })); err != nil {
				t.Fatal(err)
			}
			steps := recordEveryStep(t)
			over, ended := filepath.Join(t.TempDir(), "over"), filepath.Join(t.TempDir(), "ended")
			// The run goes on until the test says it's over, or for longer than its checks may take.
			stepDoes(t, `case "$(/bin/ps -o args= -p $PPID)" in *--from-tick) n=0; until [ -e '`+over+`' ] || [ $n = 200 ]; do `+
				sleepPath+` 1; n=$((n+1)); done; echo >'`+ended+`';; esac`)
			f.tick(t)
			if isFile(ended) {
				t.Error("the tick waited for the checks")
			}
			waitUntil(t, "all of it started", func() bool { return len(steps()) >= len(want) })
			got := steps()
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("the tick started %q, want %q", got, want)
			}
			if err := os.WriteFile(over, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			if due {
				waitUntil(t, "the run ended", func() bool { return isFile(ended) })
			}
		})
	}
}

// Crew starts no run while every project is paused, and one as soon as any isn't.
// A run that comes to start anyway makes no call then, nor on a machine that
// doesn't run the crew.
func TestTheLiveChecksRunByThemselvesOnlyWhereTheCrewWorks(t *testing.T) {
	f := newTestCrew(t, "git")
	f.installed(t, "2.1.333", "0.41.0")
	runs := f.countsLiveRuns(t)
	refuses := func(want string) {
		t.Helper()
		err := f.another().runLiveChecksFromTick(f.standIns(func(name string) error {
			t.Errorf("it made the check %q", name)
			return nil
		}))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("the run = %v, want a refusal that says %q", err, want)
		}
	}
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	pause(t, f, "p")
	pause(t, f, "q")
	if got := runs(2); got != 0 {
		t.Errorf("%d run(s) started with every project paused", got)
	}
	refuses("every project is paused")
	unpause(t, f, "q")
	if got := runs(2); got != 1 {
		t.Errorf("two ticks started %d run(s) with q working, want 1", got)
	}
	writeFile(t, f.Crew, "there\n", "host")
	refuses("crew runs on there")
}

// Crew pause, an upgrade and a move to another machine don't wait for a run under
// way. It ends its calls by itself, starts no more and records nothing.
func TestARunOfTheLiveChecksEndsOnceCrewMayNotRunThem(t *testing.T) {
	for name, c := range map[string]struct {
		stop func(t *testing.T, f testCrew) error
		says string
	}{
		"crew pause": {func(t *testing.T, f testCrew) error {
			_, _, err := f.pausing(t)
			return err
		}, "every project is paused"},
		"crew upgrade": {func(t *testing.T, f testCrew) error {
			return upgrades("v99.0.0")(f.Crew)
		}, "every project is paused"},
		"an upgrade that has resumed already": {func(t *testing.T, f testCrew) error {
			writeFile(t, f.Crew, "99.0.0\n", "VERSION")
			return nil
		}, "crew is now version 99.0.0"},
		"another machine takes the crew": {func(t *testing.T, f testCrew) error {
			writeFile(t, f.Crew, "there\n", "host")
			return nil
		}, "crew runs on there"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			watchTerminal(t)
			f.installed(t, "2.1.333", "0.41.0")
			runIn(t, f.Home, "git", "add", "VERSION")
			f.release(t, "v99.0.0")
			pidsFile := filepath.Join(t.TempDir(), "pids")
			t.Setenv("CREW_TEST_SLEEP", sleepPath)
			real := f.another()
			real.tools = tools{toolset: claudeStoodIn{pidsFile: pidsFile}}
			hangs := real.liveChecks()[slices.IndexFunc(agent.Contract, func(c agent.Check) bool { return c.Obligation == "A14" })]
			lets := make(chan struct{})
			stubborn := liveCheck{"ends late", func(context.Context, string) (bool, error) { <-lets; return true, errors.New("it broke") }}
			ended := make(chan error, 1)
			go func() { ended <- f.another().runLiveChecksFromTick([]liveCheck{hangs, stubborn}) }()
			pids := waitForPids(t, pidsFile)
			killAtCleanup(t, pids...)

			if err := c.stop(t, f); err != nil {
				t.Errorf("it = %v", err)
			}
			select {
			case err := <-ended:
				t.Errorf("the run ended before its last check did: %v", err)
			default:
			}
			waitUntil(t, "the run's call ended", func() bool { return !slices.ContainsFunc(pids, processRuns) })
			close(lets)
			if err := <-ended; err == nil || !strings.HasPrefix(err.Error(), "stopped Claude Code's checks: ") || !strings.Contains(err.Error(), c.says) {
				t.Errorf("the run = %v, want it stopped since %s", err, c.says)
			}
			if got := readLiveRecord(); len(got.Checks) != 0 {
				t.Errorf("the run recorded %+v", got)
			}
		})
	}
}

// A run stopped before its calls start makes none.
func TestARunOfTheLiveChecksStoppedBeforeItsCallsStartsNone(t *testing.T) {
	stopped := errors.New("every project is paused")
	for name, stopAt := range map[string]func(f testCrew, checks []liveCheck, stop func()){
		"while it asks for Claude Code's version": func(f testCrew, _ []liveCheck, stop func()) {
			f.fakes.onRun = func(args []string) {
				if slices.Equal(args, []string{"claude", "--version"}) {
					stop()
				}
			}
		},
		"while it makes the scratch repos": func(_ testCrew, checks []liveCheck, stop func()) {
			for i, check := range checks {
				checks[i].run = func(ctx context.Context, dir string) (bool, error) {
					stop()
					return check.run(ctx, dir)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			watchTerminal(t)
			f.installed(t, "2.1.333", "0.41.0")
			ctx, stop := context.WithCancelCause(t.Context())
			checks := f.liveChecks()
			stopAt(f, checks, func() { stop(stopped) })

			err := f.checkAgents(ctx, checks)
			if want := "stopped Claude Code's checks: " + stopped.Error(); err == nil || err.Error() != want {
				t.Errorf("the run = %v, want %q", err, want)
			}
			if calls := f.fakes.claude.Prints; len(calls) != 0 {
				t.Errorf("the run started %d calls, the first %q", len(calls), calls[0])
			}
			if got := readLiveRecord(); len(got.Checks) != 0 {
				t.Errorf("the run recorded %+v", got)
			}
		})
	}
}

// Nor does A17's check, once it's stopped, start the process that would start its call.
func TestA17StoppedBeforeItsCallStartsNoProcessForIt(t *testing.T) {
	f := newTestCrew(t, "git")
	a17 := f.liveChecks()[slices.IndexFunc(agent.Contract, func(c agent.Check) bool { return c.Obligation == "A17" })]
	ctx, stop := context.WithCancel(t.Context())
	stop()
	// A process it had started would be in the error, for not saying that its call started.
	_, err := a17.run(ctx, t.TempDir())
	if want := "once the process that started the call exited of its own accord: context canceled"; err == nil || err.Error() != want {
		t.Errorf("the check = %v, want %q", err, want)
	}
}
