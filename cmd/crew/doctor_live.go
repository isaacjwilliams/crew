package main

// The live checks: what crew relies on its agent for, checked on the installed
// Claude Code with real calls on Haiku. crew doctor --with-agents runs them at
// once, and crew tick starts a run after either version changes, or a project is
// added (live_tick.go).
// Plain crew doctor makes no call: it reminds you to run them until they've all
// passed with the versions of Claude Code and crew installed now.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"iter"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// liveChecksLimit is how long the live checks have, all running at once: about
// three times as long as a run is expected to take, so that only a check that
// hangs reaches it.
const liveChecksLimit = 90 * time.Second

// liveChecksWithin is the time doctor says they're done within: their limit
// twice, since a check that hangs is tried again, with room each time for the
// calls that reach it to end (each has stopGrace once it's stopped), rounded up.
const liveChecksWithin = "4 minutes"

// A liveCheck is one promise doctor checks with calls of its own, which work in
// dir. It ends every call it starts, and fails once ctx is done. When it can't be
// judged, for want of Claude Code's service, it fails with that (isOutage).
type liveCheck struct {
	name string
	// run's serviceWorked is whether one of the check's calls used a tool or ended
	// its turn well. It only decides, when a check hangs, whether that check or the
	// service is to blame (runLive).
	run func(ctx context.Context, dir string) (serviceWorked bool, err error)
}

// liveChecks are Claude Code's checks, then one for each project cloned here,
// of what its workers load (loadsCheck). Their calls end with crew. A17's calls
// are the exception: a process of the check's own starts each, and the call
// must outlive it (starterCommand).
func (c *Crew) liveChecks() []liveCheck {
	// A check ends its own calls when its time is up, so nothing else needs to.
	// They end with crew too, so a Ctrl-C leaves none running.
	runner := c.claudeRunner(context.Background(), limit{endsWithCrew: true})
	run := func(ctx context.Context, check claudecode.Check, dir string) (bool, error) {
		// Once ctx is done, a call that hasn't started yet doesn't.
		impl := check.Implementation(func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
			if err := ctx.Err(); err != nil {
				return nil, nil, err
			}
			return runner(cmd, g)
		}, dir)
		impl.StarterCommand = func() (*exec.Cmd, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return starterCommand(check.Obligation, dir)
		}
		var service serviceWatch
		newAgent := impl.New
		impl.New = func() agent.Agent { return serviceWatched{newAgent(), &service} }
		return service.judge(check.Run(ctx, impl, dir))
	}
	var checks []liveCheck
	for _, check := range claudecode.Checks() {
		checks = append(checks, liveCheck{check.Name, func(ctx context.Context, dir string) (bool, error) {
			return run(ctx, check, dir)
		}})
	}
	for _, name := range c.projects("") {
		p, err := c.loadProject(name)
		if err != nil { // no worker can start for it here, and checkSetup says why
			continue
		}
		checks = append(checks, liveCheck{name + ": a worker's call loads nothing of yours that crew turns off", func(ctx context.Context, dir string) (bool, error) {
			check, err := c.loadsCheck(p)
			if err != nil {
				return false, err
			}
			return run(ctx, check, dir)
		}})
	}
	return checks
}

// loadsCheck checks a call with the settings p's workers start with, except:
//   - hooks are off, since they act outside the check's scratch directory;
//   - auto memory is off, so that no memory folder is made for that directory;
//   - the project's MCP servers aren't passed, so that none of them starts.
func (c *Crew) loadsCheck(p *Project) (claudecode.Check, error) {
	launch, err := c.workerSettings(p)
	if err != nil {
		return claudecode.Check{}, err
	}
	parsed, err := parseJSON([]byte(launch.loaded))
	if err != nil {
		return claudecode.Check{}, err
	}
	settings := parsed.(*object)
	settings.set("disableAllHooks", true)
	settings.set("autoMemoryEnabled", false)
	options := claudecode.Options{Settings: encodeJSON(settings, false), Unsaved: true}
	return claudecode.LoadsOnlyWhatsKept(options, readYourSetup().skills, workerKeeps{c.keepLoaded(p), settings}), nil
}

// starterCommand is the command for the process that starts a call for the
// check of obligation in dir: crew, run again there as crew doctor --starter
// <obligation> (serveStarter).
func starterCommand(obligation, dir string) (*exec.Cmd, error) {
	crew, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(crew, "doctor", "--starter", obligation)
	cmd.Dir = dir
	return cmd, nil
}

