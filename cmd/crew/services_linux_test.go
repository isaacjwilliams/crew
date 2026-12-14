package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// failedTickRun is what systemctl show says of crew-tick.service once a run
// that ended 3 minutes ago failed: how it ended, by systemd's Result and
// ExecMainStatus, and the ID its journal lines carry.
func failedTickRun(result string, status int) string {
	return fmt.Sprintf("ActiveState=failed\nResult=%s\nExecMainStatus=%d\nInvocationID=4d1c8f\nExecMainExitTimestamp=%s",
		result, status, systemdTime(3*time.Minute))
}

// tickHealth is what crew status says of the tick's service on c, from what
// the fakes say systemd says of it: the line plain crew status prints, the
// same line in the live view's report, and the words of the live view's bar.
func tickHealth(t *testing.T, c *Crew) (plain, live, bar string) {
	t.Helper()
	out, err := runCrew(t, c, "status", "--plain", "--project", "p")
	if err != nil {
		t.Fatalf("crew status: %v\n%s", err, out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "tick ") || strings.HasPrefix(line, "couldn't read the tick") {
			plain = line
		}
	}
	m := newLiveStatus(feedOf(c, "p", othersInFull, false))
	settle(m, m.Init())
	for _, l := range m.lines {
		if l.key == "tick" {
			live = l.head
		}
	}
	return plain, live, m.tickWords()
}

// What crew status says of the tick's service, plain and in the live view,
// for each thing systemd says of it. It says nothing while the runs succeed,
// or while one is under way. It says the tick's stopped when the timer that
// starts it isn't on, and failing when its last run failed, with how in the
// tick's own words. With either, it says when the last run ended. It says
// nothing of a service that's off on purpose, because this machine doesn't
// run the crew; and every project paused hides neither.
func TestStatusSaysWhenTheTickServiceIsStoppedOrFailing(t *testing.T) {
	disabled := "UnitFileState=disabled\nActiveState=inactive"
	cases := []struct {
		name    string
		systemd func(s *fakeServices)
		setUp   func(t *testing.T, c *Crew)
		// plain is the line plain status prints, which the live view shows
		// too; bar is a pattern for the bar's words.
		plain, bar string
	}{
		{"runs succeeding", func(s *fakeServices) {}, nil, "", `^tick in (0:5\d|1:00)$`},
		{"the last run failed with an exit status", func(s *fakeServices) {
			s.service = failedTickRun("exit-code", 1)
			s.journal = "crew: couldn't sync p: git fetch failed\n"
		}, nil, "tick failing: its last run failed 3m ago: couldn't sync p: git fetch failed", `^tick failing$`},
		{"the last run couldn't load a project", func(s *fakeServices) {
			s.service = failedTickRun("exit-code", 1)
			s.journal = "crew: couldn't sync p: no clone of p on this machine (crew host up makes one, or run 'crew project add' in your clone of it)\n"
		}, nil, "tick failing: its last run failed 3m ago: couldn't sync p: no clone of p on this machine (crew host up makes one, or run 'crew project add' in your clone of it)", `^tick failing$`},
		{"stopped at crew's own limit", func(s *fakeServices) {
			s.service = failedTickRun("exit-code", 1)
			s.journal = "crew: crew tick ran past its 30m limit, so crew stopped it, with 'git fetch --quiet origin'\n"
		}, nil, "tick failing: its last run failed 3m ago: crew tick ran past its 30m limit, so crew stopped it, with 'git fetch --quiet origin'", `^tick failing$`},
		{"ended by a signal", func(s *fakeServices) {
			s.service = failedTickRun("signal", 9)
		}, nil, "tick failing: its last run failed 3m ago: signal: killed", `^tick failing$`},
		{"ended by systemd's timeout", func(s *fakeServices) {
			s.service = failedTickRun("timeout", 15)
			s.journal = "crew-tick.service: start operation timed out. Terminating.\n"
		}, nil, "tick failing: its last run failed 3m ago: systemd stopped it at its time limit", `^tick failing$`},
		{"a run under way, after one that failed", func(s *fakeServices) {
			// systemd clears how the last run ended as the next starts.
			s.service = "ActiveState=activating\nResult=success\nExecMainStatus=0\nInvocationID=5e2d90\nExecMainExitTimestamp="
			s.listTimers = `[{"next":null,"unit":"crew-tick.timer"}]`
		}, nil, "", `^tick running$`},
		{"the lease here, the timer enabled but not active", func(s *fakeServices) {
			s.timer = "UnitFileState=enabled\nActiveState=inactive"
		}, nil, "tick stopped: crew-tick.timer isn't active (crew host up turns it on); its last run ended 2m ago", `^tick stopped$`},
		{"the lease here, the timer disabled", func(s *fakeServices) {
			s.timer = disabled
		}, nil, "tick stopped: crew-tick.timer isn't enabled (crew host up turns it on); its last run ended 2m ago", `^tick stopped$`},
		{"the lease here, the timer disabled after a failed run", func(s *fakeServices) {
			s.timer = disabled
			s.service = failedTickRun("exit-code", 1)
			s.journal = "crew: couldn't sync p: git fetch failed\n"
		}, nil, "tick stopped: crew-tick.timer isn't enabled (crew host up turns it on); its last run failed 3m ago: couldn't sync p: git fetch failed", `^tick stopped$`},
		{"off on purpose, after crew host down", func(s *fakeServices) {
			s.timer = disabled
			s.service = failedTickRun("exit-code", 1)
		}, func(t *testing.T, c *Crew) {
			writeFile(t, c, "", "host")
		}, "", `^tick disabled$`},
		{"off on purpose, the lease elsewhere", func(s *fakeServices) {
			s.timer = disabled
		}, func(t *testing.T, c *Crew) {
			writeFile(t, c, "laptop\n", "host")
		}, "", `^tick disabled$`},
		{"every project paused, after a failed run", func(s *fakeServices) {
			s.service = failedTickRun("exit-code", 1)
			s.journal = "crew: couldn't sync p: git fetch failed\n"
		}, func(t *testing.T, c *Crew) {
			for _, p := range []string{"p", "q"} {
				writeFile(t, c, "by: crew pause\n", "projects", p, "paused")
			}
		}, "tick failing: its last run failed 3m ago: couldn't sync p: git fetch failed", `^tick failing$`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := statusLedger(t)
			f := fakesOf(c)
			f.change(func() { tc.systemd(&f.services) })
			if tc.setUp != nil {
				tc.setUp(t, c)
			}
			plain, live, bar := tickHealth(t, c)
			t.Logf("plain status: %q\nthe live view's line: %q\nthe bar: %q", plain, live, bar)
			if plain != tc.plain || live != tc.plain {
				t.Errorf("plain status says %q and the live view %q, want %q", plain, live, tc.plain)
			}
			if !regexp.MustCompile(tc.bar).MatchString(bar) {
				t.Errorf("the bar says %q, want %s", bar, tc.bar)
			}
		})
	}
}

