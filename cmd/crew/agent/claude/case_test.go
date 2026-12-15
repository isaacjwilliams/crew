package claude_test

import (
	"bufio"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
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

// A callCase is one of a case's calls. Once its steps are all taken, its
// input closes at the end of the next turn, as a step of crew's would close
// it.
type callCase struct {
	resume bool // carries on the session the case's calls run in
	prompt string
	steps  []step // taken in order, each once its trigger shows after the step before it
}

// A step steers a call once its trigger shows in the call's output.
type step struct {
	when trigger
	do   func(*claude.Call) error
}

type trigger int

const (
	// commandRuns shows when a Bash command starts running. Claude Code says so
	// in a task_started line, for a foreground command too; the assistant's
	// tool_use comes before the command runs.
	commandRuns trigger = iota
	turnEnds
)

func (t trigger) shows(l claude.Line) bool {
	if t == commandRuns {
		return l.Type == "system" && l.Subtype == "task_started"
	}
	return l.Type == "result" && l.TerminalReason != "" // an empty result, with none, ends no turn
}

func send(text string) func(*claude.Call) error {
	return func(c *claude.Call) error {
		_, err := c.Send(text)
		return err
	}
}

func interrupt(c *claude.Call) error { return c.Interrupt() }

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
	{name: "message-idle", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "first".`,
		steps:  []step{{when: turnEnds, do: send(task + `Return the reply "second".`)}},
	}}},
	{name: "message-during-tool", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 20 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{{when: commandRuns, do: send(`When you return your reply, make it "done, and heard you" instead.`)}},
	}}},
	{name: "interrupt", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 120 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{{when: commandRuns, do: interrupt}},
	}}},
}

// flags go on every recorded call. They keep this machine's Claude Code setup
// out of the recordings: only the scratch directory's settings and agents
// load, so none of the user's CLAUDE.md, plugins, skills, agents or hooks, and
// no MCP server; and with no auto memory, the output names no memory
// directory in the user's home. The one command the cases run is allowed: in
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

// A Haiku case still runs on another model when its role's profile pins one.
func TestCheckRefusesARoleWhoseProfilePinsAnotherModel(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "agents"), 0o755)
	profile := "---\nname: casual-observer\nmodel: sonnet\n---\n"
	if err := os.WriteFile(filepath.Join(root, "agents", "casual-observer.md"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	rc := recordedCase{name: "c", role: agent.Observer, model: "haiku"}
	want := `c's role casual-observer runs on "sonnet", as agents/casual-observer.md pins it: recordings run on Haiku only`
	if err := rc.check(root); err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// A step waits for the line that shows its moment: a command's task_started,
// not the assistant's tool_use before it, and a result that ends a turn, not
// an empty one.
func TestATriggerShowsOnlyTheLineOfItsMoment(t *testing.T) {
	for _, tc := range []struct {
		name  string
		when  trigger
		line  claude.Line
		shows bool
	}{
		{"a command starting", commandRuns, claude.Line{Type: "system", Subtype: "task_started"}, true},
		{"the assistant asking for the command", commandRuns, claude.Line{Type: "assistant"}, false},
		{"a result that ends a turn", turnEnds, claude.Line{Type: "result", TerminalReason: "completed"}, true},
		{"an empty result", turnEnds, claude.Line{Type: "result"}, false},
	} {
		if got := tc.when.shows(tc.line); got != tc.shows {
			t.Errorf("%s: shows %v, want %v", tc.name, got, tc.shows)
		}
	}
}