// serveStarter is starterCommand's process: it starts the call as the check of
// obligation does in this process's directory, through crew's own runner, with
// no limit and not ending with crew (startInGroup), so the call outlives this
// process. A Ctrl-C to doctor ends this process too, which
// leaves A17's call running until Claude Code's timeout for its command ends it.
func (c *Crew) serveStarter(obligation string) error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for _, check := range claudecode.Checks() {
		if check.Obligation == obligation {
			runner := c.claudeRunner(context.Background(), limit{})
			return agent.ServeStarter(check.Implementation(runner, dir).New())
		}
	}
	return fail("Claude Code has no check %s", obligation)
}

// A serviceWatch is what the calls of one check showed of Claude Code's service.
// The check can't be judged when they last showed an outage, and it failed or
// never saw the service work.
type serviceWatch struct {
	mu     sync.Mutex
	worked bool  // liveCheck.run's serviceWorked
	outage error // the outage the calls last showed; nil once they show none
}

// A serviceWatched is an agent whose events the check's serviceWatch sees too. It
// sees only what the check reads, so a check has to go on reading its call's
// output whatever it waits for, or an outage shows as the check's own failure.
type serviceWatched struct {
	agent.Agent
	service *serviceWatch
}

func (a serviceWatched) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	events, next, err := a.Agent.Read(spec, offset)
	a.service.note(events)
	return events, next, err
}

func (w *serviceWatch) note(events []agent.Event) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, e := range events {
		switch e := e.(type) {
		case agent.Retrying:
			w.outage = agent.NoService{Why: "it was still trying to reach its service"}
		case agent.Said:
			w.outage = nil // but no proof that it works: Claude Code words an outage as the agent's
		case agent.ToolCall:
			w.worked, w.outage = true, nil
		case agent.TurnEnded:
			switch err := e.Return.Err; {
			case isOutage(err):
				w.outage = err
			case errors.Is(err, agent.ErrInterrupted), errors.Is(err, agent.ErrCannotResume):
				// Claude Code ends these turns with no word from its service.
			default:
				w.outage = nil
				w.worked = w.worked || err == nil
			}
		}
	}
}

// judge is how the check ends, given what it failed with, or nil: with the outage
// instead, when that's why it can't be judged. So a check that ran out of time in
// an outage doesn't count as hung, and isn't tried again (runLive).
func (w *serviceWatch) judge(err error) (serviceWorked bool, _ error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.outage != nil && (err != nil || !w.worked) {
		err = w.outage
	}
	return w.worked, err
}

// isOutage: err is that Claude Code couldn't use its service, as when it's
// offline, signed out or at a usage limit.
func isOutage(err error) bool {
	_, limited := errors.AsType[agent.UsageLimit](err)
	_, noService := errors.AsType[agent.NoService](err)
	return limited || noService
}

// checkAgents runs checks, the live checks of the installed Claude Code, and
// records what they found. It fails unless they all pass. Once ctx is done it
// ends their calls and records nothing.
func (c *Crew) checkAgents(ctx context.Context, checks []liveCheck) error {
	now := c.installedVersions()
	fmt.Printf("Claude Code, in calls on Haiku (done within %s)\n", liveChecksWithin)
	results := runLive(ctx, checks, liveChecksLimit)
	if ctx.Err() != nil {
		return fail("stopped Claude Code's checks: %v", context.Cause(ctx))
	}
	if err := c.changeLiveRecord(func(r *liveRecord) { r.recordRun(results, now) }); err != nil {
		warn("couldn't record what Claude Code's checks found: %v", err)
	}
	switch {
	case slices.ContainsFunc(results, func(r liveResult) bool { return r.failed != "" }):
		fmt.Println("Some of Claude Code's checks failed.")
	case slices.ContainsFunc(results, func(r liveResult) bool { return r.unjudged != "" }):
		fmt.Println("Some of Claude Code's checks couldn't be judged.")
	default:
		fmt.Println("Claude Code's checks passed.")
		return nil
	}
	return exitQuietly(1)
}

