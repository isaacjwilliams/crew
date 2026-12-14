package main

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// A recordedCase is calls of real Claude Code that a recording holds, each
// steered as a step of crew's would steer it.
type recordedCase struct {
	name  string
	role  agent.Role
	model string
	calls []callCase
}

type callCase struct {
	resume bool // carries on the session the case's calls run in
	prompt string
	// steps are taken in order, each once its trigger shows in the output
	// after the step before it.
	steps []step
}

type step struct {
	when trigger
	do   action
	text string // the message to send
}

type trigger int

const (
	toolRuns trigger = iota // a tool has started running
	turnEnds
)

type action int

const (
	send action = iota
	interrupt
	closeInput
)

// task tells the role this is no task of its own: the implementer's profile
// would otherwise go looking for a task file.
const task = "This message tests how Claude Code runs, and isn't a task: there's no task file, ledger or branch. " +
	"Read no file and run no command unless it asks you to. "

// schema is the result each call's turns return.
const schema = `{"type":"object","properties":{"reply":{"type":"string"}},"required":["reply"],"additionalProperties":false}`

var cases = []recordedCase{
	{name: "new-session", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "ready".`,
		steps:  []step{{when: turnEnds, do: closeInput}},
	}}},
	{name: "resume", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Remember the word "lantern", and return the reply "noted".`,
		steps:  []step{{when: turnEnds, do: closeInput}},
	}, {
		resume: true,
		prompt: task + "Return as the reply the word I asked you to remember.",
		steps:  []step{{when: turnEnds, do: closeInput}},
	}}},
	{name: "message-idle", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "first".`,
		steps: []step{
			{when: turnEnds, do: send, text: task + `Return the reply "second".`},
			{when: turnEnds, do: closeInput},
		},
	}}},
	{name: "message-during-tool", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 20 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{
			{when: toolRuns, do: send, text: `When you return your reply, make it "done, and heard you" instead.`},
			{when: turnEnds, do: closeInput},
		},
	}}},
	{name: "interrupt", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 120 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{
			{when: toolRuns, do: interrupt},
			{when: turnEnds, do: closeInput},
		},
	}}},
}

// flags go on every recorded call. They keep this machine's Claude Code setup
// out of the recordings: only the scratch directory's settings and agents
// load, so none of the user's CLAUDE.md, plugins, skills, agents or hooks, and
// no MCP server; and with no auto memory, the output names no memory
// directory in the user's home. The one command the cases run is allowed; in
// -p, a tool that would ask is refused.
var flags = []string{"--setting-sources", "project", "--strict-mcp-config", "--settings", `{"autoMemoryEnabled":false}`,
	"--allowedTools", "Bash(timeout *)"}

// spec is the case's call i, in session, with what it makes under scratch.
func (rc recordedCase) spec(i int, session, scratch string) agent.Spec {
	return agent.Spec{
		Role:     rc.role,
		Session:  session,
		Resume:   rc.calls[i].resume,
		Prompt:   rc.calls[i].prompt,
		Schema:   []byte(schema),
		Model:    rc.model,
		Dirs:     []string{filepath.Join(scratch, "home")},
		Deadline: time.Minute,
		Output:   filepath.Join(scratch, fmt.Sprintf("%d.output", i+1)),
		Group:    proc.Group{Name: "crew-record-" + rand.Text(), Dir: filepath.Join(scratch, "work")},
	}
}

func (t trigger) shows(l claude.Line) bool {
	switch t {
	case toolRuns:
		return l.Type == "system" && l.Subtype == "task_started"
	default:
		return l.Type == "result" && l.TerminalReason != "" // an empty result, with none, ends no turn
	}
}

func (s step) take(call agent.Call) error {
	switch s.do {
	case send:
		_, err := call.Send(s.text)
		return err
	case interrupt:
		return call.Interrupt()
	default:
		return call.CloseInput()
	}
}

// check refuses a case that would run on a model other than Haiku: the case's
// own, or one its role's profile, in root's agents/, pins.
func (rc recordedCase) check(root string) error {
	if !haiku(rc.model) {
		return fmt.Errorf("%s runs on %q: recordings run on Haiku only", rc.name, rc.model)
	}
	profile := filepath.Join(root, "agents", string(rc.role)+".md")
	pinned, err := pinnedModel(profile)
	if err != nil {
		return err
	}
	if pinned != "" && pinned != "inherit" && !haiku(pinned) {
		return fmt.Errorf("%s's role %s runs on %q, as %s pins it: recordings run on Haiku only",
			rc.name, rc.role, pinned, filepath.Join("agents", string(rc.role)+".md"))
	}
	return nil
}

func haiku(model string) bool {
	return model == "haiku" || strings.HasPrefix(model, "claude-haiku-")
}

// pinnedModel is the model a profile's front matter pins, or "".
func pinnedModel(profile string) (string, error) {
	f, err := os.Open(profile)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Scan() // the opening ---
	for s.Scan() && s.Text() != "---" {
		if v, ok := strings.CutPrefix(s.Text(), "model:"); ok {
			return strings.TrimSpace(v), nil
		}
	}
	return "", s.Err()
}
