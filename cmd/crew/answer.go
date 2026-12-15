package main

// The calls that do one job and give back an answer: crew observe's, the
// gardener's, the review eval's and the live view's summary.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// claudeAgent is Claude Code, with flags after each call's own (its permission
// mode and settings, say). It starts each call through crew's tools, with limit
// l, in claude's own environment (claudeEnv). In a test that sets c.agent, it's
// that agent.
func (c *Crew) claudeAgent(l limit, flags ...string) agent.Agent {
	if c.agent != nil {
		return c.agent
	}
	return claudecode.New(claudecode.Config{Flags: flags, Run: func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
		cmd.Env = c.claudeEnv(cmd.Env)
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return nil, nil, err
		}
		call, err := c.tools.startInGroup(cmd, g, l)
		if err != nil {
			stdin.Close()
			return nil, nil, err
		}
		return stdin, call.wait, nil
	}})
}

// readEvery is how often answer reads a call's output while it runs.
const readEvery = 100 * time.Millisecond

// answer runs a call of a that does one job, in a fresh session, and gives back
// the agent's answer once the call has exited. spec says what the call needs
// (its role, prompt, directories and model, and its group's Dir); answer gives
// it its session and its group's name. Its output goes to spec.Output, or to a
// temporary file that answer removes once the call has answered. ctx ending
// ends the call's group.
//
// When the call fails, the error says how: the agent's words on why its turn
// failed, the call's own error (it timed out, or exited with a code, which
// errors.As finds), and where its output is. An answer can come with an error,
// when the call answered and then failed.
func (c *Crew) answer(ctx context.Context, a agent.Agent, spec agent.Spec) (string, error) {
	spec.Session = agent.NewUUID()
	spec.Group.Name = "crew-call-" + spec.Session
	temporary := spec.Output == ""
	if temporary {
		f, err := os.CreateTemp("", "crew-call-*.jsonl")
		if err != nil {
			return "", err
		}
		f.Close()
		spec.Output = f.Name()
	}
	call, err := a.Start(spec)
	if err != nil {
		if temporary {
			os.Remove(spec.Output) // nothing was written to it
		}
		return "", err
	}
	exited := make(chan error, 1)
	go func() { exited <- call.Wait() }()
	ended, waitErr := follow(ctx, a, call, spec, exited)
	answer, err := answerOf(ended, waitErr)
	switch {
	case err != nil && temporary:
		err = fmt.Errorf("%w (the call's output is in %s)", err, spec.Output)
	case temporary:
		os.Remove(spec.Output)
	}
	return answer, err
}

// follow reads the call's output until it exits, and gives back what its
// last turn returned (nil when none ended) and why it exited. Once a turn
// has ended, it closes the call's input, so the call exits.
func follow(ctx context.Context, a agent.Agent, call agent.Call, spec agent.Spec, exited <-chan error) (*agent.Return, error) {
	var ended *agent.Return
	var offset int64
	stop, tick := ctx.Done(), time.NewTicker(readEvery)
	defer tick.Stop()
	for {
		var waitErr error
		done := false
		select {
		case waitErr = <-exited:
			done = true
		case <-stop:
			stop = nil
			spec.Group.End(stopGrace)
		case <-tick.C:
		}
		events, next, _ := a.Read(spec.Output, offset) // what can't be read now is read on the next tick
		offset = next
		for _, e := range events {
			if e, ok := e.(agent.TurnEnded); ok {
				ended = &e.Return
				call.CloseInput()
			}
		}
		if done {
			return ended, waitErr
		}
	}
}

// answerOf is a call's answer, from what its last turn returned and why the
// call exited. A call with no schema answers by ending its turn with
// ErrNoResult.
func answerOf(ended *agent.Return, waitErr error) (string, error) {
	switch {
	case ended == nil:
		return "", cmp.Or(waitErr, errors.New("the call exited before its turn ended"))
	case ended.Err == agent.ErrNoResult:
		return ended.Message, waitErr
	}
	return "", errors.Join(ended.Err, waitErr)
}

// howItEnded says how a call that gave no answer ended, after its name: it
// timed out, exited with its code, or didn't finish, and why.
func howItEnded(err error) string {
	var timeout timedOut
	var x exitCoder
	switch {
	case errors.As(err, &timeout):
		return timeout.Error()
	case errors.As(err, &x):
		return fmt.Sprintf("exited with %d", x.ExitCode())
	}
	return fmt.Sprintf("didn't finish: %v", err)
}
