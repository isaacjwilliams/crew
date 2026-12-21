package main

// crew doctor --with-agents: what crew relies on its agent for, checked on the
// installed Claude Code with real calls on Haiku.

import (
	"context"
	"errors"
	"fmt"
	"time"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// liveChecksLimit is how long the live checks have, all running at once. The
// slowest waits half a minute on commands it has Claude Code run.
const liveChecksLimit = 90 * time.Second

// liveChecksDone is the time doctor says they're done within: their limit, and
// the moments it takes to end the calls of those that reach it.
const liveChecksDone = "2 minutes"

// A liveCheck is one promise doctor checks with calls of its own, which work in
// dir. It ends every call it starts, and fails once ctx is done.
type liveCheck struct {
	name string
	run  func(ctx context.Context, dir string) error
}

// liveChecks are Claude Code's checks, with calls that end with crew.
func (c *Crew) liveChecks() []liveCheck {
	// A check ends its own calls when its time is up, so nothing else needs to.
	runner := c.claudeRunner(context.Background(), limit{endsWithCrew: true})
	var checks []liveCheck
	for _, check := range claudecode.Checks() {
		checks = append(checks, liveCheck{check.Name, func(ctx context.Context, dir string) error {
			return check.Run(ctx, check.Implementation(runner, dir), dir)
		}})
	}
	return checks
}

// checkAgents runs checks, the live checks of the installed Claude Code, and
// fails when any does.
func (c *Crew) checkAgents(checks []liveCheck) error {
	fmt.Printf("Claude Code, in calls on Haiku (done within %s)\n", liveChecksDone)
	d := &doctor{ok: true}
	d.runLive(checks, liveChecksLimit)
	if !d.ok {
		fmt.Println("Some of Claude Code's checks failed.")
		return exitQuietly(1)
	}
	fmt.Println("Claude Code's checks passed.")
	return nil
}

// runLive runs checks all at once, for as long as within, and prints a line for
// each, in order.
func (d *doctor) runLive(checks []liveCheck, within time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	results := make([]chan error, len(checks))
	for i, check := range checks {
		results[i] = make(chan error, 1)
		go func() { results[i] <- check.inScratchRepo(ctx) }()
	}
	for i, check := range checks {
		err := <-results[i]
		hint := ""
		if errors.Is(err, context.DeadlineExceeded) {
			hint = fmt.Sprintf("timed out after %s", within)
		} else if err != nil {
			hint = cutWithEllipsis(oneLine(err.Error()), 300)
		}
		d.check(check.name, err == nil, hint)
	}
}

// inScratchRepo runs the check in a git repo of its own, as crew's agents work
// in one, and removes it.
func (l liveCheck) inScratchRepo(ctx context.Context) error {
	dir, remove, err := calls.scratchDir()
	if err != nil {
		return err
	}
	defer remove()
	if _, err := git(dir, "init", "-q"); err != nil {
		return fmt.Errorf("couldn't make its scratch repo: %w", err)
	}
	return l.run(ctx, dir)
}