// remindToCheckAgents says to run the live checks, unless they last all passed
// with the versions of Claude Code and crew installed now.
func (c *Crew) remindToCheckAgents() {
	now := c.installedVersions()
	if now.Claude == "" { // not installed, which doctor has said, or no version to compare
		return
	}
	switch last := readLiveRecord().Passed; last {
	case checkedVersions{}:
		fmt.Println("Claude Code's checks have never all passed on this machine.")
	case now:
		return
	default:
		if last.Claude != now.Claude {
			fmt.Printf("Claude Code's checks last all passed on %s, not on %s.\n", last.Claude, now.Claude)
		}
		if last.Crew != now.Crew {
			fmt.Printf("Claude Code's checks last all passed with crew %s, not with %s.\n", last.Crew, now.Crew)
		}
	}
	fmt.Println("Run crew doctor --with-agents to check, in calls on Haiku, what crew relies on it for.")
}

// A liveResult is what a run found of the check called name: it passed, unless
// failed or unjudged says why not.
type liveResult struct{ name, failed, unjudged string }

// print prints the result as a line of doctor's.
func (r liveResult) print() {
	if r.unjudged != "" {
		fmt.Printf("  ?    %s — couldn't be judged: %s\n", r.name, r.unjudged)
		return
	}
	printCheck(r.name, r.failed == "", r.failed)
}

// runLive runs checks all at once, for as long as within, and prints a line for
// each as it settles, in order. Those that run out of time are tried once more,
// after the rest. But when the service worked for no check, themselves included,
// the service is what hung, so they can't be judged.
func runLive(ctx context.Context, checks []liveCheck, within time.Duration) []liveResult {
	var results []liveResult
	settle := func(r liveResult) {
		if ctx.Err() == nil { // else the check was stopped, which says nothing of it
			r.print()
			results = append(results, r)
		}
	}
	var hung []liveCheck
	serviceWorked := false
	for e := range startLive(ctx, checks, within) {
		serviceWorked = serviceWorked || e.serviceWorked
		if e.hung() {
			hung = append(hung, e.check)
			continue
		}
		settle(e.result(within))
	}
	switch {
	case len(hung) == 0 || ctx.Err() != nil:
	case !serviceWorked:
		for _, check := range hung {
			settle(liveResult{name: check.name, unjudged: fmt.Sprintf("Claude Code answered no check within %s", within)})
		}
	default:
		fmt.Printf("Trying again what ran out of time (%d)\n", len(hung))
		for e := range startLive(ctx, hung, within) {
			settle(e.result(within))
		}
	}
	return results
}

// A liveEnd is how one try of a check ended.
type liveEnd struct {
	check         liveCheck
	serviceWorked bool
	err           error
}

func (e liveEnd) hung() bool { return errors.Is(e.err, context.DeadlineExceeded) }

// result is what the try found, when it had as long as within.
func (e liveEnd) result(within time.Duration) liveResult {
	r := liveResult{name: e.check.name}
	if e.err == nil {
		return r
	}
	why := cutWithEllipsis(oneLine(e.err.Error()), 300)
	switch {
	case isOutage(e.err):
		r.unjudged = why
	case e.hung():
		r.failed = fmt.Sprintf("timed out after %s: %s", within, why)
	default:
		r.failed = why
	}
	return r
}

// startLive starts checks all at once, for as long as within, and gives how each
// ended, in order.
func startLive(ctx context.Context, checks []liveCheck, within time.Duration) iter.Seq[liveEnd] {
	return func(yield func(liveEnd) bool) {
		ctx, cancel := context.WithTimeout(ctx, within)
		defer cancel()
		ends := make([]chan liveEnd, len(checks))
		for i, check := range checks {
			ends[i] = make(chan liveEnd, 1)
			go func() {
				serviceWorked, err := check.inScratchRepo(ctx)
				ends[i] <- liveEnd{check, serviceWorked, err}
			}()
		}
		for _, end := range ends {
			if !yield(<-end) {
				return
			}
		}
	}
}

// inScratchRepo runs the check in a git repo of its own, as crew's agents work
// in one, and removes it. The repo is in one of the scratch directories of
// crew's calls, which crew removes on its way out even when a signal ends it.
func (l liveCheck) inScratchRepo(ctx context.Context) (serviceWorked bool, err error) {
	dir, remove, err := calls.scratchDir()
	if err != nil {
		return false, err
	}
	defer remove()
	if _, err := git(dir, "init", "-q"); err != nil {
		return false, fmt.Errorf("couldn't make its scratch repo: %w", err)
	}
	return l.run(ctx, dir)
}
