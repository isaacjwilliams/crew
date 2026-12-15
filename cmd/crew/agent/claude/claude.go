// Package claude is Claude Code's implementation of the agent interface. A
// call is one `claude -p` run, and crew speaks its stream-json protocol
// itself: messages go in on stdin, a line each, and everything the call does
// comes out on stdout, a line each, into the call's output file.
package claude

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// Config is what every call an Agent starts shares.
type Config struct {
	// Run starts claude, with no time limit: whoever starts a call that has
	// one ends its group.
	Run Runner
	// Flags go on every call's command line, after the call's own: crew's
	// settings and permission mode, say.
	Flags []string
	// Profiles is the directory Claude Code loads agent profiles from, and
	// Subagents names the ones in it that a call may run as subagents. A call
	// loads its role's profile and every subagent's, so Fingerprint hashes
	// them all.
	Profiles  string
	Subagents []string
}

// A Runner starts cmd, which g.Command made, and returns at once: with a pipe
// to its stdin, and a way to wait for it to exit. The runner makes the pipe,
// so what stands in for claude can take what crew writes as it likes.
type Runner func(cmd *exec.Cmd, g proc.Group) (stdin io.WriteCloser, wait func() error, err error)

// Agent starts calls of Claude Code.
type Agent struct{ config Config }

func New(config Config) *Agent { return &Agent{config: config} }

// lightModel is the model a call runs on when its spec asks for agent.Light.
const lightModel = "sonnet"

// userMessage is a message to the agent, as a line of Claude Code's
// stream-json input.
type userMessage struct {
	Type    string  `json:"type"` // "user"
	Message content `json:"message"`
}

type content struct {
	Role    string `json:"role"` // "user"
	Content string `json:"content"`
}

// Start starts claude in spec's group, with its stdout and stderr going to
// spec.Output, and sends it spec.Prompt as its first message. stderr goes
// there too, since what Claude Code refuses before the call begins (a session
// ID already in use, say) it says only there.
func (a *Agent) Start(spec agent.Spec) (*Call, error) {
	prompt, err := json.Marshal(userMessage{Type: "user", Message: content{Role: "user", Content: spec.Prompt}})
	if err != nil {
		return nil, err
	}
	cmd := spec.Group.Command("claude", a.args(spec)...)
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
	if _, err := stdin.Write(append(prompt, '\n')); err != nil {
		stdin.Close() // with no input, claude exits
		wait()
		return nil, fmt.Errorf("couldn't send claude the prompt: %w", err)
	}
	return &Call{stdin: stdin, wait: wait}, nil
}

// args is claude's command line for spec, after the command's name.
func (a *Agent) args(spec agent.Spec) []string {
	args := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages", "--forward-subagent-text", "--json-schema", string(spec.Schema)}
	if spec.Resume {
		args = append(args, "--resume", spec.Session)
	} else {
		args = append(args, "--session-id", spec.Session)
	}
	if spec.Role != "" {
		args = append(args, "--agent", string(spec.Role))
	}
	model := spec.Model
	if model == agent.Light {
		model = lightModel
	}
	if model != "" {
		args = append(args, "--model", model)
	}
	if spec.Effort != "" {
		args = append(args, "--effort", spec.Effort)
	}
	if len(spec.Dirs) > 0 {
		args = append(append(args, "--add-dir"), spec.Dirs...) // variadic, so never just before a lone value
	}
	return append(args, a.config.Flags...)
}

// env is the call's environment: base, without CLAUDECODE, which a Claude Code
// session sets for what it runs and which keeps claude from starting inside
// one, and with how long background work may run on once the call's input has
// closed. With no deadline, Claude Code's own ceiling holds: setting it to 0
// would have it wait forever.
func env(base []string, spec agent.Spec) []string {
	var env []string
	for _, e := range base {
		if !strings.HasPrefix(e, "CLAUDECODE=") {
			env = append(env, e)
		}
	}
	if spec.Deadline > 0 {
		env = append(env, "CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS="+strconv.FormatInt(spec.Deadline.Milliseconds(), 10))
	}
	return env
}

// A Call is a running claude -p, and the pipe to its stdin.
type Call struct {
	mu     sync.Mutex // closes stdin once
	stdin  io.WriteCloser
	closed bool
	wait   func() error
}

// CloseInput says no more messages come: claude finishes its turn, and exits
// once its background work is done. Closing it again does nothing.
func (c *Call) CloseInput() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	return c.stdin.Close()
}

// Wait waits for claude to exit, and says why when it didn't exit of its own
// accord.
func (c *Call) Wait() error { return c.wait() }
