// Package claude is Claude Code's implementation of the agent interface. A
// call is one `claude -p` run, and crew speaks its stream-json protocol
// itself: messages go in on stdin, a line each, and everything the call does
// comes out on stdout, a line each, into the call's output file.
package claude

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// Config is what every call an Agent starts shares.
type Config struct {
	// Run starts claude. Claude Code itself sets no time limit on a call: one
	// that has a limit gets it from Run, or from whoever ends its group.
	Run Runner
	// Roles are the options each role's calls run with: "" is a call with no
	// role, which runs with none when it has none here. Start refuses any other
	// role that has none.
	Roles map[agent.Role]Options
	// Profiles is the directory Claude Code loads agent profiles from, and
	// Subagents names the ones in it that a call may run as subagents. A call
	// loads its role's profile and every subagent's, so Fingerprint hashes
	// them all.
	Profiles  string
	Subagents []string
	// Light is the model a call runs on when its spec asks for agent.Light:
	// lightModel when "", as for crew's own steps. Most of the contract's
	// checks start their calls on agent.Light, so a run of them on Haiku sets
	// it to "haiku".
	Light string
}

// Options are how Claude Code runs a role's calls: what they load, and what
// they may do. Each field but CountedSettings adds its flag to the call's
// command line, and its zero value adds none.
type Options struct {
	Profile        string   // the agent profile the call runs as (--agent): "" for none
	Model          string   // the model, when the call's spec names none (--model)
	SettingSources string   // the only settings files to load, of user, project and local (--setting-sources)
	StrictMCP      bool     // no MCP servers but MCPConfig's, whose tools stay usable (--strict-mcp-config)
	PermissionMode string   // --permission-mode
	Autocompact    string   // the context size a session compacts at: auto or a token count like 400k (--autocompact, which overrides the user's window, even after a resume)
	DenyPrompts    bool     // refuse whatever would ask for permission (--permission-prompts none)
	Settings       string   // settings as JSON (--settings), never a file, whose changes Fingerprint wouldn't see
	AllowedTools   []string // permission rules for what a call may do without asking (--allowedTools)
	MCPConfig      string   // MCP servers to start, a file, or JSON with no secret: others can read a command line (--mcp-config)
	MaxTurns       int      // the most turns a call may take (--max-turns)
	NoTools        bool     // no tools at all (--tools "")
	NoMCP          bool     // no MCP tool (--disallowedTools "mcp__*"), and no server started (--strict-mcp-config)
	SafeMode       bool     // none of the user's CLAUDE.md, plugins, hooks and the like (--safe-mode)
	Unsaved        bool     // save no session (--no-session-persistence)

	// CountedSettings is no flag: Fingerprint counts it in place of Settings,
	// for Settings that hold something of the user's own setup. "" counts
	// Settings themselves.
	CountedSettings string
}

// flags are o's flags, but for the profile and the model, which a call's
// spec has a say in.
func (o Options) flags() []string {
	var flags []string
	if o.SettingSources != "" {
		flags = append(flags, "--setting-sources", o.SettingSources)
	}
	if o.StrictMCP {
		flags = append(flags, "--strict-mcp-config")
	}
	if o.PermissionMode != "" {
		flags = append(flags, "--permission-mode", o.PermissionMode)
	}
	if o.Autocompact != "" {
		flags = append(flags, "--autocompact", o.Autocompact)
	}
	if o.DenyPrompts {
		flags = append(flags, "--permission-prompts", "none")
	}
	if o.Settings != "" {
		flags = append(flags, "--settings", o.Settings)
	}
	if len(o.AllowedTools) > 0 {
		flags = append(append(flags, "--allowedTools"), o.AllowedTools...) // variadic: the next flag ends the list
	}
	if o.MCPConfig != "" {
		flags = append(flags, "--mcp-config", o.MCPConfig)
	}
	if o.MaxTurns > 0 {
		flags = append(flags, "--max-turns", strconv.Itoa(o.MaxTurns))
	}
	if o.NoTools {
		flags = append(flags, "--tools", "")
	}
	if o.NoMCP {
		flags = append(flags, "--disallowedTools", "mcp__*", "--strict-mcp-config")
	}
	if o.SafeMode {
		flags = append(flags, "--safe-mode")
	}
	if o.Unsaved {
		flags = append(flags, "--no-session-persistence")
	}
	return flags
}

