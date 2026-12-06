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
// tools up. crew waits through it too: between looks at what the tools report,
// and for the ledger lock (takeLock). The zero value runs the real tools. A
// test gives it a fake, which answers each command line in memory as the tool
// would and only counts the time crew waits, so crew's own reading of what the
// tools print stays under test.
type tools struct{ fake fakeTools }

// fakeTools is what a test puts in place of the real tools.
type fakeTools interface {
	// run answers cmd as its tool would, on cmd.Stdout and cmd.Stderr, and
	// returns an error when the tool would exit non-zero.
	run(cmd *exec.Cmd) error
	// start begins cmd, which runs on while crew watches it, as a Codex review does.
	start(cmd *exec.Cmd) (running, error)
	sleep(d time.Duration)
}

func (t tools) run(cmd *exec.Cmd) error {
	if t.fake == nil {
		return cmd.Run()
	}
	return t.fake.run(cmd)
}

// output is cmd's stdout, as exec.Cmd.Output gives it.
func (t tools) output(cmd *exec.Cmd) ([]byte, error) {
	if t.fake == nil {
		return cmd.Output()
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	err := t.fake.run(cmd)
	return out.Bytes(), err
}

// combinedOutput is cmd's stdout and stderr, as exec.Cmd.CombinedOutput gives them.
func (t tools) combinedOutput(cmd *exec.Cmd) ([]byte, error) {
	if t.fake == nil {
		return cmd.CombinedOutput()
	}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := t.fake.run(cmd)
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
	out, _ := t.output(exec.Command(tool, "--version"))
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

// start begins cmd and returns at once, for a command crew watches while it runs.
func (t tools) start(cmd *exec.Cmd) (running, error) {
	if t.fake != nil {
		return t.fake.start(cmd)
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return osRunning{cmd}, nil
}

// osRunning is a real command, started.
type osRunning struct{ cmd *exec.Cmd }

func (p osRunning) wait() error { return p.cmd.Wait() }
func (p osRunning) kill()       { p.cmd.Process.Kill() }

// execClaude replaces crew with cmd, a claude command, so the terminal and its
// signals go straight to claude. claude keeps crew's current directory; a
// caller that needs another changes into it first. It returns only when the
// exec fails. A fake answers the command line instead, and crew carries on.
func (t tools) execClaude(cmd *exec.Cmd) error {
	if t.fake != nil {
		return t.fake.run(cmd)
	}
	path, err := exec.LookPath("claude")
	if err != nil {
		return fail("'claude' is required but not installed")
	}
	return syscall.Exec(path, cmd.Args, cmd.Env)
}
