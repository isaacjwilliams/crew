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
	Started moment `json:"started"`
	Ended   moment `json:"ended"`
	// Finished is when the last tick to make its whole pass ended.
	Finished moment `json:"finished"`
	// Stopped is when crew last stopped a tick at its limit (watchTick).
	Stopped moment `json:"stopped"`
	// TurnedOn is when crew host up last turned the service on here.
	TurnedOn moment `json:"turned_on"`
}

// moment is a time in the record, with how long the machine had slept by then
// (tickSystem.slept). Status leaves the sleep since a moment out of the time
// since it (tickState.awakeFor).
type moment struct {
	At     time.Time     `json:"at"`
	Asleep time.Duration `json:"asleep"`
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

// tickRecord keeps the record for one tick: the service's (c.tickRecord), or
// any other, whose file is "" and which keeps nothing.
type tickRecord struct {
	file string
	// tools waits for another writer to let go of the record (note).
	tools tools
	// slept reads how long the machine has slept, for each moment
	// (tickSystem.slept).
	slept func() time.Duration
}

// tickRecord keeps the record of the service's ticks.
func (c *Crew) tickRecord() tickRecord {
	return tickRecord{file: c.serviceTicksFile(), tools: c.tools, slept: thisSystem.slept}
}

func (r tickRecord) started() { r.note(func(t *serviceTicks, now moment) { t.Started = now }) }
func (r tickRecord) ended()   { r.note(func(t *serviceTicks, now moment) { t.Ended = now }) }

// finished: the tick made its whole pass.
func (r tickRecord) finished() { r.note(func(t *serviceTicks, now moment) { t.Finished = now }) }

// turnedOn: crew host up turns the service on, so its first tick is yet to
// come.
func (r tickRecord) turnedOn() { r.note(func(t *serviceTicks, now moment) { t.TurnedOn = now }) }

// stopped: crew stopped the tick at its limit. It ends the tick too, since
// the tick exits at once, without running its deferred ended.
func (r tickRecord) stopped() {
	r.note(func(t *serviceTicks, now moment) { t.Stopped, t.Ended = now, now })
}

// note changes the record. It holds the record's lock while it does, so that
// crew host up, the tick and the tick's watch never write over each other's
// change. A record crew can't read is started afresh; one it can't write is
// said on stderr, which the service's log keeps, since status will take the
// service for dead.
func (r tickRecord) note(change func(t *serviceTicks, now moment)) {
	if r.file == "" {
		return
	}
	lock, err := flock(r.file+".lock", 5*time.Second, r.tools.sleep)
	if err != nil {
		warn("couldn't record the tick for crew status: %v", err)
		return
	}
	defer lock.Close()
	t, _ := readServiceTicks(r.file)
	change(&t, moment{At: time.Now(), Asleep: r.slept()})
	b, _ := json.Marshal(t)
	if err := replaceFile(r.file, append(b, '\n')); err != nil {
		warn("couldn't record the tick for crew status: %v", err)
	}
}

// running: a tick has taken the lock and hasn't ended yet.
func (t serviceTicks) running() bool { return t.Ended.At.Before(t.Started.At) }

// tickState is what crew status knows of crew tick on this machine.
type tickState struct {
	timer tickTimer
	// runsCrew: this machine holds the lease, so its service should tick.
	runsCrew bool
	ticks    serviceTicks
	// sleepCountedFrom and slept are what the system said of the machine's
	// sleep (tickSystem). The service can't tick while it sleeps.
	sleepCountedFrom time.Time
	slept            time.Duration
}

// tickSystem is what this machine's system says of the tick: the service's
// timer, and the machine's sleep. Each system has its own (thisSystem), and a
// test makes its own.
type tickSystem struct {
	timer func() (tickTimer, error)
	// sleepCountedFrom is when the system started counting the machine's sleep,
	// or zero when it won't say, and slept how long the machine has slept since.
	sleepCountedFrom func() time.Time
	slept            func() time.Duration
}

// readTick reads the tick's timer, the lease and the service's record. Only a
// failed read of the timer is an error: without the record, status takes the
// service as never having ticked, and without the sleep, it goes by the
// record. It reads the sleep while it reads the timer, so the two take no
// longer than one read.
func (c *Crew) readTick(system tickSystem) (tickState, error) {
	counted := make(chan time.Time, 1)
	go func() { counted <- system.sleepCountedFrom() }()
	timer, err := system.timer()
	if err != nil {
		return tickState{}, err
	}
	ticks, _ := readServiceTicks(c.serviceTicksFile())
	return tickState{timer: timer, runsCrew: c.holder() == c.Host, ticks: ticks, sleepCountedFrom: <-counted, slept: system.slept()}, nil
}

// trouble is what's wrong with the service's ticks at now, or "" when nothing
// is. It's always "" when the tick is off on purpose: its timer is off, or
// another machine runs the crew.
func (s tickState) trouble(now time.Time) string {
	if !s.timer.on || !s.runsCrew {
		return ""
	}
	t := s.ticks
	// The wait for the next tick to finish starts when the last one did, or
	// when the service was turned on, if that's later.
	waitingSince := t.Finished
	if t.TurnedOn.At.After(waitingSince.At) {
		waitingSince = t.TurnedOn
	}
	last := "none finished here yet"
	if !t.Finished.At.IsZero() {
		last = "last finished " + ago(now.Sub(t.Finished.At))
	}
	switch {
	case t.Stopped.At.After(t.Finished.At):
		return fmt.Sprintf("tick: one ran past its %s limit, %s", tickLimit, last)
	case t.running() && s.awakeFor(t.Started, now) > tickLimit.after:
		return fmt.Sprintf("tick: one is past its %s limit, %s", tickLimit, last)
	case t.running(): // under its limit
		return ""
	case s.awakeFor(waitingSince, now) <= tickMissedAfter:
		return ""
	case t.Finished.At.IsZero():
		return "tick: none finished here yet"
	}
	return "tick: none finished for " + roughly(now.Sub(t.Finished.At))
}

// awakeFor is how long the machine has been awake from m to now: time asleep
// doesn't count against the service. A moment from before the system started
// counting the sleep counts from then, when the machine had slept none of it.
func (s tickState) awakeFor(m moment, now time.Time) time.Duration {
	if m.At.Before(s.sleepCountedFrom) {
		m = moment{At: s.sleepCountedFrom}
	}
	return now.Sub(m.At) - (s.slept - m.Asleep)
}
