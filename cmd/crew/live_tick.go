package main

// The runs of the live checks that crew starts by itself. crew tick starts one
// once Claude Code or crew has changed version, or a project was added, which
// brings a check of its own. The run is a process of its own, since it takes
// minutes. It ends itself as soon as crew may not run one here: a pause, an
// upgrade or a move to another machine neither waits for it nor has to stop it.

import (
	"context"
	"slices"
	"time"
)

// retryLiveChecks is how long crew waits, after it starts a run, before it
// starts another on the same versions.
const retryLiveChecks = time.Hour

// due is whether crew should start a run: a check waits for a verdict, and
// either no run has started on the versions installed or the last one is long
// enough ago.
func (r liveRecord) due(now checkedVersions) bool {
	waits := func(c checkRecord) bool { return !c.WaitsSince.IsZero() }
	return now.Claude != "" && slices.ContainsFunc(r.Checks, waits) &&
		(r.StartedOn != now || time.Since(r.Started) >= retryLiveChecks)
}

func (c *Crew) liveRunLock() string { return c.path(".crew-live-checks.lock") }

// tickLiveChecks starts a run of the live checks when one is due, and doesn't
// wait for it. Every run makes all of them: a check that hangs is told from a
// service that does by the others. What a run says goes in logs/live-checks.log.
func (c *Crew) tickLiveChecks() {
	if len(c.projects("")) == 0 {
		return // nothing for crew to rely on Claude Code for yet
	}
	if running, err := flocked(c.liveRunLock()); running || err != nil {
		return // the run under way records what it finds
	}
	var checks []string // by name: listing the checks runs none of them
	for _, check := range c.liveChecks() {
		checks = append(checks, check.name)
	}
	now, start := c.installedVersions(), false
	err := c.changeLiveRecord(func(r *liveRecord) {
		r.reconcile(checks, now)
		if start = r.due(now) && c.mayRunLiveChecks() == nil; start {
			r.Started, r.StartedOn = time.Now(), now
		}
	})
	// Without a record of its start, a run would start at every tick.
	if err != nil {
		warn("couldn't record a run of Claude Code's checks, so none starts; the next tick tries again: %v", err)
		return
	}
	if !start {
		return
	}
	if _, err := startDetached(c.path("logs/live-checks.log"), "doctor", "--from-tick"); err != nil {
		warn("couldn't start Claude Code's checks; crew tries again in %s: %v", plainDuration(retryLiveChecks), err)
	}
}

// mayRunLiveChecks refuses, saying why, when crew shouldn't run the live checks
// by itself: this machine doesn't run the crew, or no project's work goes on.
func (c *Crew) mayRunLiveChecks() error {
	if err := c.requireHost(); err != nil {
		return err
	}
	for _, name := range c.projects("") {
		if p, err := c.ledgerProject(name); err == nil && !p.Paused() {
			return nil
		}
	}
	return notYet("every project is paused")
}

// runLiveChecksFromTick is the run crew tick starts: checks alone, without the rest of
// crew doctor, for as long as crew may run them by itself.
func (c *Crew) runLiveChecksFromTick(checks []liveCheck) error {
	lock, err := flock(c.liveRunLock(), 0, c.tools.sleep)
	if err != nil {
		return fail("couldn't take the lock for a run of Claude Code's checks: %v", err)
	}
	defer lock.Close()
	if err := c.mayRunLiveChecks(); err != nil {
		return err
	}
	ctx, stop := context.WithCancelCause(context.Background())
	defer stop(nil)
	go c.stopOnceNotAllowed(ctx, stop)
	return c.checkAgents(ctx, checks)
}

// stopOnceNotAllowed looks every half a second whether the run may go on, and
// stops it once it may not. An upgrade may lift its pause between two looks, so a
// change of crew's version stops the run too.
func (c *Crew) stopOnceNotAllowed(ctx context.Context, stop context.CancelCauseFunc) {
	began := c.crewVersion()
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(500 * time.Millisecond):
		}
		if err := c.mayRunLiveChecks(); err != nil {
			stop(err)
		} else if now := c.crewVersion(); now != began {
			stop(fail("crew is now version %s", now))
		}
	}
}
