package main

import (
	"bytes"
	"os/exec"
	"time"
)

// tools runs the claude, gh and wt commands crew builds, and waits between
// looks at what they report. The zero value runs the real tools. A test gives
// it a fake, which answers each command line in memory as the tool would and
// only counts the time crew waits, so crew's own reading of what the tools
// print stays under test.
type tools struct{ fake fakeTools }

// fakeTools is what a test puts in place of the real tools.
type fakeTools interface {
	// run answers cmd as its tool would, on cmd.Stdout and cmd.Stderr, and
	// returns an error when the tool would exit non-zero.
	run(cmd *exec.Cmd) error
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

// need fails unless tool is installed. A fake stands in for every tool.
func (t tools) need(tool string) error {
	if t.fake != nil {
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
