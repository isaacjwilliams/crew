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
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// A recordedCase is calls of real Claude Code that a recording holds, in one
// session.
type recordedCase struct {
	name  string
	role  agent.Role
	model string // Haiku: check refuses any other
	calls []callCase
}

// A callCase is one of a case's calls.
type callCase struct {
	resume bool // carries on the session the case's calls run in
	prompt string
}

// task tells the role this is no task of its own: the implementer's profile
// would otherwise go looking for a task file.
const task = "This message tests how Claude Code runs, and isn't a task: there's no task file, ledger or branch. " +
	"Read no file and run no command unless it asks you to. "

// schema is the result each call's turns return.
const schema = `{"type":"object","properties":{"reply":{"type":"string"}},"required":["reply"],"additionalProperties":false}`

var cases = []recordedCase{
	{name: "new-session", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "ready".`,
	}}},
	{name: "resume", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Remember the word "lantern", and return the reply "noted".`,
	}, {
		resume: true,
		prompt: task + "Return as the reply the word I asked you to remember.",
	}}},
}

// flags go on every recorded call. They keep this machine's Claude Code setup
// out of the recordings: only the scratch directory's settings and agents
// load, so none of the user's CLAUDE.md, plugins, skills, agents or hooks, and
// no MCP server; and with no auto memory, the output names no memory
// directory in the user's home.
var flags = []string{"--setting-sources", "project", "--strict-mcp-config", "--settings", `{"autoMemoryEnabled":false}`}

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
