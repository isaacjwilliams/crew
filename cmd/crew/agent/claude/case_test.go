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
	dir  string // where its recording is, from this package's directory
	role agent.Role
	// options are role's, as crew gives them: nil for role's profile alone.
	options *claude.Options
	model   string // the calls' model, or "" for options'. Haiku: check refuses any other
	// subagent is a profile, besides role's, the calls may start as a
	// subagent: "" for none.
	subagent agent.Role
	calls    []callCase
	// hooks is the hooks setting every call starts with, as JSON: "" for
	// none.
	hooks string
	// limit is how long each call may take before it's given up on, as its
	// player counts time: 0 for callLimit. A stand-in is given up on only once
	// it would wait forever, so in a replay's failure the limit only names the
	// wait.
	limit time.Duration
}

// A callCase is one of a case's calls. Once its steps are all taken, its
// input closes at the end of the next turn, as a step of crew's would close
// it.
type callCase struct {
	resume bool // carries on the session the case's calls run in
	prompt string
	// schema is the result the call's turns are held to: "" for
	// replySchema, unless noSchema says they have none.
	schema   string
	noSchema bool
	steps    []step // taken in order, each once its trigger shows after the step before it
	// refused says Claude Code refuses the call: it runs no turn.
	refused bool
}

// A step steers a call once its trigger shows in the call's output.
type step struct {
	when trigger
	do   func(agent.Call) error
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

func (t trigger) String() string {
	if t == commandRuns {
		return "a command to start running"
	}
	return "a turn to end"
}

func (t trigger) shows(l claude.Line) bool {
	if t == commandRuns {
		return l.Type == "system" && l.Subtype == "task_started"
	}
	return l.EndsTurn()
}

func send(text string) func(agent.Call) error {
	return func(c agent.Call) error {
		_, err := c.Send(text)
		return err
	}
}

func interrupt(c agent.Call) error { return c.Interrupt() }

// task tells the role this is no task of its own: the implementer's profile
// would otherwise go looking for a task file.
const task = "This message tests how Claude Code runs, and isn't a task: there's no task file, ledger or branch. " +
	"Read no file and run no command unless it asks you to. "

// replySchema is the result a case's turns return, unless it says otherwise.
const replySchema = `{"type":"object","properties":{"reply":{"type":"string"}},"required":["reply"],"additionalProperties":false}`

// flags go on the end of each of the case's calls, after its options:
// isolated, with the one command the cases run allowed. A case run with the
// summary's options needs them too: safe mode alone still has the init line
// list the user's plugins, by their paths.
func (rc recordedCase) flags() ([]string, error) {
	settings := map[string]any{}
	if rc.hooks != "" {
		settings["hooks"] = json.RawMessage(rc.hooks)
	}
	return isolated(settings, "Bash(timeout *)")
}

// isolated are flags that keep this machine's Claude Code setup out of a
// recording: only the call's directory's settings and agents load, so none
// of the user's CLAUDE.md, plugins, skills, agents or hooks, and no MCP
// server; and with no auto memory, the output names no memory directory in
// the user's home. settings are the calls' own, such as hooks: isolated adds
// to them. allow holds the permission rules the calls run under: in -p, a tool
// that would ask is refused.
func isolated(settings map[string]any, allow ...string) ([]string, error) {
	settings["autoMemoryEnabled"] = false
	b, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	return append([]string{"--setting-sources", "project", "--strict-mcp-config", "--settings", string(b),
		"--allowedTools"}, allow...), nil
}

// roleOptions are the options the case's role runs with.
func (rc recordedCase) roleOptions() claude.Options {
	if rc.options != nil {
		return *rc.options
	}
	return claude.Options{Profile: string(rc.role)}
}

// spec is the case's call i, in session, with what it makes under scratch.
func (rc recordedCase) spec(i int, session, scratch string) agent.Spec {
	var schema []byte
	if !rc.calls[i].noSchema {
		schema = []byte(cmp.Or(rc.calls[i].schema, replySchema))
	}
	return agent.Spec{
		Role:           rc.role,
		Session:        session,
		Resume:         rc.calls[i].resume,
		Prompt:         rc.calls[i].prompt,
		Schema:         schema,
		Model:          rc.model,
		Dirs:           []string{filepath.Join(scratch, "home")},
		BackgroundWait: time.Minute,
		Output:         filepath.Join(scratch, fmt.Sprintf("%d.output", i+1)),
		Group:          proc.Group{Name: "crew-record-" + rand.Text(), Dir: filepath.Join(scratch, "work")},
	}
}

// subagentOnSonnet is the one recording whose subagent may run on Sonnet
// (CLAUDE.md), so a test can check each model's usage against it. Its call
// still runs on Haiku.
const subagentOnSonnet = "testdata/subagent"

// check refuses a case that would run on a model other than Haiku: the case's
// own, or one that its role's profile or its subagent's, in root's agents/,
// pins. Only subagentOnSonnet's subagent may run on Sonnet.
func (rc recordedCase) check(root string) error {
	options := rc.roleOptions()
	if model := cmp.Or(rc.model, options.Model); !haiku(model) {
		return fmt.Errorf("%s runs on %q: recordings run on Haiku only", rc.dir, model)
	}
	if options.Profile != "" {
		if err := rc.checkProfile(root, "role", agent.Role(options.Profile), haiku); err != nil {
			return err
		}
	}
	if rc.subagent == "" {
		return nil
	}
	return rc.checkProfile(root, "subagent", rc.subagent, func(model string) bool { return allowedModel(rc.dir, model) })
}

// allowedModel says whether the recording in dir may name model for a
// subagent's work: Haiku, or Sonnet in subagentOnSonnet alone. A call itself
// runs on Haiku.
func allowedModel(dir, model string) bool {
	return haiku(model) || dir == subagentOnSonnet && sonnet(model)
}

// checkProfile refuses agents/<name>.md, under root, when it pins a model
// that allowed rejects. what is "role" or "subagent", for the error.
func (rc recordedCase) checkProfile(root, what string, name agent.Role, allowed func(model string) bool) error {
	profile := filepath.Join("agents", string(name)+".md")
	pinned, err := pinnedModel(filepath.Join(root, profile))
	if err != nil {
		return err
	}
	if pinned != "" && pinned != "inherit" && !allowed(pinned) {
		return fmt.Errorf("%s's %s %s runs on %q, as %s pins it: recordings run on Haiku; only %s's subagent may run on Sonnet",
			rc.dir, what, name, pinned, profile, subagentOnSonnet)
	}
	return nil
}

// haiku and sonnet say whether a model is that one, by its alias or its full
// name.
func haiku(model string) bool {
	return model == "haiku" || strings.HasPrefix(model, "claude-haiku-")
}

func sonnet(model string) bool {
	return model == "sonnet" || strings.HasPrefix(model, "claude-sonnet-")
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

// A Haiku case still runs on another model when a profile it loads pins one.
// Only subagentOnSonnet's subagent may run on Sonnet, and its role may not.
func TestCheckAllowsAProfileOnSonnetOnlyForTheOneSubagent(t *testing.T) {
	root := t.TempDir()
	os.Mkdir(filepath.Join(root, "agents"), 0o755)
	// The observer's profile pins Sonnet, as the shipped one does; the
	// implementer's inherits the case's model; opus-pinned is made up to pin
	// a model that's never allowed.
	for name, model := range map[string]string{"casual-observer": "sonnet", "implementer": "inherit", "opus-pinned": "opus"} {
		profile := "---\nname: " + name + "\nmodel: " + model + "\n---\n"
		if err := os.WriteFile(filepath.Join(root, "agents", name+".md"), []byte(profile), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const only = `: recordings run on Haiku; only testdata/subagent's subagent may run on Sonnet`
	for _, tc := range []struct {
		name string
		rc   recordedCase
		want string
	}{
		{"a role on Sonnet", recordedCase{dir: "testdata/c", role: agent.Observer},
			`testdata/c's role casual-observer runs on "sonnet", as agents/casual-observer.md pins it` + only},
		{"a subagent on Sonnet", recordedCase{dir: "testdata/c", role: agent.Implementer, subagent: agent.Observer},
			`testdata/c's subagent casual-observer runs on "sonnet", as agents/casual-observer.md pins it` + only},
		{"the one subagent on Sonnet", recordedCase{dir: subagentOnSonnet, role: agent.Implementer, subagent: agent.Observer}, ""},
		{"the one case's role on Sonnet", recordedCase{dir: subagentOnSonnet, role: agent.Observer, subagent: agent.Observer},
			`testdata/subagent's role casual-observer runs on "sonnet", as agents/casual-observer.md pins it` + only},
		{"the one case's subagent on Opus", recordedCase{dir: subagentOnSonnet, role: agent.Implementer, subagent: "opus-pinned"},
			`testdata/subagent's subagent opus-pinned runs on "opus", as agents/opus-pinned.md pins it` + only},
	} {
		tc.rc.model = "haiku"
		got := ""
		if err := tc.rc.check(root); err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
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
