package main

// What the live checks last found on this machine. Each machine has its own
// Claude Code, so it's kept with what's this machine's own and not in the
// ledger. A run records it as it ends (checkAgents), crew tick when it starts one
// (tickLiveChecks), and crew status shows it.

import (
	"os"
	"path/filepath"
	"slices"
	"time"
)

// checkedVersions are the versions the live checks depend on: Claude Code's,
// which they check, and crew's, whose upgrades can add a check or change one.
// Claude Code's is empty when it isn't installed or doesn't say.
type checkedVersions struct{ Claude, Crew string }

// installedVersions are the versions of Claude Code and crew installed now.
func (c *Crew) installedVersions() checkedVersions {
	claude, _ := c.tools.version("claude")
	return checkedVersions{Claude: claude, Crew: c.crewVersion()}
}

// A liveRecord is what live-checks.json holds. tests/crew-e2e.sh writes one by
// hand, with these names.
type liveRecord struct {
	// Passed is what the checks last all passed with in one run, zero when they
	// never have.
	Passed checkedVersions
	// Started is when crew tick last started a run, and StartedOn the versions
	// installed then.
	Started   time.Time
	StartedOn checkedVersions
	Checks    []checkRecord // in the order crew doctor prints them
}

// A checkRecord is what the runs found of one check.
type checkRecord struct {
	Name string
	// JudgedOn is what the check last passed or failed with, and Failed why it
	// failed, empty when it passed. A run that couldn't judge the check leaves
	// both, so a failure stands until the check passes.
	JudgedOn checkedVersions
	Failed   string
	// WaitsSince is when crew found that nothing had judged the check on the
	// versions installed, and is zero once something has. Unjudged is why the
	// last run couldn't, empty when none has ended since.
	WaitsSince time.Time
	Unjudged   string
}

// expect makes the record hold checks, by their names, and those only. One that
// nothing has judged on the versions installed now waits from now, unless it
// waits already.
func (r *liveRecord) expect(checks []string, now checkedVersions) {
	was := r.Checks
	r.Checks = nil
	for _, name := range checks {
		check := checkRecord{Name: name}
		if i := slices.IndexFunc(was, func(c checkRecord) bool { return c.Name == name }); i >= 0 {
			check = was[i]
		}
		if now.Claude != "" && check.JudgedOn == now {
			check.WaitsSince, check.Unjudged = time.Time{}, ""
		} else if check.WaitsSince.IsZero() {
			check.WaitsSince = time.Now()
		}
		r.Checks = append(r.Checks, check)
	}
}

// take records what a run found on the versions installed as it started.
func (r *liveRecord) take(results []liveResult, on checkedVersions) {
	var names []string
	passed := true
	for _, result := range results {
		names = append(names, result.name)
		passed = passed && result.failed == "" && result.unjudged == ""
	}
	r.expect(names, on)
	for i, result := range results {
		check := &r.Checks[i]
		if check.Unjudged = result.unjudged; check.Unjudged == "" {
			check.JudgedOn, check.Failed, check.WaitsSince = on, result.failed, time.Time{}
		}
	}
	if passed && on.Claude != "" {
		r.Passed = on
	}
}

// failed are the checks whose last verdict was a failure.
func (r liveRecord) failed() []checkRecord {
	return slices.DeleteFunc(slices.Clone(r.Checks), func(c checkRecord) bool { return c.Failed == "" })
}

// waitedADay are the checks that nothing has judged for a day, on the versions
// installed.
func (r liveRecord) waitedADay() []checkRecord {
	return slices.DeleteFunc(slices.Clone(r.Checks), func(c checkRecord) bool {
		return c.WaitsSince.IsZero() || time.Since(c.WaitsSince) < 24*time.Hour
	})
}

func liveRecordFile() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(machineState(home), "live-checks.json")
}

// readLiveRecord is the record. It's empty when there's none, or none crew can
// read: the next tick then starts a run, as on a new machine.
func readLiveRecord() liveRecord {
	var r liveRecord
	if err := readKept(liveRecordFile(), &r); err != nil {
		return liveRecord{}
	}
	return r
}

// changeLiveRecord changes the record, one crew command at a time.
func (c *Crew) changeLiveRecord(change func(*liveRecord)) error {
	lock, err := flock(c.path(".crew-live-record.lock"), 10*time.Second, c.tools.sleep)
	if err != nil {
		return err
	}
	defer lock.Close()
	r := readLiveRecord()
	change(&r)
	return keep(liveRecordFile(), r)
}
