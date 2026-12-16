package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

func TestEnvDropsCLAUDECODEAndSetsTheDeadline(t *testing.T) {
	base := []string{"HOME=/h", "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli"}
	got := env(base, agent.Spec{Deadline: 90 * time.Second})
	want := []string{"HOME=/h", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS=90000"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// With no deadline, Claude Code's own ceiling holds: 0 would have it wait forever.
func TestEnvLeavesTheCeilingAloneWithNoDeadline(t *testing.T) {
	if got := env([]string{"HOME=/h"}, agent.Spec{}); !slices.Equal(got, []string{"HOME=/h"}) {
		t.Errorf("got %q", got)
	}
}

func TestANewSessionTakesItsIDAndAResumeNamesIt(t *testing.T) {
	for _, tc := range []struct {
		resume bool
		want   []string
	}{
		{false, []string{"--session-id", "s"}},
		{true, []string{"--resume", "s"}},
	} {
		args := args(agent.Spec{Session: "s", Resume: tc.resume}, Options{})
		if !containsRun(args, tc.want) || slices.Contains(args, "--session-id") && slices.Contains(args, "--resume") {
			t.Errorf("resume %v: got %q, want %q in it", tc.resume, args, tc.want)
		}
	}
}

// Each kind of call crew makes runs with its own role's options, and with no
// other role's: a worker's settings, say, never reach the judge. The values
// are main's for each kind (the summary's, crew observe's, the gardener's and
// the misses agent's, the review eval's, a worker's), with placeholder paths.
func TestEachCallRunsWithItsOwnRolesOptionsAndNoOthers(t *testing.T) {
	const readonly, gardening, worker = "/crew/config/readonly-settings.json", `{"gardener":1}`, `{"worker":1}`
	config := Config{Roles: map[agent.Role]Options{
		agent.Summarizer:  {Model: "haiku", NoTools: true, NoMCP: true, SafeMode: true, Unsaved: true},
		agent.Observer:    {Profile: "casual-observer", PermissionMode: "default", DenyPrompts: true, Settings: readonly},
		agent.Gardener:    {Profile: "gardener", PermissionMode: "acceptEdits", DenyPrompts: true, Settings: gardening, MaxTurns: 400},
		agent.Misses:      {Profile: "misses", PermissionMode: "acceptEdits", DenyPrompts: true, Settings: gardening, MaxTurns: 400},
		agent.Reviewer:    {Profile: "reviewer", PermissionMode: "auto", DenyPrompts: true, Settings: readonly},
		agent.Judge:       {NoTools: true, DenyPrompts: true},
		agent.Implementer: {Profile: "implementer", PermissionMode: "auto", Autocompact: "400k", Settings: worker},
	}}
	base := []string{"claude", "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages", "--forward-subagent-text", "--session-id", "s"}
	for _, tc := range []struct {
		role agent.Role
		dirs []string
		want []string
	}{
		{agent.Summarizer, nil, []string{"--model", "haiku",
			"--tools", "", "--disallowedTools", "mcp__*", "--strict-mcp-config", "--safe-mode", "--no-session-persistence"}},
		{agent.Observer, nil, []string{"--agent", "casual-observer",
			"--permission-mode", "default", "--permission-prompts", "none", "--settings", readonly}},
		{agent.Gardener, []string{"/crew"}, []string{"--agent", "gardener", "--add-dir", "/crew",
			"--permission-mode", "acceptEdits", "--permission-prompts", "none", "--settings", gardening, "--max-turns", "400"}},
		{agent.Misses, []string{"/crew"}, []string{"--agent", "misses", "--add-dir", "/crew",
			"--permission-mode", "acceptEdits", "--permission-prompts", "none", "--settings", gardening, "--max-turns", "400"}},
		{agent.Reviewer, []string{"/logs", "/rubrics"}, []string{"--agent", "reviewer", "--add-dir", "/logs", "/rubrics",
			"--permission-mode", "auto", "--permission-prompts", "none", "--settings", readonly}},
		{agent.Judge, nil, []string{"--permission-prompts", "none", "--tools", ""}},
		{agent.Implementer, nil, []string{"--agent", "implementer", "--permission-mode", "auto", "--autocompact", "400k", "--settings", worker}},
	} {
		var ran []string
		config.Run = func(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
			ran = proc.Unwrap(cmd.Args)
			return &keeper{}, func() error { return nil }, nil
		}
		spec := agent.Spec{Role: tc.role, Session: "s", Dirs: tc.dirs, Output: filepath.Join(t.TempDir(), "output"), Group: proc.Group{Name: "g"}}
		if _, err := New(config).Start(spec); err != nil {
			t.Fatal(err)
		}
		if want := append(slices.Clone(base), tc.want...); !slices.Equal(ran, want) {
			t.Errorf("a call of %s ran\n%q\nwant\n%q", tc.role, ran, want)
		}
	}
}

// A role crew gave no options would run with Claude Code's defaults in place
// of what crew meant it to have, so it doesn't run.
func TestStartRefusesARoleWithNoOptions(t *testing.T) {
	run := func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) {
		t.Fatal("claude ran")
		return nil, nil, nil
	}
	config := Config{Run: run, Roles: map[agent.Role]Options{agent.Implementer: {Profile: "implementer"}}}
	_, err := New(config).Start(agent.Spec{Role: agent.Judge, Output: filepath.Join(t.TempDir(), "output"), Group: proc.Group{Name: "g"}})
	if want := "claude has no options for the role judge"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// A role's model is only its calls' default: a spec that names one wins.
func TestASpecsModelOutranksItsRoles(t *testing.T) {
	for _, tc := range []struct{ spec, role, want string }{
		{"", "haiku", "haiku"},
		{"opus", "haiku", "opus"},
		{agent.Light, "haiku", "sonnet"},
	} {
		got := args(agent.Spec{Model: tc.spec}, Options{Model: tc.role})
		if i := slices.Index(got, "--model"); i < 0 || got[i+1] != tc.want {
			t.Errorf("a spec's %q over a role's %q: got %q, want --model %s", tc.spec, tc.role, got, tc.want)
		}
	}
}

// The prompt is the first line of claude's stdin, as a stream-json user message.
func TestStartSendsThePromptAsTheFirstLine(t *testing.T) {
	stdin := &keeper{}
	run := func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) {
		return stdin, func() error { return nil }, nil
	}
	output := filepath.Join(t.TempDir(), "output")
	if _, err := New(Config{Run: run}).Start(agent.Spec{Prompt: `Say "hi".`, Output: output, Group: proc.Group{Name: "g"}}); err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"user","message":{"role":"user","content":"Say \"hi\"."}}` + "\n"; stdin.String() != want {
		t.Errorf("got %q, want %q", stdin.String(), want)
	}
}

func TestStartWritesClaudesStdoutAndStderrToTheOutput(t *testing.T) {
	run := func(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
		io.WriteString(cmd.Stdout, "out\n")
		io.WriteString(cmd.Stderr, "err\n")
		return &keeper{}, func() error { return nil }, nil
	}
	output := filepath.Join(t.TempDir(), "output")
	if _, err := New(Config{Run: run}).Start(agent.Spec{Output: output, Group: proc.Group{Name: "g"}}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(output); string(b) != "out\nerr\n" {
		t.Errorf("got %q", b)
	}
}

// containsRun says whether args holds want, in order and side by side.
func containsRun(args, want []string) bool {
	for i := range args {
		if slices.Equal(args[i:min(i+len(want), len(args))], want) {
			return true
		}
	}
	return false
}

func TestClosingACallsInputAgainDoesNothing(t *testing.T) {
	stdin := &closeCounter{}
	c := start(t, stdin, nil)
	for range 2 {
		if err := c.CloseInput(); err != nil {
			t.Fatal(err)
		}
	}
	if stdin.closed != 1 {
		t.Errorf("stdin closed %d times", stdin.closed)
	}
}

// start starts a call whose claude takes its stdin into stdin, and exits with
// what wait returns.
func start(t *testing.T, stdin io.WriteCloser, wait func() error) *Call {
	t.Helper()
	run := func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) { return stdin, wait, nil }
	dir := t.TempDir()
	c, err := New(Config{Run: run}).Start(agent.Spec{Output: filepath.Join(dir, "output"), Group: proc.Group{Name: "g", Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestSendReturnsTheUUIDItPutOnTheMessage(t *testing.T) {
	stdin := &keeper{}
	id, err := start(t, stdin, nil).Send("more")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(stdin.String()), "\n")
	var sent struct {
		UUID string `json:"uuid"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &sent); err != nil || id == "" || sent.UUID != id {
		t.Errorf("Send returned %q for the message %s", id, lines[len(lines)-1])
	}
}

