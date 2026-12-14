package main

import (
	"bytes"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// tools runs the claude, gh, wt, codex, rex and tmux commands crew builds, and
// the reads of the service that runs crew tick, each with its limit
// (calls.go), and looks the tools up. crew waits through it too: between looks
// at what the tools report, and for the ledger lock (takeLock).
// The zero value runs the real tools. A test gives it a fake, which answers
// each command line in memory as the tool would and only counts the time crew
// waits, so crew's own reading of what the tools print stays under test.
type tools struct{ fake fakeTools }

// fakeTools is what a test puts in place of the real tools.
type fakeTools interface {
	// run answers cmd, run with limit l, as its tool would, on cmd.Stdout and
	// cmd.Stderr, and returns an error when the tool would exit non-zero. A
	// call at the terminal has the zero limit.
	run(cmd *exec.Cmd, l limit) error
	// start begins cmd with limit l, which runs on while crew watches it, as a
	// Codex review does, or a call in a group (startInGroup).
	start(cmd *exec.Cmd, l limit) (running, error)
	sleep(d time.Duration)
}

// run runs cmd with limit l, as exec.Cmd.Run does.
func (t tools) run(cmd *exec.Cmd, l limit) error {
	if t.fake == nil {
		return runWithin(cmd, l)
	}
	return t.fake.run(cmd, l)
}

// output is cmd's stdout, run with limit l, as exec.Cmd.Output gives it.
func (t tools) output(cmd *exec.Cmd, l limit) ([]byte, error) {
	if t.fake == nil {
		return outputWithin(cmd, l)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := t.fake.run(cmd, l)
	return out.Bytes(), err
}

// combinedOutput is cmd's stdout and stderr, run with limit l, as
// exec.Cmd.CombinedOutput gives them.
func (t tools) combinedOutput(cmd *exec.Cmd, l limit) ([]byte, error) {
	if t.fake == nil {
		return combinedOutputWithin(cmd, l)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := t.fake.run(cmd, l)
	return out.Bytes(), err
}

// runAtTerminal runs cmd with the terminal and no limit, for a person to
// answer it: what it does, and how long it takes, is theirs.
func (t tools) runAtTerminal(cmd *exec.Cmd) error {
	if t.fake == nil {
		return cmd.Run()
	}
	return t.fake.run(cmd, limit{})
}

// seamed: a fake stands in for tool when crew looks it up (need, version). It
// does for claude, gh, wt, codex, rex and tmux and for nothing else: git is
// real, even in tests. crew never looks up systemctl, journalctl or launchctl,
// but it runs its reads of the tick's service through tools, so a test's fake
// answers those too (fakeServices).
func (t tools) seamed(tool string) bool {
	return t.fake != nil && slices.Contains([]string{"claude", "gh", "wt", "codex", "rex", "tmux"}, tool)
}

// need fails unless tool is installed. A fake stands in for it when tool is seamed.
func (t tools) need(tool string) error {
	if t.seamed(tool) {
		return nil
	}
	return need(tool)
}

func (t tools) sleep(d time.Duration) {
	if t.fake == nil {
		time.Sleep(d)
		return
	}
	t.fake.sleep(d)
}

// version is the version `<tool> --version` says, if tool is installed: the
// first word that starts with a digit, as in "2.1.290 (Claude Code)" or
// "git version 2.39.5 (Apple Git-154)".
func (t tools) version(tool string) (string, bool) {
	if !t.seamed(tool) {
		t = tools{}
	}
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
func (t tools) start(cmd *exec.Cmd, l limit) (running, error) {
	if t.fake != nil {
		return t.fake.start(cmd, l)
	}
	c, err := startWithin(cmd, l)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// startInGroup begins cmd, which g.Command made, with limit l, or none when l
// is the zero limit, and returns at once. A stop ends everything in g, and the
// call outlives crew (calls.go's startInGroup). It's the runner for Claude
// Code's calls, for main to give the agent's implementation; nothing calls it
// yet.
func (t tools) startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (running, error) {
	if t.fake != nil {
		// The fake answers by the command line g was given, past the
		// systemd-run g puts in front of it on Linux, so it answers alike on a
		// Mac.
		return t.fake.start(cmd, l)
	}
	c, err := startInGroup(cmd, g, l)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// execClaude replaces crew with cmd, a claude command, so the terminal and its
// signals go straight to claude. claude keeps crew's current directory; a
// caller that needs another changes into it first. It returns only when the
// exec fails. It has no limit: the session is the person's. A fake answers the
// command line instead, and crew carries on.
func (t tools) execClaude(cmd *exec.Cmd) error {
	if t.fake != nil {
		return t.fake.run(cmd, limit{})
	}
	path, err := exec.LookPath("claude")
	if err != nil {
		return fail("'claude' is required but not installed")
	}
	return syscall.Exec(path, cmd.Args, cmd.Env)
}
