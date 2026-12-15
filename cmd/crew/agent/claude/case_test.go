package claude_test

import (
	"bufio"
	"cmp"
	"crypto/rand"
	"encoding/json"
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
// session. Each is declared in the test that checks what its recording shows,
// which gets the recording with recorded.
type recordedCase struct {
	dir   string // where its recording is, from this package's directory
	role  agent.Role
	model string // Haiku: check refuses any other
	calls []callCase
	// hooks is the hooks setting every call starts with, as JSON: "" for
	// none.
	hooks string
}

// A callCase is one of a case's calls. Once its steps are all taken, its
// input closes at the end of the next turn, as a step of crew's would close
// it.
type callCase struct {
	resume bool // carries on the session the case's calls run in
	prompt string
	// schema is the result the call's turns are held to: "" for
	// replySchema.
	schema string
	steps  []step // taken in order, each once its trigger shows after the step before it
	// refused says Claude Code refuses the call: it exits failed, having run
	// no turn.
	refused bool
}

// A step steers a call once its trigger shows in the call's output.
type step struct {
	when trigger
	do   func(*claude.Call) error
	// cut ends the call in do's place, as crew ends a call it gives up on: it
	// closes the call's input and ends its group. The call exits then, with no
	// turn after it, and takes no later step.
	cut bool
	// next starts the case's next call in do's place, and steers it until it
	// exits, while this call runs on. run sets do for it, and doesn't run
	// that call again in its turn.
	next bool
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
	return l.EndsTurn()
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

// replySchema is the result a case's turns return, unless it says otherwise.
const replySchema = `{"type":"object","properties":{"reply":{"type":"string"}},"required":["reply"],"additionalProperties":false}`

// flags go on each of the case's calls. They keep this machine's Claude Code
// setup out of the recordings: only the scratch directory's settings and
// agents load, so none of the user's CLAUDE.md, plugins, skills, agents or
// hooks, and no MCP server; and with no auto memory, the output names no
// memory directory in the user's home. The one command the cases run is
// allowed: in -p, a tool that would ask is refused.
func (rc recordedCase) flags() ([]string, error) {
	settings := map[string]any{"autoMemoryEnabled": false}
	if rc.hooks != "" {
		settings["hooks"] = json.RawMessage(rc.hooks)
	}
	b, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	return []string{"--setting-sources", "project", "--strict-mcp-config", "--settings", string(b),
		"--allowedTools", "Bash(timeout *)"}, nil
}

// spec is the case's call i, in session, with what it makes under scratch.
func (rc recordedCase) spec(i int, session, scratch string) agent.Spec {
	return agent.Spec{
		Role:     rc.role,
		Session:  session,
		Resume:   rc.calls[i].resume,
		Prompt:   rc.calls[i].prompt,
		Schema:   []byte(cmp.Or(rc.calls[i].schema, replySchema)),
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
		return fmt.Errorf("%s runs on %q: recordings run on Haiku only", rc.dir, rc.model)
	}
	profile := filepath.Join(root, "agents", string(rc.role)+".md")
	pinned, err := pinnedModel(profile)
	if err != nil {
		return err
	}
	if pinned != "" && pinned != "inherit" && !haiku(pinned) {
		return fmt.Errorf("%s's role %s runs on %q, as %s pins it: recordings run on Haiku only",
			rc.dir, rc.role, pinned, filepath.Join("agents", string(rc.role)+".md"))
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
	rc := recordedCase{dir: "testdata/c", role: agent.Observer, model: "haiku"}
	want := `testdata/c's role casual-observer runs on "sonnet", as agents/casual-observer.md pins it: recordings run on Haiku only`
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
