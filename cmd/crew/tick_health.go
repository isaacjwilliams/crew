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
	"sync"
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

// tickRecording keeps the tick's end and its watch's stop from writing the
// record at once.
var tickRecording sync.Mutex

func (r tickRecord) started() { r.note(func(t *serviceTicks, now time.Time) { t.Started = now }) }
func (r tickRecord) ended()   { r.note(func(t *serviceTicks, now time.Time) { t.Ended = now }) }

// finished: the tick made its whole pass.
func (r tickRecord) finished() { r.note(func(t *serviceTicks, now time.Time) { t.Finished = now }) }

// turnedOn: crew host up turns the service on, so its first tick is yet to
// come.
func (r tickRecord) turnedOn() { r.note(func(t *serviceTicks, now time.Time) { t.TurnedOn = now }) }

// stopped: crew stopped the tick at its limit, which ends it.
func (r tickRecord) stopped() {
	r.note(func(t *serviceTicks, now time.Time) { t.Stopped, t.Ended = now, now })
}

// note changes the record. A record crew can't read is started afresh; one it
// can't write is said on stderr, which the service's log keeps, since status
// will take the service for dead.
func (r tickRecord) note(change func(t *serviceTicks, now time.Time)) {
	if r.file == "" {
		return
	}
	tickRecording.Lock()
	defer tickRecording.Unlock()
	t, _ := readServiceTicks(r.file)
	change(&t, time.Now())
	b, _ := json.Marshal(t)
	if err := replaceFile(r.file, append(b, '\n')); err != nil {
		warn("couldn't record the tick for crew status: %v", err)
	}
}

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
	return tickState{timer: timer, runsCrew: c.holder() == c.Host, ticks: ticks, woke: lastWoke()}, nil
}

// trouble is what's wrong with the service's ticks at now, with when its last
// tick finished, or "" when nothing is. That's always so when the tick is off
// on purpose: its timer is off, or another machine runs the crew. Time asleep
// doesn't count: each wait is measured from the later of its start and the
// last wake. The wait for a tick to finish starts at the last one that did, or
// when the service was turned on, if that's later.
func (s tickState) trouble(now time.Time) string {
	if !s.timer.on || !s.runsCrew {
		return ""
	}
	t := s.ticks
	awakeSince := func(at time.Time) time.Duration {
		if s.woke.After(at) {
			at = s.woke
		}
		return now.Sub(at)
	}
	last := "none finished here yet"
	if !t.Finished.IsZero() {
		last = "last finished " + ago(now.Sub(t.Finished))
	}
	running := t.Ended.Before(t.Started)
	waiting := t.Finished
	if t.TurnedOn.After(waiting) {
		waiting = t.TurnedOn
	}
	switch {
	case t.Stopped.After(t.Finished):
		return fmt.Sprintf("tick: one ran past its %s limit, %s", tickLimit, last)
	case running && awakeSince(t.Started) > tickLimit.after:
		return fmt.Sprintf("tick: one is past its %s limit, %s", tickLimit, last)
	case running, awakeSince(waiting) <= tickMissedAfter:
		return ""
	case t.Finished.IsZero():
		return "tick: " + last
	}
	return "tick: none finished for " + roughly(now.Sub(t.Finished))
}