// A Runner starts cmd, which g.Command made, and returns at once: with a pipe
// to its stdin, and a way to wait for it to exit. The runner makes the pipe,
// so what stands in for claude can take what crew writes as it likes.
type Runner func(cmd *exec.Cmd, g proc.Group) (stdin io.WriteCloser, wait func() error, err error)

// Agent starts calls of Claude Code.
type Agent struct{ config Config }

func New(config Config) *Agent { return &Agent{config: config} }

var _ agent.Agent = (*Agent)(nil)

// lightModel is the model agent.Light runs on when Config.Light is "".
const lightModel = "sonnet"

// The lines crew writes to claude's stdin, in Claude Code's stream-json.
type (
	// userMessage is a message to the agent. Claude Code tells of a message
	// sent with a UUID by that UUID: its replay, and how it's taken in.
	userMessage struct {
		Type    string  `json:"type"` // "user"
		UUID    string  `json:"uuid,omitempty"`
		Message content `json:"message"`
	}
	content struct {
		Role    string `json:"role"` // "user"
		Content string `json:"content"`
	}
	// controlRequest asks Claude Code to do something besides take a message:
	// here, only to interrupt the turn.
	controlRequest struct {
		Type      string  `json:"type"` // "control_request"
		RequestID string  `json:"request_id"`
		Request   request `json:"request"`
	}
	request struct {
		Subtype string `json:"subtype"`
	}
)

// Start starts claude in spec's group, with its stdout and stderr going to
// spec.Output, and sends it spec.Prompt as its first message. stderr goes
// there too, since what Claude Code refuses before the call begins (a session
// ID already in use, say) it says only there.
//
// Claude Code refuses before it reads its stdin, so it may have exited by the
// time the prompt is written. The call is started all the same: the output
// says what it refused, as for a refusal that comes after the prompt.
func (a *Agent) Start(spec agent.Spec) (agent.Call, error) {
	options, ok := a.config.Roles[spec.Role]
	if !ok && spec.Role != "" {
		return nil, fmt.Errorf("claude has no options for the role %s", spec.Role)
	}
	cmd := spec.Group.Command("claude", a.args(spec, options)...)
	cmd.Env = env(cmd.Env, spec)
	output, err := os.Create(spec.Output)
	if err != nil {
		return nil, err
	}
	defer output.Close() // claude has its own copy once it runs
	cmd.Stdout, cmd.Stderr = output, output
	stdin, wait, err := a.config.Run(cmd, spec.Group)
	if err != nil {
		return nil, err
	}
	c := &Call{stdin: stdin, wait: wait}
	if spec.Resume {
		c.resumeOutput = spec.Output
	}
	if c.write(userMessage{Type: "user", Message: content{Role: "user", Content: spec.Prompt}}) != nil {
		c.CloseInput() // the pipe's reader has gone: claude has exited
	}
	return c, nil
}

