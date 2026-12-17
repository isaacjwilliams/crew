package main

// The calls that do one job and answer, as the live view's summary is: crew
// starts one through its agent, waits for it and takes the answer.

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// agent is the agent that does crew's work: Claude Code, with the options each
// role's calls run with. It starts each call through crew's tools with limit l,
// and kills it once ctx is done.
func (c *Crew) agent(ctx context.Context, l limit) agent.Agent {
	return claudecode.New(claudecode.Config{
		Roles: map[agent.Role]claudecode.Options{
			agent.Summarizer: {Model: "haiku", NoTools: true, NoMCP: true, SafeMode: true, Unsaved: true},
		},
		Run: func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
			cmd.Env = c.claudeEnv(cmd.Env)
			stdin, err := cmd.StdinPipe() // before the start, as exec asks
			if err != nil {
				return nil, nil, err
			}
			call, err := c.tools.startInGroup(cmd, g, l)
			if err != nil {
				stdin.Close()
				return nil, nil, err
			}
			unhook := context.AfterFunc(ctx, call.kill)
			return stdin, func() error {
				defer unhook()
				return call.wait()
			}, nil
		},
	})
}

// readEvery is how often lastReturn reads a call's output while the call runs.
const readEvery = 100 * time.Millisecond

// answer runs a call that does one job, with limit l, and gives back its answer
// as answerOf does. The call is killed once ctx is done, and ends with crew:
// nothing else waits for its answer, or removes its output.
func (c *Crew) answer(ctx context.Context, spec agent.Spec, l limit) (string, error) {
	l.endsWithCrew = true
	return answerOf(c.agent(ctx, l), spec)
}

// answerOf runs a call of a that does one job, and gives back its answer once
// the call has exited: "" when there's an error, whether its turn failed or
// the call did. spec says what the call needs. answerOf gives it a fresh
// session, names its group for that session, and keeps its output only while
// it runs.
func answerOf(a agent.Agent, spec agent.Spec) (string, error) {
	dir, remove, err := calls.scratchDir()
	if err != nil {
		return "", err
	}
	defer remove()
	spec.Session = agent.NewUUID()
	spec.Group.Name = "crew-call-" + spec.Session
	spec.Output = filepath.Join(dir, "output")
	call, err := a.Start(spec)
	if err != nil {
		return "", err
	}
	last, err := lastReturn(a, call, spec)
	if err := errors.Join(last.Err, err); err != nil {
		return "", err
	}
	return last.Message, nil
}

// lastReturn follows the call spec started until it exits, and gives back what
// its last turn returned, and the call's own error. It closes the call's input
// once a turn has ended, which is when an agent with no more to do exits. What
// the call wrote just before it exited is read after it has.
func lastReturn(a agent.Agent, call agent.Call, spec agent.Spec) (agent.Return, error) {
	exited := make(chan error, 1)
	go func() { exited <- call.Wait() }()
	last := agent.Return{Err: errors.New("the call exited before its turn ended")}
	var offset int64
	for {
		var waitErr error
		running := true
		select {
		case waitErr = <-exited:
			running = false
		case <-time.After(readEvery):
		}
		events, next, readErr := a.Read(spec, offset)
		offset = next
		for _, e := range events {
			if ended, ok := e.(agent.TurnEnded); ok {
				last = ended.Return
				call.CloseInput()
			}
		}
		if !running {
			return last, errors.Join(readErr, waitErr)
		}
		if readErr != nil {
			call.CloseInput() // no turn's end can be read, so nothing else would
		}
	}
}