// When systemd doesn't answer, plain crew status stops the tick's read at its
// limit and still answers within 5 seconds, saying it couldn't read the tick.
// A read that ignores TERM is ended by the KILL in time too.
func TestPlainStatusAnswersWithin5sWhenSystemdDoesntAnswer(t *testing.T) {
	c := statusLedger(t)
	f := fakesOf(c)
	f.change(func() { f.hungPastTERM = true })
	f.hang("systemctl")

	said := watchTerminal(t)
	started := time.Now()
	err := cmdStatus(c, []string{"--plain", "--project", "p"})
	took := time.Since(started)
	out := said()
	t.Logf("crew status took %s, and said:\n%s", took.Round(time.Millisecond), out)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if took > 5*time.Second {
		t.Errorf("crew status took %s, want it within 5s", took)
	}
	for _, want := range []string{
		"crew: stopped 'systemctl --user show crew-tick.service crew-tick.timer --t…': it ran past its 4s limit\n",
		"\ncouldn't read the tick: systemctl --user show: timed out after 4s\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("crew status said\n%s\nwant it to say %q", out, want)
		}
	}
}

// What crew status says of the tick comes from the service alone: a tick run
// by hand, which systemd doesn't run, neither hides a failing service nor makes
// a working one look broken.
func TestStatusSaysHowTheServiceRunsWhateverTheHandTicksDo(t *testing.T) {
	failing := "tick failing: its last run failed 3m ago: couldn't sync p: git fetch failed"
	cases := []struct {
		name  string
		setUp func(t *testing.T, f testCrew)
		// tickFails is whether the hand tick fails; plain is what status says.
		tickFails bool
		plain     string
	}{
		{"a failing service, after a hand tick that succeeds", func(t *testing.T, f testCrew) {
			f.fakes.change(func() {
				f.fakes.services.service = failedTickRun("exit-code", 1)
				f.fakes.services.journal = "crew: couldn't sync p: git fetch failed\n"
			})
		}, false, failing},
		{"a working service, after a hand tick that fails", func(t *testing.T, f testCrew) {
			f.task(t, "status: pr-open", "pr: "+testPR)
			f.fakes.gh.PRs = []fakePR{prOpen()}
			runIn(t, f.repo, "git", "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
		}, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.workers("done", false)
			tc.setUp(t, f)
			_, err := f.tickEnded(t)
			t.Logf("the hand tick: %v", err)
			if (err != nil) != tc.tickFails {
				t.Fatalf("the hand tick = %v, want it to fail: %v", err, tc.tickFails)
			}
			plain, _, bar := tickHealth(t, f.Crew)
			t.Logf("then plain status: %q\nthe bar: %q", plain, bar)
			if plain != tc.plain {
				t.Errorf("plain status says %q, want %q", plain, tc.plain)
			}
		})
	}
}
