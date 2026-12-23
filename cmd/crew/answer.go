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

// agent is the agent that answers for role: Claude Code, with options. Its
// calls run as claudeRunner starts them.
func (c *Crew) agent(ctx context.Context, l limit, role agent.Role, options claudecode.Options) agent.Agent {
	return claudecode.New(claudecode.Config{
		Roles: map[agent.Role]claudecode.Options{role: options},
		Run:   c.claudeRunner(ctx, l),
	})
}

// claudeRunner starts each of an agent's calls through crew's tools with limit
// l, and kills it once ctx is done.
func (c *Crew) claudeRunner(ctx context.Context, l limit) claudecode.Runner {
	return func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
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
	}
}

// options are what Claude Code runs q's call with, by its role, and dirs the
// directories the agent may use besides its checkout.
func (c *Crew) options(q question) (options claudecode.Options, dirs []string, err error) {
	switch q.role {
	case agent.Summarizer:
		return claudecode.Options{Model: "haiku", NoTools: true, NoMCP: true, SafeMode: true, Unsaved: true}, nil, nil
	case agent.Gardener, agent.Misses:
		// Each tends the project's repo and its ledger in crew's home on its
		// own, with nobody to ask, as config/gardener-settings.json allows,
		// in at most the project's GARDENER_MAX_TURNS.
		settings, err := readSettings(c.path("config/gardener-settings.json"))
		if err != nil {
			return claudecode.Options{}, nil, err
		}
		turns, err := intSetting(q.project.Settings, "GARDENER_MAX_TURNS")
		if err != nil {
			return claudecode.Options{}, nil, err
		}
		if turns < 1 { // Claude Code would take 0 as no limit
			return claudecode.Options{}, nil, fail("GARDENER_MAX_TURNS must be 1 or more, not %d", turns)
		}
		// Each role is named for its profile in agents/.
		return claudecode.Options{Profile: string(q.role), PermissionMode: "acceptEdits", DenyPrompts: true,
			MaxTurns: turns, Settings: c.sessionSettings(settings, q.project)}, []string{c.Home}, nil
	}
	return claudecode.Options{}, nil, fmt.Errorf("crew asks no questions of the role %s", q.role)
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
	options, dirs, err := c.options(q)
	if err != nil {
		return "", err
	}
	return answerOf(c.agent(ctx, l, q.role, options), q, dirs)
}

// answerOf puts q to agent a, which may use dirs besides q's checkout, and
// gives back the answer once the call has exited: "" when there's an error,
// whether its turn failed or the call did. Each call has a session and a group
// of its own, and its output is kept only while it runs.
func answerOf(a agent.Agent, q question, dirs []string) (string, error) {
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
		Dirs:    dirs,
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
// after one that returned. Totals of zero, as a crash's may be, say nothing, so
// last keeps the usage of the turn before such a turn, if one ended. crash is
// why the call didn't exit of its own accord, if it didn't. err is why crew
// can't read what the call did.
//
// A call exits only once its input closes. lastReturn closes it once a turn has
// ended and no background work runs, and at once when it can't read what the
// call does. What the call wrote just before it exited is read after it has.
// Each Diagnostic's line goes to diagnostics as it's read, unless that's nil.
func lastReturn(a agent.Agent, call agent.Call, spec agent.Spec, diagnostics io.Writer) (last *agent.Return, crash, err error) {
	exited := make(chan error, 1)
	go func() { exited <- call.Wait() }()
	var said callOutput
	for running := true; running; {
		select {
		case crash = <-exited:
			running = false
		case <-time.After(readEvery):
		}
		err = said.read(a, spec, diagnostics)
		if said.turnsOver() || err != nil {
			call.CloseInput()
		}
	}
	return said.last, crash, err
}

// callOutput is what crew has read of a call's output so far.
type callOutput struct {
	offset     int64         // where the next read starts
	last       *agent.Return // what its last turn to end returned, nil if none did
	background bool          // background work runs, which may start another turn
	turnDue    bool          // a turn is under way, or about to start
}

// turnsOver is whether a turn has ended, and no background work runs that may
// start another. The call's input can close then, even in a later turn: the call
// finishes that turn before it exits.
func (o callOutput) turnsOver() bool { return o.last != nil && !o.background }

// done is whether last is the call's last return: turnsOver, and no later turn
// is under way or about to start.
func (o callOutput) done() bool { return o.turnsOver() && !o.turnDue }

// read reads what the call spec started has written since the last read. Each
// Diagnostic's line goes to diagnostics, unless that's nil.
func (o *callOutput) read(a agent.Agent, spec agent.Spec, diagnostics io.Writer) error {
	events, offset, err := a.Read(spec, o.offset)
	o.offset = offset
	for _, e := range events {
		switch e := e.(type) {
		case agent.InTurn:
			o.turnDue = e.Now
		case agent.Background:
			// The end of background work starts a turn. A call that was ended says
			// that its work has ended too, but dies before that turn.
			o.turnDue = o.turnDue || o.background && len(e.Running) == 0
			o.background = len(e.Running) > 0
		case agent.TurnEnded:
			if o.last != nil && e.Return.Usage.Total().Tokens() == 0 {
				e.Return.Usage = o.last.Usage
			}
			o.last, o.turnDue = &e.Return, false
		case agent.Diagnostic:
			if diagnostics != nil {
				fmt.Fprintln(diagnostics, e.Text)
			}
		}
	}
	return err
}
