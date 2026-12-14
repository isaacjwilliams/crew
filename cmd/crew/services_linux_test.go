package main

import (
	"fmt"
	"os"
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

// installTickTimer puts the tick's timer where crew install does, in the
// test's HOME, so status asks systemd of it.
func installTickTimer(t *testing.T) {
	t.Helper()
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
// purpose, so status says nothing of it, and doesn't ask systemd: a machine
// with no user manager, whose systemctl never answers, is quiet too.
func TestStatusSaysNothingOfATickWhoseUnitsArentInstalled(t *testing.T) {
	c := statusLedger(t)
	fakesOf(c).hang("systemctl")
	plain, live, bar := tickHealth(t, c)
	if plain != "" || live != "" || bar != "tick disabled" {
		t.Errorf("plain status says %q, the live view %q and the bar %q; want nothing, and the bar to say tick disabled", plain, live, bar)
	}
}

// The tick's reads share statusReadLimit, so once one has spent it, the next
// isn't started: with no time left, its limit would be none at all. Here the
// journal of a failed run never answers, and ignores TERM, so it runs past the
// 4 seconds before its KILL; list-timers, which would never answer either, is
// left unread.
func TestTheTicksReadsStartNoneOnceTheirTimeIsSpent(t *testing.T) {
	c := statusLedger(t)
	installTickTimer(t)
	f := fakesOf(c)
	f.change(func() {
		f.hungPastTERM = true
		f.services.service = failedTickRun("exit-code", 1)
	})
	f.hang("journalctl")
	f.hang("systemctl", "--user", "list-timers")

	var err error
	read := make(chan struct{})
	started := time.Now()
	go func() {
		defer close(read)
		_, err = c.readTickService()
	}()
	select {
	case <-read:
	case <-time.After(6 * time.Second):
		t.Fatalf("the tick's read was still running after 6s, want it done within 5s")
	}
	t.Logf("the read took %s", time.Since(started).Round(time.Millisecond))
	if want := "systemctl --user list-timers: timed out after 4s"; err == nil || err.Error() != want {
		t.Errorf("the read failed with %v, want %q", err, want)
	}
}