func TestACallTakesNoMessageOnceItsInputIsClosed(t *testing.T) {
	c := start(t, &keeper{}, nil)
	if err := c.CloseInput(); err != nil {
		t.Fatal(err)
	}
	const closed = "the call's input is closed"
	if _, err := c.Send("late"); err == nil || err.Error() != closed {
		t.Errorf("sending: got %v, want %q", err, closed)
	}
	if err := c.Interrupt(); err == nil || err.Error() != closed {
		t.Errorf("interrupting: got %v, want %q", err, closed)
	}
}

// Claude Code exits 1 once an interrupted call's input closes, so Wait takes
// that exit as the call's own. Any other exit it passes on.
func TestWaitTakesOnlyAnInterruptedCallsExit1AsItsOwn(t *testing.T) {
	for _, tc := range []struct {
		name        string
		interrupted bool
		exit        exitStatus
		own         bool
	}{
		{"exit 1 after an interrupt", true, 1, true},
		{"exit 1 with no interrupt", false, 1, false},
		{"exit 2 after an interrupt", true, 2, false},
		{"ended by a signal after an interrupt", true, -1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := start(t, &keeper{}, func() error { return tc.exit })
			if tc.interrupted {
				if err := c.Interrupt(); err != nil {
					t.Fatal(err)
				}
			}
			want := error(tc.exit)
			if tc.own {
				want = nil
			}
			if err := c.Wait(); err != want {
				t.Errorf("got %v, want %v", err, want)
			}
		})
	}
}

// exitStatus is an error that reports an exit status, as *exec.ExitError does.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

// A call whose prompt can't be written is no call: Start closes its input and
// waits for claude to exit, so nothing is left running.
func TestStartWaitsForClaudeWhenThePromptCantBeWritten(t *testing.T) {
	waited := false
	run := func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) {
		return failingWriter{}, func() error { waited = true; return nil }, nil
	}
	dir := t.TempDir()
	_, err := New(Config{Run: run}).Start(agent.Spec{Output: filepath.Join(dir, "output"), Group: proc.Group{Name: "g", Dir: dir}})
	if err == nil || !waited {
		t.Errorf("got %v, waited for claude: %v", err, waited)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (failingWriter) Close() error              { return nil }

type closeCounter struct{ closed int }

func (*closeCounter) Write(b []byte) (int, error) { return len(b), nil }
func (c *closeCounter) Close() error              { c.closed++; return nil }

type keeper struct{ bytes.Buffer }

func (*keeper) Close() error { return nil }
