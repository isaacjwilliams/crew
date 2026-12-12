package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// What plain crew status and the live view's bar say of the service's ticks.
// The plain text says something only when they're in trouble, on its first
// line; the bar says it in place of the timer's words.
func TestStatusSaysWhenTheServiceStopsTicking(t *testing.T) {
	now := time.Now()
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	on := tickTimer{on: true, next: now.Add(90 * time.Second)}
	ticking := tickTimer{on: true, ticking: true}
	// finished is a record whose last tick finished d ago, and nothing since.
	finished := func(d time.Duration) serviceTicks {
		return serviceTicks{Started: ago(d + time.Minute), Ended: ago(d), Finished: ago(d)}
	}
	running := func(since, finishedAgo time.Duration) serviceTicks {
		ticks := finished(finishedAgo)
		ticks.Started = ago(since)
		return ticks
	}
	stopped := serviceTicks{Started: ago(35 * time.Minute), Ended: ago(5 * time.Minute), Stopped: ago(5 * time.Minute), Finished: ago(40 * time.Minute)}
	awake := ago(24 * time.Hour)
	p := projectReport{Name: "p", InScope: true}
	paused := p
	paused.Paused = true

	cases := []struct {
		name     string
		tick     tickState
		readErr  error
		projects []projectReport
		plain    string // the plain text's first line, when it's about the tick
		bar      string
	}{
		{name: "ticks running", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Minute), woke: awake},
			bar: "tick in 1:30"},
		{name: "none for a while", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Hour), woke: awake},
			plain: "tick: none finished for 2h", bar: "tick: none finished for 2h"},
		{name: "none ever", tick: tickState{timer: on, runsCrew: true, woke: awake},
			plain: "tick: none finished here yet", bar: "tick: none finished here yet"},
		{name: "none yet, the service just turned on", tick: tickState{timer: on, runsCrew: true, ticks: serviceTicks{TurnedOn: ago(time.Minute)}, woke: awake},
			bar: "tick in 1:30"},
		{name: "none since the service was turned on again", tick: tickState{timer: on, runsCrew: true, ticks: serviceTicks{Finished: ago(48 * time.Hour), TurnedOn: ago(20 * time.Minute)}, woke: awake},
			plain: "tick: none finished for 2d", bar: "tick: none finished for 2d"},
		{name: "one stopped at its limit", tick: tickState{timer: on, runsCrew: true, ticks: stopped, woke: awake},
			plain: "tick: one ran past its 30m limit, last finished 40m ago", bar: "tick: one ran past its 30m limit, last finished 40m ago"},
		{name: "one running past its limit", tick: tickState{timer: ticking, runsCrew: true, ticks: running(40*time.Minute, 41*time.Minute), woke: awake},
			plain: "tick: one is past its 30m limit, last finished 41m ago", bar: "tick: one is past its 30m limit, last finished 41m ago"},
		{name: "one running under its limit", tick: tickState{timer: ticking, runsCrew: true, ticks: running(20*time.Minute, 21*time.Minute), woke: awake},
			bar: "tick running"},
		{name: "the first status after a wake from a long sleep", tick: tickState{timer: on, runsCrew: true, ticks: finished(3 * time.Hour), woke: ago(time.Minute)},
			bar: "tick in 1:30"},
		{name: "one that started before a long sleep", tick: tickState{timer: ticking, runsCrew: true, ticks: running(3*time.Hour, 3*time.Hour), woke: ago(time.Minute)},
			bar: "tick running"},
		{name: "the timer off", tick: tickState{timer: tickTimer{}, runsCrew: true, ticks: finished(2 * time.Hour), woke: awake},
			bar: "tick disabled"},
		{name: "another machine running the crew", tick: tickState{timer: on, ticks: finished(2 * time.Hour), woke: awake},
			bar: "tick in 1:30"},
		{name: "a timer status can't read", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Hour), woke: awake}, readErr: errors.New("systemctl: exit status 1")},
		{name: "every project paused, with no tick", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Hour), woke: awake}, projects: []projectReport{paused},
			plain: "tick: none finished for 2h", bar: "tick: none finished for 2h"},
		{name: "every project paused, with ticks running", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Minute), woke: awake}, projects: []projectReport{paused},
			bar: "tick paused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projects := tc.projects
			if projects == nil {
				projects = []projectReport{p}
			}
			feed := tickStateFeed(statusReport{Projects: projects}, func() (tickState, error) { return tc.tick, tc.readErr })

			var plain strings.Builder
			printStatus(&plain, feed)
			first, _, _ := strings.Cut(plain.String(), "\n")
			if strings.HasPrefix(first, "tick") != (tc.plain != "") || (tc.plain != "" && first != tc.plain) {
				t.Errorf("plain status begins %q, want %q", first, tc.plain)
			}

			m := newLiveStatus(feed)
			m.now = func() time.Time { return now }
			settle(m, m.Init())
			if got := m.tickWords(); got != tc.bar {
				t.Errorf("the bar says %q, want %q", got, tc.bar)
			}
		})
	}
}

