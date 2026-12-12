package main

// Whether the crew-tick service still ticks on this machine, for crew status.
// The service runs crew tick --service, and only such a tick keeps the record
// status reads (serviceTicks). So a tick run by hand, or for one project, never
// counts as the service's, and nor does one that bounces off the lock or exits
// early: it only counts once it has made its whole pass.

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"
)

// tickMissedAfter is how long the service may go without finishing a tick
// before crew status says so: five of the timer's 3-minute runs
// (systemd/crew-tick.timer, launchd/crew-tick.plist). A tick still running
// under its limit holds it off.
const tickMissedAfter = 15 * time.Minute

// serviceTicks is this machine's record of the service's ticks. It lives in
// the home, out of git (serviceTicksFile): it says what this machine's service
// did, which is no other machine's concern.
type serviceTicks struct {
	// Started is when the newest tick took the lock, and Ended when it ended,
	// however it did. Ended is before Started while it runs.
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended"`
	// Finished is when the last tick to make its whole pass ended.
	Finished time.Time `json:"finished"`
	// Stopped is when crew last stopped a tick at its limit (watchTick).
	Stopped time.Time `json:"stopped"`
	// TurnedOn is when crew host up last turned the service on here.
	TurnedOn time.Time `json:"turned_on"`
	// Written is when the record was last written, and Asleep how long the
	// machine had slept since it booted at that time, on Linux (wokeAfter).
	Written time.Time     `json:"written"`
	Asleep  time.Duration `json:"asleep"`
}

func (c *Crew) serviceTicksFile() string { return c.path(".crew-tick-service") }

// readServiceTicks reads the record in file. A machine whose service has never
// ticked has none, which reads as no tick ever started or finished.
func readServiceTicks(file string) (serviceTicks, error) {
	var t serviceTicks
	b, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	} else if err != nil {
		return t, err
	}
	if err := json.Unmarshal(b, &t); err != nil {
		return t, fmt.Errorf("%s: %w", file, err)
	}
	return t, nil
}

// tickRecord keeps the record for one tick: the service's, whose file it
// names, or any other, whose file is "" and which keeps nothing.
type tickRecord struct{ file string }

func (r tickRecord) started() { r.note(func(t *serviceTicks, now time.Time) { t.Started = now }) }
func (r tickRecord) ended()   { r.note(func(t *serviceTicks, now time.Time) { t.Ended = now }) }

// finished: the tick made its whole pass.
func (r tickRecord) finished() { r.note(func(t *serviceTicks, now time.Time) { t.Finished = now }) }

// turnedOn: crew host up turns the service on, so its first tick is yet to
// come.
func (r tickRecord) turnedOn() { r.note(func(t *serviceTicks, now time.Time) { t.TurnedOn = now }) }

// stopped: crew stopped the tick at its limit. It ends the tick too, since
// the tick exits at once, without running its deferred ended.
func (r tickRecord) stopped() {
	r.note(func(t *serviceTicks, now time.Time) { t.Stopped, t.Ended = now, now })
}

// note changes the record. It holds the record's lock while it does, so that
// crew host up, the tick and the tick's watch never write over each other's
// change. A record crew can't read is started afresh; one it can't write is
// said on stderr, which the service's log keeps, since status will take the
// service for dead.
func (r tickRecord) note(change func(t *serviceTicks, now time.Time)) {
	if r.file == "" {
		return
	}
	lock, err := flock(r.file+".lock", 5*time.Second, time.Sleep)
	if err != nil {
		warn("couldn't record the tick for crew status: %v", err)
		return
	}
	defer lock.Close()
	t, _ := readServiceTicks(r.file)
	t.Written = time.Now()
	_, t.Asleep = asleepSinceBoot()
	change(&t, t.Written)
	b, _ := json.Marshal(t)
	if err := replaceFile(r.file, append(b, '\n')); err != nil {
		warn("couldn't record the tick for crew status: %v", err)
	}
}

// running: a tick has taken the lock and hasn't ended yet.
func (t serviceTicks) running() bool { return t.Ended.Before(t.Started) }

// tickState is what crew status knows of crew tick on this machine.
type tickState struct {
	timer tickTimer
	// runsCrew: this machine holds the lease, so its service should tick.
	runsCrew bool
	ticks    serviceTicks
	// woke is when the machine last booted or woke from sleep, or zero when
	// the system wouldn't say. The service can't tick while it sleeps.
	woke time.Time
}

// readTick reads the tick's timer, the lease and the service's record. Only a
// failed read of the timer is an error: without the record, status takes the
// service as never having ticked, and without the wake, it goes by the record.
func (c *Crew) readTick() (tickState, error) {
	timer, err := readTickTimer()
	if err != nil {
		return tickState{}, err
	}
	ticks, _ := readServiceTicks(c.serviceTicksFile())
	return tickState{timer: timer, runsCrew: c.holder() == c.Host, ticks: ticks, woke: lastWoke(ticks)}, nil
}

// wokeAfter is when the machine woke, as far as status needs to know, from
// when it booted and how long it has slept since (asleep), on a system that
// keeps no time of its last wake. It's when it booted, unless it has slept
// since the record t was written: then it's as though it slept straight after,
// so status counts only the time it has been awake since. Under a second of
// sleep is the gap between reading the two clocks.
func wokeAfter(t serviceTicks, booted time.Time, asleep time.Duration) time.Time {
	slept := asleep - t.Asleep
	if t.Written.Before(booted) || slept < time.Second {
		return booted
	}
	return t.Written.Add(slept)
}

// trouble is what's wrong with the service's ticks at now, or "" when nothing
// is. It's always "" when the tick is off on purpose: its timer is off, or
// another machine runs the crew.
func (s tickState) trouble(now time.Time) string {
	if !s.timer.on || !s.runsCrew {
		return ""
	}
	t := s.ticks
	// awakeFor is how long the machine has been awake since at: time asleep
	// doesn't count against the service.
	awakeFor := func(at time.Time) time.Duration {
		if s.woke.After(at) {
			at = s.woke
		}
		return now.Sub(at)
	}
	// The wait for the next tick to finish starts when the last one did, or
	// when the service was turned on, if that's later.
	waitingSince := t.Finished
	if t.TurnedOn.After(waitingSince) {
		waitingSince = t.TurnedOn
	}
	last := "none finished here yet"
	if !t.Finished.IsZero() {
		last = "last finished " + ago(now.Sub(t.Finished))
	}
	switch {
	case t.Stopped.After(t.Finished):
		return fmt.Sprintf("tick: one ran past its %s limit, %s", tickLimit, last)
	case t.running() && awakeFor(t.Started) > tickLimit.after:
		return fmt.Sprintf("tick: one is past its %s limit, %s", tickLimit, last)
	case t.running(): // under its limit
		return ""
	case awakeFor(waitingSince) <= tickMissedAfter:
		return ""
	case t.Finished.IsZero():
		return "tick: none finished here yet"
	}
	return "tick: none finished for " + roughly(now.Sub(t.Finished))
}