// args is claude's command line for spec, run with options, after the
// command's name.
func (a *Agent) args(spec agent.Spec, options Options) []string {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages", "--forward-subagent-text"}
	if len(spec.Schema) > 0 {
		args = append(args, "--json-schema", string(spec.Schema))
	}
	if spec.Resume {
		args = append(args, "--resume", spec.Session)
	} else {
		args = append(args, "--session-id", spec.Session)
	}
	if options.Profile != "" {
		args = append(args, "--agent", options.Profile)
	}
	model := cmp.Or(spec.Model, options.Model)
	if model == agent.Light {
		model = cmp.Or(a.config.Light, lightModel)
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if spec.Effort != "" {
		args = append(args, "--effort", spec.Effort)
	}
	dirs := slices.Clone(spec.Dirs)
	if spec.Temp != "" {
		dirs = append(dirs, spec.Temp)
	}
	if len(dirs) > 0 {
		args = append(append(args, "--add-dir"), dirs...) // variadic, so never just before a lone value
	}
	return append(args, options.flags()...)
}

// maxCommandTimeout is the most time the agent may ask for as one command's
// timeout (BASH_MAX_TIMEOUT_MS): half a workday. A command given none
// keeps Claude Code's default. The call itself has no limit, so a longer job
// is several commands, one after another.
const maxCommandTimeout = 4 * time.Hour

// env is the call's environment: base, without CLAUDECODE, which a Claude Code
// session sets for what it runs and which keeps claude from starting inside
// one, and with the call's limits: how long it waits, idle, for background
// work once a turn has ended, and the most time it may give one command. A
// spec with no BackgroundWait still sets the wait, to 0, which Claude Code
// takes as no limit: left unset, its default of 10 minutes would hold.
//
// A spec's Temp goes in two variables. Commands go by TMPDIR. Claude Code keeps its
// own files, such as its background commands' output, in a claude-<uid> directory
// under CLAUDE_CODE_TMPDIR, which goes by TMPDIR only on Linux when it's unset.
//
// Two other parts of crew rely on TMPDIR being exactly Temp. crew clear-files finds what a
// finished task's calls left running by it (stopProcessesUsing). And crew guard, which
// runs as a hook with the call's environment, lets the agent's edit tools write there.
func env(base []string, spec agent.Spec) []string {
	var env []string
	for _, e := range base {
		if !strings.HasPrefix(e, "CLAUDECODE=") {
			env = append(env, e)
		}
	}
	if spec.Temp != "" {
		env = append(env, "TMPDIR="+spec.Temp, "CLAUDE_CODE_TMPDIR="+spec.Temp) // over base's: exec takes a name's last value
	}
	return append(env,
		"CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS="+milliseconds(spec.BackgroundWait),
		"BASH_MAX_TIMEOUT_MS="+milliseconds(maxCommandTimeout))
}

func milliseconds(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }

// A Call is a running claude -p, and the pipe to its stdin.
type Call struct {
	mu          sync.Mutex // one line at a time on stdin, and closed once
	stdin       io.WriteCloser
	closed      bool
	interrupted bool
	wait        func() error
	// resumeOutput is a resume's output, where Claude Code says it can't
	// resume the session: "" for a new session.
	resumeOutput string
}

// Send writes text to claude as a message with a UUID of its own, which it
// returns: Claude Code names the message by it as it takes it in.
func (c *Call) Send(text string) (string, error) {
	id := agent.NewUUID()
	return id, c.write(userMessage{Type: "user", UUID: id, Message: content{Role: "user", Content: text}})
}

// Interrupt asks claude to end its turn, and whatever the turn is running.
func (c *Call) Interrupt() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.writeLocked(controlRequest{Type: "control_request", RequestID: agent.NewUUID(), Request: request{Subtype: "interrupt"}}); err != nil {
		return err
	}
	c.interrupted = true
	return nil
}

// CloseInput says no more messages come: claude finishes its turn, and exits
// once its background work is done. Closing it again, or once claude has
// exited, does nothing.
func (c *Call) CloseInput() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	// exec closes claude's stdin once Wait sees claude exit.
	if err := c.stdin.Close(); !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}

// Wait waits for claude to exit, and says why when it didn't exit of its own
// accord. Claude Code exits 1 once an interrupted call's input closes, and
// once it has refused a resume, so Wait takes exit 1 as the call's own in
// those two cases. After an interrupt it can't tell that exit from a failure
// that also exits 1.
func (c *Call) Wait() error {
	err := c.wait()
	c.mu.Lock()
	interrupted := c.interrupted
	c.mu.Unlock()
	var exit interface{ ExitCode() int } // as *exec.ExitError has
	if errors.As(err, &exit) && exit.ExitCode() == 1 && (interrupted || c.cannotResume()) {
		return nil
	}
	return err
}

// cannotResume says whether Claude Code refused to resume the call's session.
func (c *Call) cannotResume() bool {
	if c.resumeOutput == "" {
		return false
	}
	lines, _, _ := ReadLines(c.resumeOutput, 0)
	return slices.ContainsFunc(lines, Line.cannotResume)
}

// write writes line to claude's stdin, as a line of JSON.
func (c *Call) write(line any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.writeLocked(line)
}

// writeLocked is write for a caller that holds c.mu.
func (c *Call) writeLocked(line any) error {
	b, err := json.Marshal(line)
	if err != nil {
		return err
	}
	if c.closed {
		return errors.New("the call's input is closed")
	}
	_, err = c.stdin.Write(append(b, '\n'))
	return err
}
