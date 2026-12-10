package main

import (
	"bytes"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"
)

// tools runs the claude, gh, wt and codex commands crew builds and looks the
// tools up. Each command runs with a limit (calls.go). crew waits through it
// too: between looks at what the tools report, and for the ledger lock
// (takeLock). The zero value runs the real tools. A test gives it a fake, which
// answers each command line in memory as the tool would and only counts the
// time crew waits, so crew's own reading of what the tools print stays under
// test.
type tools struct{ fake fakeTools }

// fakeTools is what a test puts in place of the real tools.
type fakeTools interface {
	// run answers cmd as its tool would, on cmd.Stdout and cmd.Stderr, and
	// returns an error when the tool would exit non-zero, or run past l.
	run(cmd *exec.Cmd, l limit) error
	// start begins cmd, which runs on while crew watches it, as a Codex review does.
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

// output is cmd's stdout, as exec.Cmd.Output gives it, run with limit l.
func (t tools) output(cmd *exec.Cmd, l limit) ([]byte, error) {
	if t.fake == nil {
		return outputWithin(cmd, l)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := t.fake.run(cmd, l)
	return out.Bytes(), err
}

// combinedOutput is cmd's stdout and stderr, as exec.Cmd.CombinedOutput gives
// them, run with limit l.
func (t tools) combinedOutput(cmd *exec.Cmd, l limit) ([]byte, error) {
	if t.fake == nil {
		return combinedOutputWithin(cmd, l)
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := t.fake.run(cmd, l)
	return out.Bytes(), err
}

// seamed: a fake stands in for tool. It does for claude, gh, wt and codex and
// for nothing else: git and the system tools are real, even in tests.
func (t tools) seamed(tool string) bool {
	return t.fake != nil && slices.Contains([]string{"claude", "gh", "wt", "codex"}, tool)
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
	return startWithin(cmd, l)
}

// execClaude replaces crew with cmd, a claude command, so the terminal and its
// signals go straight to claude. claude keeps crew's current directory; a
// caller that needs another changes into it first. It returns only when the
// exec fails. It has no limit: the session is the user's. A fake answers the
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
