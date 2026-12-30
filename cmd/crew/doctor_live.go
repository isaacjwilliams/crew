package main

// crew doctor --with-agents: what crew relies on its agent for, checked on the
// installed Claude Code with real calls on Haiku. Plain crew doctor makes no
// call: it reminds you to run them until they've all passed with the versions
// of Claude Code and crew installed now.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// liveChecksLimit is how long the live checks have, all running at once: about
// three times as long as a run is expected to take, so that only a check that
// hangs reaches it.
const liveChecksLimit = 90 * time.Second

// liveChecksWithin is the time doctor says they're done within: their limit,
// with room for the calls of checks that reach it to end (each has stopGrace
// once it's stopped), rounded up.
const liveChecksWithin = "2 minutes"

// A liveCheck is one promise doctor checks with calls of its own, which work in
// dir. It ends every call it starts, and fails once ctx is done.
type liveCheck struct {
	name string
	run  func(ctx context.Context, dir string) error
}

// liveChecks are Claude Code's checks, then one for each project cloned here,
// of what its workers load (loadsCheck). Their calls end with crew. A17's calls
// are the exception: a process of the check's own starts each, and the call
// must outlive it (starterCommand).
func (c *Crew) liveChecks() []liveCheck {
	// A check ends its own calls when its time is up, so nothing else needs to.
	// They end with crew too, so a Ctrl-C leaves none running.
	runner := c.claudeRunner(context.Background(), limit{endsWithCrew: true})
	run := func(ctx context.Context, check claudecode.Check, dir string) error {
		impl := check.Implementation(runner, dir)
		impl.StarterCommand = func() (*exec.Cmd, error) { return starterCommand(check.Obligation, dir) }
		return check.Run(ctx, impl, dir)
	}
	var checks []liveCheck
	for _, check := range claudecode.Checks() {
		checks = append(checks, liveCheck{check.Name, func(ctx context.Context, dir string) error { return run(ctx, check, dir) }})
	}
	for _, name := range c.projects("") {
		p, err := c.loadProject(name)
		if err != nil { // no worker can start for it here, and checkSetup says why
			continue
		}
		checks = append(checks, liveCheck{name + ": a worker's call loads nothing of yours that crew turns off", func(ctx context.Context, dir string) error {
			check, err := c.loadsCheck(p)
			if err != nil {
				return err
			}
			return run(ctx, check, dir)
		}})
	}
	return checks
}

// loadsCheck checks a call with the settings p's workers start with, but for
// two things. No hook runs, since hooks act outside the check's scratch
// directory. And Claude Code makes no memory folder for that directory. The
// call isn't given the project's servers either, so none of them starts.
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
	keep := c.keepLoaded(p)
	keeps := func(name string) bool {
		return keep.has(name) || slices.Contains(bundledSkills[name], "implementer") || turnedOn(settings, name)
	}
	options := claudecode.Options{Settings: encodeJSON(settings, false), Unsaved: true}
	return claudecode.LoadsOnlyWhatsKept(options, readYourSetup().skills, keeps), nil
}

// turnedOn is whether a worker's settings turn on what name names: a plugin by
// its id, a skill, or the connectors. crew's own only turn things off, so the
// project's worker-settings.json did.
func turnedOn(settings *object, name string) bool {
	if name == connectorsKeep {
		return settings.vals["disableClaudeAiConnectors"] == false
	}
	skill, listed := settings.child("skillOverrides").get(name)
	return settings.child("enabledPlugins").vals[name] == true || listed && skill != "off"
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

// checkAgents runs checks, the live checks of the installed Claude Code, and
// fails when any does. When none does, it remembers what they passed with.
func (c *Crew) checkAgents(checks []liveCheck) error {
	now := c.installedVersions()
	fmt.Printf("Claude Code, in calls on Haiku (done within %s)\n", liveChecksWithin)
	d := &doctor{ok: true}
	d.runLive(checks, liveChecksLimit)
	if !d.ok {
		fmt.Println("Some of Claude Code's checks failed.")
		return exitQuietly(1)
	}
	fmt.Println("Claude Code's checks passed.")
	if now.claude != "" { // no version to remember them by
		if err := rememberPassedWith(now); err != nil {
			warn("couldn't remember that Claude Code's checks passed: %v", err)
		}
	}
	return nil
}

// checkedVersions are the versions the live checks depend on: Claude Code's,
// which they check, and crew's, whose upgrades can add a check or change one.
// Claude Code's is empty when it isn't installed or doesn't say.
type checkedVersions struct{ claude, crew string }

// installedVersions are the versions of Claude Code and crew installed now.
func (c *Crew) installedVersions() checkedVersions {
	claude, _ := c.tools.version("claude")
	return checkedVersions{claude: claude, crew: c.crewVersion()}
}

// rememberPassedWith keeps passed as what the live checks last all passed with:
// Claude Code's version on the first line, crew's on the second.
func rememberPassedWith(passed checkedVersions) error {
	path := passedWithFile()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(passed.claude+"\n"+passed.crew+"\n"), 0o644)
}

// lastPassedWith is what the live checks last all passed with, and false when
// they never have.
func lastPassedWith() (checkedVersions, bool) {
	b, err := os.ReadFile(passedWithFile())
	versions := strings.Fields(string(b))
	if err != nil || len(versions) != 2 {
		return checkedVersions{}, false
	}
	return checkedVersions{claude: versions[0], crew: versions[1]}, true
}

// remindToCheckAgents says to run the live checks, unless they last all passed
// with the versions of Claude Code and crew installed now.
func (c *Crew) remindToCheckAgents() {
	now := c.installedVersions()
	if now.claude == "" { // not installed, which doctor has said, or no version to compare
		return
	}
	last, passed := lastPassedWith()
	switch {
	case !passed:
		fmt.Println("Claude Code's checks have never all passed on this machine.")
	case last == now:
		return
	default:
		if last.claude != now.claude {
			fmt.Printf("Claude Code's checks last all passed on %s, not on %s.\n", last.claude, now.claude)
		}
		if last.crew != now.crew {
			fmt.Printf("Claude Code's checks last all passed with crew %s, not with %s.\n", last.crew, now.crew)
		}
	}
	fmt.Println("Run crew doctor --with-agents to check, in calls on Haiku, what crew relies on it for.")
}

// passedWithFile is the file that holds what the live checks last all passed
// with. Each machine has its own Claude Code, so it's kept with what's this
// machine's own.
func passedWithFile() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(machineState(home), "claude-checks-passed")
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
		if err != nil {
			hint = cutWithEllipsis(oneLine(err.Error()), 300)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			hint = fmt.Sprintf("timed out after %s: %s", within, hint)
		}
		d.check(check.name, err == nil, hint)
	}
}

// inScratchRepo runs the check in a git repo of its own, as crew's agents work
// in one, and removes it. The repo is in one of the scratch directories of
// crew's calls, which crew removes on its way out even when a signal ends it.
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
