package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// installTickTimer puts the tick's timer where crew install does, in a HOME of
// t's own, so status asks systemd of it.
func installTickTimer(t *testing.T) {
	t.Helper()
	ownHome(t)
	timer := unitFile(tickTimerUnit)
	if err := os.MkdirAll(filepath.Dir(timer), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(timer, nil, 0o644); err != nil {
		t.Fatal(err)
	}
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

// crew status reads the tick's health from systemd, plain and in the live
// view: from systemctl show, the journal lines of a run that failed, and
// list-timers for when the next starts. Which answers mean what is
// tickServiceOf's, tickRunOf's and whyTickFailed's to say, and what status
// says of each, health's.
func TestStatusReadsTheTicksHealthFromSystemd(t *testing.T) {
	cases := []struct {
		name    string
		systemd func(s *fakeServices)
		// plain is the line plain status prints, which the live view shows
		// too; bar is a pattern for the bar's words.
		plain, bar string
	}{
		{"runs succeeding", func(s *fakeServices) {}, "", `^tick in (0:5\d|1:00)$`},
		{"the last run failed", func(s *fakeServices) {
			s.service = failedTickRun("exit-code", 1)
			s.journal = "crew: couldn't sync p: git fetch failed\n"
		}, "tick failing: its last run failed 3m ago: couldn't sync p: git fetch failed", `^tick failing$`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := statusLedger(t)
			installTickTimer(t)
			f := fakesOf(c)
			f.change(func() { tc.systemd(&f.services) })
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
	installTickTimer(t)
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

// Where crew install didn't install the tick's units, the tick is off on
// purpose, and systemd isn't asked: a machine with no user manager, whose
// systemctl never answers, is quiet too.
func TestTheTicksUnitsArentInstalledWithoutTheTimersFile(t *testing.T) {
	c := statusLedger(t)
	f := fakesOf(c)
	f.hang("systemctl")
	calls := logCalls(t, f)

	s, err := readTickServiceWithin(t, c, time.Second)
	if err != nil || !s.uninstalled {
		t.Errorf("the read gave uninstalled %v and the error %v, want the units uninstalled and no error", s.uninstalled, err)
	}
	if ran := calls.next(t); len(ran) > 0 {
		t.Errorf("the read ran %q, want systemd left unasked", ran)
	}
}

// After a failed run, status says the tick is failing even when the journal
// never answers: how the run ended says why. The journal here ignores TERM,
// so it runs past the 4 seconds before its KILL.
func TestAFailedRunsHealthOutlivesAJournalThatNeverAnswers(t *testing.T) {
	c := statusLedger(t)
	installTickTimer(t)
	f := fakesOf(c)
	f.change(func() {
		f.hungPastTERM = true
		f.services.service = failedTickRun("exit-code", 1)
	})
	f.hang("journalctl")

	s, err := readTickServiceWithin(t, c, 6*time.Second)
	if err != nil || s.failed == nil {
		t.Fatalf("the read gave the failure %v and the error %v, want a failure and no error", s.failed, err)
	}
	if s.failed.Error() != "exit status 1" {
		t.Errorf("the read says the run failed with %q, want how it ended: exit status 1", s.failed)
	}
}

// The tick's reads share statusReadLimit, so none starts once it's spent:
// with no time left, its limit would be none at all.
func TestTheTicksReadsStartNoneOnceTheirTimeIsSpent(t *testing.T) {
	was := statusReadLimit
	statusReadLimit.after = time.Nanosecond
	t.Cleanup(func() { statusReadLimit = was })
	c := statusLedger(t)
	installTickTimer(t)
	f := fakesOf(c)
	f.hang("systemctl")
	calls := logCalls(t, f)

	_, err := readTickServiceWithin(t, c, time.Second)
	if !errors.As(err, new(timedOut)) {
		t.Errorf("the read failed with %v, want it to have timed out", err)
	}
	if ran := calls.next(t); len(ran) > 0 {
		t.Errorf("the read ran %q, want nothing started once its time was spent", ran)
	}
}

// readTickServiceWithin is c.readTickService(), which must answer within d.
func readTickServiceWithin(t *testing.T, c *Crew, d time.Duration) (s tickService, err error) {
	t.Helper()
	read := make(chan struct{})
	started := time.Now()
	go func() {
		defer close(read)
		s, err = c.readTickService()
	}()
	select {
	case <-read:
	case <-time.After(d):
		t.Fatalf("the tick's read was still running after %s", d)
	}
	t.Logf("the read took %s", time.Since(started).Round(time.Millisecond))
	return s, err
}

// crew starts, stops and reloads its services through its tools, so a test on the
// fakes that gets there fails, and never touches the machine's own.
func TestTheFakesRefuseToStartStopOrReloadAService(t *testing.T) {
	f := newTestCrew(t, "git")
	installTickTimer(t)
	// This home ships no units, so crew install drops the timer an earlier one put there.
	in := &installer{Crew: f.Crew, backups: t.TempDir(), pruned: map[string]bool{}, old: []string{"systemd\t" + unitFile(tickTimerUnit)}}
	for name, c := range map[string]struct {
		do   func()
		want []string
	}{
		"turning them on": {func() { f.tools.enableServices() }, []string{"systemctl --user enable --now crew-tick.timer crew-gardener.timer"}},
		"running a tick":  {func() { f.runTimersTick() }, []string{"systemctl --user start crew-tick.service"}},
		"installing them": {func() { in.installServices() }, []string{"systemctl --user disable --now crew-tick.timer", "systemctl --user daemon-reload"}},
	} {
		t.Run(name, func(t *testing.T) {
			f.fakes.misses = nil
			printed := watchTerminal(t)
			c.do()
			printed()
			for _, line := range c.want {
				if !slices.Contains(f.fakes.misses, fmt.Sprintf("%q", strings.Fields(line))) {
					t.Errorf("the fakes refused %q, want %s among them", f.fakes.misses, line)
				}
			}
		})
	}
	f.fakes.misses = nil // what they refused is what this test is for
}
