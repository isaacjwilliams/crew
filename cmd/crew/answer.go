package main

// The calls that ask one question, as the live view's summary does: crew puts
// it to its agent, waits for the call to end and takes the answer.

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

// agent is the agent that answers q: Claude Code, with the options q's role
// runs with. It starts the call through crew's tools with limit l, and kills it
// once ctx is done.
func (c *Crew) agent(ctx context.Context, l limit, q question) (agent.Agent, error) {
	options, err := c.options(q)
	if err != nil {
		return nil, err
	}
	return claudecode.New(claudecode.Config{
		Roles: map[agent.Role]claudecode.Options{q.role: options},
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
	}), nil
}

// options are what Claude Code runs q's call with, by its role.
func (c *Crew) options(q question) (claudecode.Options, error) {
	switch q.role {
	case agent.Summarizer:
		return claudecode.Options{Model: "haiku", NoTools: true, NoMCP: true, SafeMode: true, Unsaved: true}, nil
	case agent.Gardener, agent.Misses:
		// Each tends the project's repo and ledger on its own, with nobody to
		// ask, as config/gardener-settings.json allows, in at most the
		// project's GARDENER_MAX_TURNS.
		settings, err := readSettings(c.path("config/gardener-settings.json"))
		if err != nil {
			return claudecode.Options{}, err
		}
		turns, err := intSetting(q.project.Settings, "GARDENER_MAX_TURNS")
		if err != nil {
			return claudecode.Options{}, err
		}
		if turns < 1 { // Claude Code would take 0 as no limit
			return claudecode.Options{}, fail("GARDENER_MAX_TURNS must be 1 or more, not %d", turns)
		}
		// Each role is named for its profile in agents/.
		return claudecode.Options{Profile: string(q.role), PermissionMode: "acceptEdits", DenyPrompts: true,
			MaxTurns: turns, Settings: c.sessionSettings(settings, q.project)}, nil
	}
	return claudecode.Options{}, fmt.Errorf("crew asks no questions of the role %s", q.role)
}

// readEvery is how often lastReturn reads a call's output while the call runs.
const readEvery = 100 * time.Millisecond

// question is one thing crew asks an agent, in a call of its own. It says what's
// asked, where, and where the agent's diagnostics go: how the call runs is
// answer's to choose. The answer may be only the agent's last words, when what
// it was asked for is work: the gardener's is the proposals it writes.
type question struct {
	role   agent.Role // who answers it
	prompt string
	// checkout is the repo's directory the question is about, where the agent
	// works: "" when it's about no code.
	checkout string
	// home is crew's home when the agent works in it too, reading crew's
	// instructions and writing to the ledger: "" when it doesn't.
	home string
	// project is the project the question is about, whose settings shape the
	// call: nil for none.
	project *Project
	// diagnostics gets each line said about the call rather than by its agent
	// (claude's warnings, say, or why it couldn't run), as the call says it,
	// whether or not it answers: nil drops them.
	diagnostics io.Writer
}

// answer asks q in a call with limit l, and gives back the answer as answerOf
// does. The call is killed once ctx is done, and ends with crew: nothing else
// waits for its answer, or removes its output.
func (c *Crew) answer(ctx context.Context, q question, l limit) (string, error) {
	l.endsWithCrew = true
	a, err := c.agent(ctx, l, q)
	if err != nil {
		return "", err
	}
	return answerOf(a, q)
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
	if q.home != "" { // a directory the agent works in, beside its own
		spec.Dirs = []string{q.home}
	}
	call, err := a.Start(spec)
	if err != nil {
		return "", err
	}
	last, crash, err := lastReturn(a, call, spec, q.diagnostics)
	if last == nil {
		last = &agent.Return{Err: errors.New("the call exited before its turn ended")}
	}
	if err := errors.Join(last.Err, err, crash); err != nil {
		return "", err
	}
	return last.Message, nil
}

// lastReturn follows the call spec started until it exits. last is what its
// last turn returned, or nil if none ended: background work can start a turn
// after one that returned. crash is why the call didn't exit of its own accord,
// if it didn't. err is why crew can't read what the call did.
//
// A call exits only once its input closes. lastReturn closes it once a turn has
// ended and no background work runs, and at once when it can't read what the
// call does. What the call wrote just before it exited is read after it has.
// Each Diagnostic's line goes to diagnostics as it's read, unless that's nil.
func lastReturn(a agent.Agent, call agent.Call, spec agent.Spec, diagnostics io.Writer) (last *agent.Return, crash, err error) {
	exited := make(chan error, 1)
	go func() { exited <- call.Wait() }()
	var offset int64
	background := false
	for running := true; running; {
		select {
		case crash = <-exited:
			running = false
		case <-time.After(readEvery):
		}
		var events []agent.Event
		events, offset, err = a.Read(spec, offset)
		for _, e := range events {
			switch e := e.(type) {
			case agent.Background:
				background = len(e.Running) > 0
			case agent.TurnEnded:
				last = &e.Return
			case agent.Diagnostic:
				if diagnostics != nil {
					fmt.Fprintln(diagnostics, e.Text)
				}
			}
		}
		done := last != nil && !background
		if done || err != nil {
			call.CloseInput()
		}
	}
	return last, crash, err
}
