package main

// The calls that ask one question, as crew observe and the live view's summary
// do: crew puts it to its agent, waits for the call to end and takes the answer.

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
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
			agent.Observer:   {Profile: "casual-observer", PermissionMode: "default", DenyPrompts: true, Settings: c.path("config/readonly-settings.json")},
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

// question is one thing crew asks an agent, in a call of its own: what's asked,
// and where the agent's stderr goes. How the call runs is answer's to choose.
type question struct {
	role   agent.Role // who answers it
	prompt string
	// checkout is the repo's directory the question is about, where the agent
	// works: "" when it's about no code.
	checkout string
	// stderr gets what the agent's program writes to its stderr, as it writes
	// it, whether or not it answers: nil drops it.
	stderr io.Writer
}

// answer asks q in a call with limit l, and gives back the answer as answerOf
// does. The call is killed once ctx is done, and ends with crew: nothing else
// waits for its answer, or removes its output.
func (c *Crew) answer(ctx context.Context, q question, l limit) (string, error) {
	l.endsWithCrew = true
	return answerOf(c.agent(ctx, l), q)
}

// answerOf puts q to agent a, and gives back the answer once the call has
// exited: "" when there's an error, whether its turn failed or the call did.
// Each call has a session and a group of its own, and its output is kept only
// while it runs.
func answerOf(a agent.Agent, q question) (string, error) {
	dir, remove, err := calls.scratchDir()
	if err != nil {
		return "", err
	}
	defer remove()
	session := agent.NewUUID()
	spec := agent.Spec{
		Role:    q.role,
		Session: session,
		Prompt:  q.prompt,
		Output:  filepath.Join(dir, "output"),
		Group: proc.Group{
			Name: "crew-call-" + session,
			// A question about no code is asked away from any repo, where no
			// project's instructions reach it.
			Dir: cmp.Or(q.checkout, os.TempDir()),
			// The call only works there: nothing else there, the user's editor
			// say, is its to end.
			SharedDir: true,
		},
	}
	call, err := a.Start(spec)
	if err != nil {
		return "", err
	}
	last, err := lastReturn(a, call, spec, q.stderr)
	// One message a person can read: why the turn failed, then how the call ended.
	if last.Err != nil && err != nil {
		return "", fmt.Errorf("%w (%w)", last.Err, err)
	}
	if err := cmp.Or(last.Err, err); err != nil {
		return "", err
	}
	return last.Message, nil
}

// lastReturn follows the call spec started until it exits, and gives back what
// its last turn returned, and the call's own error. It closes the call's input
// once a turn has ended, which is when an agent with no more to do exits. What
// the call wrote just before it exited is read after it has. Each line of the
// call's stderr goes to stderr, unless that's nil.
func lastReturn(a agent.Agent, call agent.Call, spec agent.Spec, stderr io.Writer) (agent.Return, error) {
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
			switch e := e.(type) {
			case agent.TurnEnded:
				last = e.Return
				call.CloseInput()
			case agent.Stderr:
				if stderr != nil {
					fmt.Fprintln(stderr, e.Line)
				}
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
