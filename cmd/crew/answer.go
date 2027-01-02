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
	case agent.EvidenceJudge:
		return claudecode.Options{Model: "sonnet", NoTools: true, NoMCP: true, SafeMode: true, Unsaved: true}, nil, nil
	case agent.Observer:
		// It only reads, with nobody to ask. Its settings leave out crew's
		// hook that gives a session the project's memory (crew memory --hook),
		// so it reads the change cold, as a teammate who knows little would.
		return claudecode.Options{Profile: string(q.role), PermissionMode: "default", DenyPrompts: true, Settings: readOnlySettings}, nil, nil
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
	// schema is the JSON Schema the answer is held to, which is then JSON: nil when
	// it's the agent's last words.
	schema []byte
	// checkout is the repo's directory the question is about, where the agent
	// works: "" when it's about no code.
	checkout string
	// temp is the directory the call keeps its temporary files in: "" for the
	// system's.
	temp string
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
	dir, remove, err := calls.scratchDir(q.temp)
	if err != nil {
		return "", err
	}
	defer remove()
	session := agent.NewUUID()
	spec := agent.Spec{
		Role:    q.role,
		Session: session,
		Prompt:  q.prompt,
		Schema:  q.schema,
		Output:  filepath.Join(dir, "output"),
		Dirs:    dirs,
		Temp:    q.temp,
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
	said, crash, err := lastReturn(a, call, spec, q.diagnostics, nil)
	last := said.last
	if last == nil {
		last = &agent.Return{Err: errors.New("the call exited before its turn ended")}
	}
	if err := errors.Join(last.Err, err, crash); err != nil {
		return "", err
	}
	if len(q.schema) > 0 {
		return string(last.Result), nil
	}
	return last.Message, nil
}

// lastReturn follows the call spec started until it exits. said is what the call
// wrote. crash is why the call didn't exit of its own accord, if it didn't. err is
// why crew can't read what the call did.
//
// A call exits only once its input closes. lastReturn closes it once a turn has
// ended and no background work runs, and at once when it can't read what the
// call does. What the call wrote just before it exited is read after it has.
// Each Diagnostic's line goes to diagnostics as it's read, unless that's nil.
//
// look, unless it's nil, is called every readEvery while the call runs, with what
// crew has read of its output. Once it fails, lastReturn waits no longer, and err is
// what it failed with.
func lastReturn(a agent.Agent, call agent.Call, spec agent.Spec, diagnostics io.Writer, look func(said *callOutput) error) (said callOutput, crash, err error) {
	exited := make(chan error, 1)
	go func() { exited <- call.Wait() }()
	for running := true; running; {
		select {
		case crash = <-exited:
			running = false
		case <-time.After(readEvery):
			if look == nil {
				break
			}
			if err := look(&said); err != nil {
				call.CloseInput()
				return said, nil, err
			}
		}
		err = said.read(a, spec, diagnostics)
		if said.progress.InputCanClose() || err != nil {
			call.CloseInput()
		}
	}
	return said, crash, err
}

// callOutput is what crew has read of a call's output so far.
type callOutput struct {
	offset int64 // where the next read starts
	// last is what its last turn to end returned, or nil if none ended: background
	// work can start a turn after one that returned. Totals of zero, as a crash's may
	// be, say nothing, so last keeps the usage of the turn before such a turn.
	last       *agent.Return
	progress   agent.Progress
	tookPrompt bool     // whether the agent has taken the call's prompt in
	taken      []string // the IDs of the messages it has taken in
}

// read reads what the call spec started has written since the last read. Each
// Diagnostic's line goes to diagnostics, unless that's nil.
func (o *callOutput) read(a agent.Agent, spec agent.Spec, diagnostics io.Writer) error {
	events, err := o.readEvents(a, spec)
	for _, e := range events {
		if said, ok := e.(agent.Diagnostic); ok && diagnostics != nil {
			fmt.Fprintln(diagnostics, said.Text)
		}
	}
	return err
}

// readEvents reads what the call spec started has written since the last read,
// and gives the events in it.
func (o *callOutput) readEvents(a agent.Agent, spec agent.Spec) ([]agent.Event, error) {
	events, offset, err := a.Read(spec, o.offset)
	o.offset = offset
	for _, e := range events {
		o.progress.Add(e)
		o.tookPrompt = o.tookPrompt || tookPromptIn(e)
		if e, ok := e.(agent.Taken); ok {
			o.taken = append(o.taken, e.ID)
		}
		if e, ok := e.(agent.TurnEnded); ok {
			if o.last != nil && e.Return.Usage.Total().Tokens() == 0 {
				e.Return.Usage = o.last.Usage
			}
			o.last = &e.Return
		}
	}
	return events, err
}
