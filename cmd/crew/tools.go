package main

import (
	"os/exec"
	"strings"
	"syscall"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// tools runs the claude, gh, wt, codex, rex and tmux commands crew builds and the
// reads of the service that runs crew tick, each with its limit (calls.go), and
// looks the tools up. It starts, stops and reloads crew's services too, with no
// limit. crew waits through it as well: between looks at what the tools report, and for
// the ledger lock (takeLock). What it does, it does through a toolset: the real
// tools, or a test's fakes, which answer each command line in memory as the tool
// would and only count the time crew waits, so crew's own reading of what the
// tools print stays under test. The zero value runs the real tools.
type tools struct{ toolset toolset }

// toolset is the ways crew runs a tool, looks one up and waits: all that
// differs between the real tools (realTools) and a test's fakes.
type toolset interface {
	// run runs cmd with limit l, as exec.Cmd.Run does.
	run(cmd *exec.Cmd, l limit) error
	// runUnwatched runs cmd exactly as exec.Cmd.Run does: with crew's terminal and
	// no limit, and left running if crew ends.
	runUnwatched(cmd *exec.Cmd) error
	// start begins cmd with limit l and returns at once.
	start(cmd *exec.Cmd, l limit) (running, error)
	// startInGroup begins cmd, which g.Command made, in g with limit l, and
	// returns at once.
	startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (running, error)
	// execClaude replaces crew with cmd, a claude command, and returns only
	// when it can't.
	execClaude(cmd *exec.Cmd) error
	// need fails unless tool is installed.
	need(tool string) error
	sleep(d time.Duration)
}

// use is the toolset t was given, or the real tools when it was given none.
func (t tools) use() toolset {
	if t.toolset == nil {
		return realTools{}
	}
	return t.toolset
}

// run runs cmd with limit l, as exec.Cmd.Run does.
func (t tools) run(cmd *exec.Cmd, l limit) error { return t.use().run(cmd, l) }

// output is cmd's stdout, run with limit l, as exec.Cmd.Output gives it.
func (t tools) output(cmd *exec.Cmd, l limit) ([]byte, error) {
	return outputOf(cmd, func() error { return t.run(cmd, l) })
}

// combinedOutput is cmd's stdout and stderr, run with limit l, as
// exec.Cmd.CombinedOutput gives them.
func (t tools) combinedOutput(cmd *exec.Cmd, l limit) ([]byte, error) {
	return combinedOutputOf(cmd, func() error { return t.run(cmd, l) })
}

// runUnwatched runs cmd exactly as exec.Cmd.Run does: with crew's terminal and no
// limit, and left running if crew ends. It's for a command a person answers, and
// for one that starts, stops or reloads a service, which has to finish.
func (t tools) runUnwatched(cmd *exec.Cmd) error { return t.use().runUnwatched(cmd) }

// need fails unless tool is installed.
func (t tools) need(tool string) error { return t.use().need(tool) }

func (t tools) sleep(d time.Duration) { t.use().sleep(d) }

// version is the version `<tool> --version` says, if tool is installed: the
// first word that starts with a digit, as in "2.1.290 (Claude Code)" or
// "git version 2.39.5 (Apple Git-154)".
func (t tools) version(tool string) (string, bool) {
	if t.need(tool) != nil {
		return "", false
	}
	out, _ := t.output(exec.Command(tool, "--version"), askLimit)
	for _, f := range strings.Fields(string(out)) {
		if f[0] >= '0' && f[0] <= '9' {
			return f, true
		}
	}
	return "", true
}

// running is a started command that crew waits for, or stops.
type running interface {
	wait() error
	kill()
}

// start begins cmd with limit l and returns at once, for a command crew
// watches while it runs.
func (t tools) start(cmd *exec.Cmd, l limit) (running, error) { return t.use().start(cmd, l) }

// startInGroup begins cmd, which g.Command made, with limit l, or none when l
// is the zero limit, and returns at once. A stop ends everything in g, and the
// call outlives crew unless l says it ends with crew (calls.go's startInGroup).
// The agent's calls start through it (Crew.agent).
func (t tools) startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (running, error) {
	return t.use().startInGroup(cmd, g, l)
}

// execClaude replaces crew with cmd, a claude command, so the terminal and its
// signals go straight to claude. claude keeps crew's current directory; a
// caller that needs another changes into it first. It returns only when the
// exec fails. It has no limit: the session is the person's.
func (t tools) execClaude(cmd *exec.Cmd) error { return t.use().execClaude(cmd) }

// realTools are the tools installed on this machine, run with crew's limits
// (calls.go). Each method does what toolset says of it.
type realTools struct{}

func (realTools) run(cmd *exec.Cmd, l limit) error { return runWithin(cmd, l) }

func (realTools) runUnwatched(cmd *exec.Cmd) error { return cmd.Run() }

func (realTools) start(cmd *exec.Cmd, l limit) (running, error) {
	c, err := startWithin(cmd, l)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (realTools) startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (running, error) {
	c, err := startInGroup(cmd, g, l)
	if err != nil {
		return nil, err
	}
	return c, nil
}

func (realTools) execClaude(cmd *exec.Cmd) error {
	path, err := exec.LookPath("claude")
	if err != nil {
		return fail("'claude' is required but not installed")
	}
	return syscall.Exec(path, cmd.Args, cmd.Env)
}

func (realTools) need(tool string) error { return need(tool) }

func (realTools) sleep(d time.Duration) { time.Sleep(d) }
