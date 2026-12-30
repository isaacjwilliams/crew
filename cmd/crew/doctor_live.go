package main

// The live checks: what crew relies on its agent for, checked on the installed
// Claude Code with real calls on Haiku. crew doctor --with-agents runs them at
// once, and crew tick starts a run after either version changes (live_tick.go).
// Plain crew doctor makes no call: it reminds you to run them until they've all
// passed with the versions of Claude Code and crew installed now.

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"os/exec"
	"slices"
	"sync"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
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
// dir. It ends every call it starts, and fails once ctx is done. answered is
// whether Claude Code's service answered any of its calls. When none could reach
// the service, or it turned them away, the check fails with that (isOutage).
type liveCheck struct {
	name string
	run  func(ctx context.Context, dir string) (answered bool, err error)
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
		impl := check.Implementation(runner, dir)
		impl.StarterCommand = func() (*exec.Cmd, error) { return starterCommand(check.Obligation, dir) }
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
type serviceWatch struct {
	mu       sync.Mutex
	answered bool
	outage   error // why its last call had no service; nil when it had
}

// A serviceWatched is an agent whose events the check's serviceWatch sees too.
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
			w.outage = nil // but no proof of an answer: Claude Code words an outage as the agent's
		case agent.ToolCall:
			w.answered, w.outage = true, nil
		case agent.TurnEnded:
			switch err := e.Return.Err; {
			case isOutage(err):
				w.outage = err
			case errors.Is(err, agent.ErrInterrupted), errors.Is(err, agent.ErrCannotResume):
				// Claude Code ends these turns with no word from its service.
			default:
				w.outage = nil
				w.answered = w.answered || err == nil
			}
		}
	}
}

// judge is a check's end, given what it failed with: the outage, when its last
// call had no service, since it then says nothing of the promise. Nor does a pass
// in which no call was answered, as when a check compares two readings of a call.
func (w *serviceWatch) judge(err error) (answered bool, _ error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.outage != nil && (err != nil || !w.answered) {
		err = w.outage
	}
	return w.answered, err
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
	if err := c.changeLiveRecord(func(r *liveRecord) { r.take(results, now) }); err != nil {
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
	(&doctor{}).check(r.name, r.failed == "", r.failed)
}

// runLive runs checks all at once, for as long as within, and prints a line for
// each as it settles, in order. When one runs out of time and others were
// answered, it's tried once more, with the others that did, after the rest. When
// none was, Claude Code's service is what hung, so it can't be judged.
func runLive(ctx context.Context, checks []liveCheck, within time.Duration) []liveResult {
	var results []liveResult
	settle := func(r liveResult) {
		if ctx.Err() == nil { // else the check was stopped, which says nothing of it
			r.print()
			results = append(results, r)
		}
	}
	var hung []liveCheck
	answered := false
	for e := range startLive(ctx, checks, within) {
		if e.hung() {
			hung = append(hung, e.check)
			continue
		}
		answered = answered || e.answered
		settle(e.result(within))
	}
	switch {
	case len(hung) == 0 || ctx.Err() != nil:
	case !answered:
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
	check    liveCheck
	answered bool
	err      error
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
				answered, err := check.inScratchRepo(ctx)
				ends[i] <- liveEnd{check, answered, err}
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
func (l liveCheck) inScratchRepo(ctx context.Context) (answered bool, err error) {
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