// The service may miss a few of its timer's runs before status says it's
// stopped: a tick may run long, and the timer starts the next after it.
func TestTheTickIsMissedOnlyAfterSeveralOfItsRuns(t *testing.T) {
	timer := readUnit(t, "../../systemd/crew-tick.timer")["OnUnitActiveSec"]
	every, err := time.ParseDuration(strings.TrimSuffix(timer, "in"))
	if err != nil {
		t.Fatalf("crew-tick.timer's OnUnitActiveSec=%s: %v", timer, err)
	}
	b, err := os.ReadFile("../../launchd/crew-tick.plist")
	if err != nil {
		t.Fatal(err)
	}
	job, err := readPlist(b)
	if err != nil {
		t.Fatal(err)
	}
	seconds, _ := job["StartInterval"].(int)
	for what, d := range map[string]time.Duration{"crew-tick.timer's": every, "crew-tick.plist's": time.Duration(seconds) * time.Second} {
		if d <= 0 || tickMissedAfter < 4*d {
			t.Errorf("tickMissedAfter is %v, want at least 4 of %s %v runs", tickMissedAfter, what, d)
		}
	}
}

// The record's writers are separate processes: crew host up, and the tick
// with its watch. One that finds another writing waits for it, and then
// changes the record as that one left it.
func TestTheRecordsWritersTakeTurns(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".crew-tick-service")
	other, err := flock(file+".lock", 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		tickRecord{file}.turnedOn()
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("crew host up changed the record while a tick held its lock")
	case <-time.After(300 * time.Millisecond):
	}
	started := time.Now().Truncate(time.Second)
	b, err := json.Marshal(serviceTicks{Started: started})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, b, 0o644); err != nil {
		t.Fatal(err)
	}
	other.Close()
	<-done

	got, err := readServiceTicks(file)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Started.Equal(started) || got.TurnedOn.Before(started) {
		t.Errorf("the record says the tick started at %v and the service was turned on at %v, want %v and after it", got.Started, got.TurnedOn, started)
	}
}

func TestLatestUnitTimestamp(t *testing.T) {
	// systemctl show --timestamp=unix for sleep.target, which never ran, then
	// sysinit.target.
	out := "ActiveEnterTimestamp=\nInactiveEnterTimestamp=\n\nActiveEnterTimestamp=@1796784693\nInactiveEnterTimestamp=@1796784691\n"
	if got, want := latestUnitTimestamp([]byte(out)), time.Unix(1796784693, 0); !got.Equal(want) {
		t.Errorf("latestUnitTimestamp = %v, want %v", got, want)
	}
	if got := latestUnitTimestamp(nil); !got.IsZero() {
		t.Errorf("latestUnitTimestamp of nothing = %v, want zero", got)
	}
}

func TestLatestKernTime(t *testing.T) {
	// sysctl -n kern.boottime kern.waketime.
	out := "{ sec = 1796784693, usec = 52001 } Mon Dec  7 09:31:33 2026\n{ sec = 1797100000, usec = 250000 } Fri Dec 11 01:06:40 2026\n"
	if got, want := latestKernTime([]byte(out)), time.Unix(1797100000, 250000*1000); !got.Equal(want) {
		t.Errorf("latestKernTime = %v, want %v", got, want)
	}
	if got := latestKernTime([]byte("sysctl: unknown oid 'kern.waketime'\n")); !got.IsZero() {
		t.Errorf("latestKernTime of an error = %v, want zero", got)
	}
}
