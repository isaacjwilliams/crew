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
