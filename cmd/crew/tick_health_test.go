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
	at := func(d time.Duration) moment { return moment{At: ago(d)} }
	on := tickTimer{on: true, next: now.Add(90 * time.Second)}
	ticking := tickTimer{on: true, ticking: true}
	// finished is a record whose last tick finished d ago, and nothing since.
	finished := func(d time.Duration) serviceTicks {
		return serviceTicks{Started: at(d + time.Minute), Ended: at(d), Finished: at(d)}
	}
	running := func(since, finishedAgo time.Duration) serviceTicks {
		ticks := finished(finishedAgo)
		ticks.Started = at(since)
		return ticks
	}
	stopped := serviceTicks{Started: at(35 * time.Minute), Ended: at(5 * time.Minute), Stopped: at(5 * time.Minute), Finished: at(40 * time.Minute)}
	awake := ago(24 * time.Hour)
	// Linux keeps no time of its last wake, only the boot and how long the
	// machine has slept since, which the record keeps at each moment.
	asleep := func(d, slept time.Duration) moment { return moment{At: ago(d), Asleep: slept} }
	stoppedAtAGate := func(d, slept time.Duration) serviceTicks {
		return serviceTicks{Started: asleep(d, slept), Ended: asleep(d, slept), Finished: asleep(10*time.Hour, 0)}
	}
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
		{name: "ticks running", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Minute), sleepCountedFrom: awake},
			bar: "tick in 1:30"},
		{name: "none for a while", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Hour), sleepCountedFrom: awake},
			plain: "tick: none finished for 2h", bar: "tick: none finished for 2h"},
		{name: "none ever", tick: tickState{timer: on, runsCrew: true, sleepCountedFrom: awake},
			plain: "tick: none finished here yet", bar: "tick: none finished here yet"},
		{name: "none yet, the service just turned on", tick: tickState{timer: on, runsCrew: true, ticks: serviceTicks{TurnedOn: at(time.Minute)}, sleepCountedFrom: awake},
			bar: "tick in 1:30"},
		{name: "none since the service was turned on again", tick: tickState{timer: on, runsCrew: true, ticks: serviceTicks{Finished: at(48 * time.Hour), TurnedOn: at(20 * time.Minute)}, sleepCountedFrom: awake},
			plain: "tick: none finished for 2d", bar: "tick: none finished for 2d"},
		{name: "one stopped at its limit", tick: tickState{timer: on, runsCrew: true, ticks: stopped, sleepCountedFrom: awake},
			plain: "tick: one ran past its 30m limit, last finished 40m ago", bar: "tick: one ran past its 30m limit, last finished 40m ago"},
		{name: "one running past its limit", tick: tickState{timer: ticking, runsCrew: true, ticks: running(40*time.Minute, 41*time.Minute), sleepCountedFrom: awake},
			plain: "tick: one is past its 30m limit, last finished 41m ago", bar: "tick: one is past its 30m limit, last finished 41m ago"},
		{name: "one running under its limit", tick: tickState{timer: ticking, runsCrew: true, ticks: running(20*time.Minute, 21*time.Minute), sleepCountedFrom: awake},
			bar: "tick running"},
		{name: "the first status after a wake from a long sleep", tick: tickState{timer: on, runsCrew: true, ticks: finished(3 * time.Hour), sleepCountedFrom: ago(time.Minute)},
			bar: "tick in 1:30"},
		{name: "one that started before a long sleep", tick: tickState{timer: ticking, runsCrew: true, ticks: running(3*time.Hour, 3*time.Hour), sleepCountedFrom: ago(time.Minute)},
			bar: "tick running"},
		{name: "on Linux, a tick that stops at a gate just after a long sleep", tick: tickState{timer: on, runsCrew: true, ticks: stoppedAtAGate(time.Minute, 9*time.Hour+55*time.Minute), sleepCountedFrom: awake, slept: 9*time.Hour + 55*time.Minute},
			bar: "tick in 1:30"},
		{name: "on Linux, ticks that stopped at a gate before a long sleep", tick: tickState{timer: on, runsCrew: true, ticks: stoppedAtAGate(8*time.Hour, 0), sleepCountedFrom: awake, slept: 7 * time.Hour},
			plain: "tick: none finished for 10h", bar: "tick: none finished for 10h"},
		{name: "on Linux, a sleep before the last tick finished", tick: tickState{timer: on, runsCrew: true, ticks: serviceTicks{Finished: asleep(time.Hour, 3*time.Hour)}, sleepCountedFrom: awake, slept: 3 * time.Hour},
			plain: "tick: none finished for 1h", bar: "tick: none finished for 1h"},
		{name: "on Linux, the first status after a reboot", tick: tickState{timer: on, runsCrew: true, ticks: serviceTicks{Finished: asleep(10*time.Hour, 5*time.Hour)}, sleepCountedFrom: ago(time.Minute)},
			bar: "tick in 1:30"},
		{name: "the timer off", tick: tickState{timer: tickTimer{}, runsCrew: true, ticks: finished(2 * time.Hour), sleepCountedFrom: awake},
			bar: "tick disabled"},
		{name: "another machine running the crew", tick: tickState{timer: on, ticks: finished(2 * time.Hour), sleepCountedFrom: awake},
			bar: "tick in 1:30"},
		{name: "a timer status can't read", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Hour), sleepCountedFrom: awake}, readErr: errors.New("systemctl: exit status 1")},
		{name: "every project paused, with no tick", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Hour), sleepCountedFrom: awake}, projects: []projectReport{paused},
			plain: "tick: none finished for 2h", bar: "tick: none finished for 2h"},
		{name: "every project paused, with ticks running", tick: tickState{timer: on, runsCrew: true, ticks: finished(2 * time.Minute), sleepCountedFrom: awake}, projects: []projectReport{paused},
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

// Status reads the machine's sleep while it reads the tick's timer, so a slow
// read of one and a hung read of the other take no longer than one read's
// limit. Each read here waits for the other to start, which it does only when
// they run together.
func TestStatusReadsTheTimerAndTheSleepTogether(t *testing.T) {
	booted := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	timerRead, sleepRead := make(chan struct{}), make(chan struct{})
	waitFor := func(read chan struct{}, what string) {
		select {
		case <-read:
		case <-time.After(5 * time.Second):
			t.Errorf("status hasn't started reading %s 5s on", what)
		}
	}
	system := tickSystem{
		timer: func() (tickTimer, error) {
			close(timerRead)
			waitFor(sleepRead, "the sleep")
			return tickTimer{on: true}, nil
		},
		sleepCountedFrom: func() time.Time {
			close(sleepRead)
			waitFor(timerRead, "the timer")
			return booted
		},
		slept: func() time.Duration { return 2 * time.Hour },
	}
	c := &Crew{Home: t.TempDir(), Host: "here"}
	got, err := c.readTick(system)
	if err != nil {
		t.Fatal(err)
	}
	if !got.timer.on || !got.sleepCountedFrom.Equal(booted) || got.slept != 2*time.Hour {
		t.Errorf("status read the timer on %v, the sleep counted from %v and %v of it, want on, %v and 2h", got.timer.on, got.sleepCountedFrom, got.slept, booted)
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
	// The tick writes its start, and lets go, while host up waits.
	started := time.Now().Truncate(time.Second)
	fakes := newFakes(t)
	fakes.onSleep = func(time.Duration) {
		b, err := json.Marshal(serviceTicks{Started: moment{At: started}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, b, 0o644); err != nil {
			t.Fatal(err)
		}
		other.Close()
	}
	tickRecord{file: file, tools: tools{fake: fakes}, slept: func() time.Duration { return 0 }}.turnedOn()

	got, err := readServiceTicks(file)
	if err != nil {
		t.Fatal(err)
	}
	if fakes.slept == 0 || !got.Started.At.Equal(started) || got.TurnedOn.At.Before(started) {
		t.Errorf("after waiting %v, the record says the tick started at %v and the service was turned on at %v, want a wait, %v and after it", fakes.slept, got.Started.At, got.TurnedOn.At, started)
	}
}

// Each moment in the record keeps how long the machine had slept by then, so
// status can leave the sleep since out of the time since.
func TestTheRecordKeepsHowLongTheMachineHadSlept(t *testing.T) {
	file := filepath.Join(t.TempDir(), ".crew-tick-service")
	before := time.Now()
	record := tickRecord{file: file, slept: func() time.Duration { return 3 * time.Hour }}
	record.started()
	got, err := readServiceTicks(file)
	if err != nil {
		t.Fatal(err)
	}
	if got.Started.At.Before(before) || got.Started.Asleep != 3*time.Hour {
		t.Errorf("the record says the tick started at %v with the machine asleep %v, want after %v and 3h", got.Started.At, got.Started.Asleep, before)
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
