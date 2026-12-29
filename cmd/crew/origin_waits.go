package main

// What a task waits on outside this machine, and what of its work is only here:
// its row in crew status says both, and crew tick tells the user of either once
// it has lasted (hold_up.go).

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A lastTries is what came of the driver's last tries at what needs origin, the
// evidence repo, GitHub or CI. The driver keeps it on this machine, beside the
// task's drive.log.
type lastTries struct {
	Step stepTry   // the work of the task's step
	Push failedTry // bringing the branch level with origin, zero once a try works
}

// A stepTry is a step's work that had to wait. It holds only while AtRecord is still
// the ID of the record the task stands at (taskPlace.standsSince).
type stepTry struct {
	AtRecord, On string
	failedTry
}

// A failedTry is what a try said when it failed, and when.
type failedTry struct {
	Why string
	At  time.Time
}

func (c *Crew) lastTriesFile(t Task) string { return filepath.Join(c.runsDir(t), "last-tries.json") }

// lastTries is what t's driver last kept here, zero when it kept nothing.
func (c *Crew) lastTries(t Task) (tries lastTries, err error) {
	return tries, readKept(c.lastTriesFile(t), &tries)
}

// keepTry changes what's kept of the driver's last tries. It writes over a file it can't
// read.
func (d driver) keepTry(change func(*lastTries)) {
	tries, err := d.lastTries(d.task)
	was := tries
	change(&tries)
	if err == nil && tries == was {
		return
	}
	if err := keep(d.lastTriesFile(d.task), tries); err != nil {
		d.warn("crew status may not say what %s waits on: %v", d.task.ID(), err)
	}
}

// keepStepTry keeps what the step's work waits on outside this machine, going by the
// error it failed with: nothing, when that's a fault here. Until the work fails again,
// the last try stands. So it does when something held the driver back, or when the driver
// did something else first. Work that's done moves the task on, which ends the try (stepTry).
func (d driver) keepStepTry(err error) {
	if _, held := errors.AsType[heldBack](err); held || err == nil {
		return
	}
	var step stepTry
	if w, waits := onlyWaits(err); waits && w.outside() {
		// A call that returned during the step moved where the task stands.
		if p, err := d.current(); err == nil {
			step = stepTry{p.standsSince().ID, w.on, failedTry{w.why, time.Now()}}
		}
	}
	d.keepTry(func(tries *lastTries) { tries.Step = step })
}

// keepPushTry keeps what stopped the driver from bringing the branch level with
// origin, or that nothing did.
func (d driver) keepPushTry(err error) {
	var push failedTry
	if err != nil {
		push = failedTry{err.Error(), time.Now()}
	}
	d.keepTry(func(tries *lastTries) { tries.Push = push })
}

// readKept reads what keep wrote at path into v, which stays as it is when
// there's no file.
func readKept(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// keep writes v at path, for this machine alone.
func keep(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return replaceFile(path, b)
}

// standsSince is the record that the task has stood at its place since: the
// entry into its step, or the end of a call made there.
func (p taskPlace) standsSince() Record {
	last, _ := lastDriverRecord(p.records, func(r Record) bool { return isEntry(r) || r.CallEnded() != nil })
	return last
}

// An outsideWait is what a task's step waits on outside this machine: since when,
// and what the last try said. The zero one waits on nothing there.
type outsideWait struct {
	stepTry
	since time.Time
}

func (w outsideWait) String() string { return "waits on " + w.On + " " + sinceWhen(w.since) }

// waitsOutside is what t's step waits on outside this machine now. It's nothing while
// something else holds the step.
func (c *Crew) waitsOutside(t Task) outsideWait {
	if w, held := c.lastWait(t); held == nil {
		return w
	}
	return outsideWait{}
}

// lastWait is what t's step waited on outside this machine at its driver's last try, and
// what holds the step back from another, a pause or a usage limit say. It's nothing once
// the task has moved on, while a call runs, or when the step waits on a person.
func (c *Crew) lastWait(t Task) (w outsideWait, held error) {
	at := t.stepStatus()
	if _, rests := at.step.(worker.Resting); !at.status.InFlight() || at.step == nil || rests || at.openCall != nil {
		return outsideWait{}, nil
	}
	tries, err := c.lastTries(t)
	if err != nil || tries.Step == (stepTry{}) {
		return outsideWait{}, nil
	}
	d := driver{Crew: c, task: t}
	place, err := d.current()
	if err != nil {
		return outsideWait{}, nil
	}
	since := place.standsSince()
	p, err := c.ledgerProject(t.Project())
	if err != nil || tries.Step.AtRecord != since.ID {
		return outsideWait{}, nil
	}
	return outsideWait{tries.Step, since.At}, d.whatHolds(p, place, driverWork{kind: workStep})
}

// localWork is how many of a branch's commits origin lacks, and when the oldest
// was made.
type localWork struct {
	commits int
	oldest  time.Time
}

func (w localWork) String() string { return plural(w.commits, "commit") + " only on this machine" }

// workOnlyHere is what origin lacks of t's branch up to tip, going by origin's
// branches as last fetched. It's nothing for a spike, whose work stays off origin,
// and for a branch that origin has deleted.
func workOnlyHere(repo string, t Task, tip string) localWork {
	if t.Kind() == KindSpike {
		return localWork{}
	}
	_, there, err := tips(repo, t.Branch())
	if err != nil || deletedOnOrigin(t, there) {
		return localWork{} // an error: the branch isn't here yet, most likely
	}
	out, err := git(repo, "log", "--format=%ct", tip, "--not", "--remotes=origin", "--")
	if err != nil || out == "" {
		return localWork{}
	}
	var w localWork
	for line := range strings.Lines(out) {
		sec, _ := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
		if made := time.Unix(sec, 0); w.commits == 0 || made.Before(w.oldest) {
			w.oldest = made
		}
		w.commits++
	}
	return w
}

// sinceWhen is when something began: "since 10:12".
func sinceWhen(at time.Time) string { return "since " + clock(at) }

// clock is a time as a person needs it: "10:12", with the date when that isn't today.
func clock(at time.Time) string {
	at = at.Local()
	if at.Format(time.DateOnly) == time.Now().Format(time.DateOnly) {
		return at.Format("15:04")
	}
	return at.Format("2 Jan 15:04")
}
