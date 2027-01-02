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

// A call may give one command up to 4 hours, whatever it waits for after a
// turn.
func TestEnvDropsCLAUDECODEAndSetsTheCallsLimits(t *testing.T) {
	base := []string{"HOME=/h", "CLAUDECODE=1", "CLAUDE_CODE_ENTRYPOINT=cli"}
	got := env(base, agent.Spec{BackgroundWait: 90 * time.Second})
	want := []string{"HOME=/h", "CLAUDE_CODE_ENTRYPOINT=cli", "CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS=90000", "BASH_MAX_TIMEOUT_MS=14400000"}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// At a ceiling of 0, Claude Code waits for background work as long as it takes.
func TestEnvWaitsForBackgroundWorkWithoutLimitWhenTheSpecHasNoWait(t *testing.T) {
	want := []string{"HOME=/h", "CLAUDE_CODE_PRINT_BG_WAIT_CEILING_MS=0", "BASH_MAX_TIMEOUT_MS=14400000"}
	if got := env([]string{"HOME=/h"}, agent.Spec{}); !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// Both the commands a call runs and Claude Code itself keep their temporary files in
// the spec's directory, over any that crew's own environment names, and Claude Code's
// file tools may use it.
func TestACallKeepsItsTemporaryFilesInTheSpecsDirectory(t *testing.T) {
	spec := agent.Spec{Session: "s", Dirs: []string{"/crew"}, Temp: "/disk/518"}
	cmd := exec.Command("claude")
	cmd.Env = env([]string{"TMPDIR=/tmp", "CLAUDE_CODE_TMPDIR=/mine"}, spec)
	for _, name := range []string{"TMPDIR", "CLAUDE_CODE_TMPDIR"} {
		var got []string
		for _, e := range cmd.Environ() {
			if value, ok := strings.CutPrefix(e, name+"="); ok {
				got = append(got, value)
			}
		}
		if !slices.Equal(got, []string{spec.Temp}) {
			t.Errorf("the call has %s %q, want %q", name, got, spec.Temp)
		}
	}
	if args := New(Config{}).args(spec, Options{}); !containsRun(args, []string{"--add-dir", "/crew", spec.Temp}) {
		t.Errorf("the call runs with %q, want its temp directory among those it may use", args)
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
		args := New(Config{}).args(agent.Spec{Session: "s", Resume: tc.resume}, Options{})
		if !containsRun(args, tc.want) || slices.Contains(args, "--session-id") && slices.Contains(args, "--resume") {
			t.Errorf("resume %v: got %q, want %q in it", tc.resume, args, tc.want)
		}
	}
}

// Each kind of call crew makes runs with its own role's options, and with no
// other role's: a worker's settings, say, never reach the summarizer. The
// values are each kind's options (the summary's, the gardener's and the misses
// agent's, a reviewer's, a worker's), with placeholder paths.
func TestEachCallRunsWithItsOwnRolesOptionsAndNoOthers(t *testing.T) {
	const reviewing, gardening, worker = `{"reviewer":1}`, `{"gardener":1}`, `{"worker":1}`
	config := Config{Roles: map[agent.Role]Options{
		agent.Summarizer:  {Model: "haiku", NoTools: true, NoMCP: true, SafeMode: true, Unsaved: true},
		agent.Gardener:    {Profile: "gardener", PermissionMode: "acceptEdits", DenyPrompts: true, Settings: gardening, MaxTurns: 400},
		agent.Misses:      {Profile: "misses", PermissionMode: "acceptEdits", DenyPrompts: true, Settings: gardening, MaxTurns: 400},
		agent.Reviewer:    {Profile: "reviewer", PermissionMode: "auto", DenyPrompts: true, Settings: reviewing},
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
		{agent.Gardener, []string{"/crew"}, []string{"--agent", "gardener", "--add-dir", "/crew",
			"--permission-mode", "acceptEdits", "--permission-prompts", "none", "--settings", gardening, "--max-turns", "400"}},
		{agent.Misses, []string{"/crew"}, []string{"--agent", "misses", "--add-dir", "/crew",
			"--permission-mode", "acceptEdits", "--permission-prompts", "none", "--settings", gardening, "--max-turns", "400"}},
		{agent.Reviewer, []string{"/logs", "/rubrics"}, []string{"--agent", "reviewer", "--add-dir", "/logs", "/rubrics",
			"--permission-mode", "auto", "--permission-prompts", "none", "--settings", reviewing}},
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
	_, err := New(config).Start(agent.Spec{Role: agent.Summarizer, Output: filepath.Join(t.TempDir(), "output"), Group: proc.Group{Name: "g"}})
	if want := "claude has no options for the role summarizer"; err == nil || err.Error() != want {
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
		got := New(Config{}).args(agent.Spec{Model: tc.spec}, Options{Model: tc.role})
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

func TestLightRunsOnTheModelTheConfigNames(t *testing.T) {
	args := New(Config{Light: "haiku"}).args(agent.Spec{Model: agent.Light}, Options{})
	if i := slices.Index(args, "--model"); i < 0 || args[i+1] != "haiku" {
		t.Errorf("got %q", args)
	}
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

// Wait closes claude's stdin once claude exits, as exec's does, so closing the
// input of a call that has exited finds it closed already.
func TestClosingTheInputOfACallThatHasExitedDoesNothing(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	c := start(t, w, w.Close)
	if err := c.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseInput(); err != nil {
		t.Errorf("closing the input of a call that has exited: %v", err)
	}
}

// start starts a call whose claude takes its stdin into stdin, and exits with
// what wait returns.
func start(t *testing.T, stdin io.WriteCloser, wait func() error) agent.Call {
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

// Claude Code exits 1 once it has refused a resume, so Wait takes that exit as
// the call's own. A resume that exits 1 for another reason has failed.
func TestWaitTakesARefusedResumesExit1AsItsOwn(t *testing.T) {
	refusal, err := os.ReadFile("testdata/resume-unknown/1.output")
	if err != nil {
		t.Fatal(err)
	}
	locked := `{"type":"result","subtype":"error_during_execution","is_error":true,"num_turns":0,` +
		`"session_id":"03a75248-ba2f-42c6-8fca-4a0dd7ee492f","errors":["Session is locked"]}` + "\n"
	for _, tc := range []struct {
		name   string
		output string
		exit   exitStatus
		own    bool
	}{
		{"exit 1 once it refused", string(refusal), 1, true},
		{"exit 2 once it refused", string(refusal), 2, false},
		{"exit 1 for another reason", locked, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := func(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
				_, err := io.WriteString(cmd.Stdout, tc.output)
				return &keeper{}, func() error { return tc.exit }, err
			}
			dir := t.TempDir()
			c, err := New(Config{Run: run}).Start(agent.Spec{Session: "03a75248-ba2f-42c6-8fca-4a0dd7ee492f", Resume: true,
				Output: filepath.Join(dir, "output"), Group: proc.Group{Name: "g", Dir: dir}})
			if err != nil {
				t.Fatal(err)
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

// A claude that exits before crew writes its prompt has still started a call:
// its input is closed, and Wait says how it exited.
func TestACallWhosePromptCantBeWrittenIsStartedAllTheSame(t *testing.T) {
	stdin := &failingWriter{}
	exit := exitStatus(1)
	run := func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) {
		return stdin, func() error { return exit }, nil
	}
	dir := t.TempDir()
	c, err := New(Config{Run: run}).Start(agent.Spec{Output: filepath.Join(dir, "output"), Group: proc.Group{Name: "g", Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if !stdin.closed {
		t.Error("its input wasn't closed")
	}
	if err := c.Wait(); err != exit {
		t.Errorf("Wait returned %v, want %v", err, exit)
	}
}

type failingWriter struct{ closed bool }

func (*failingWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (w *failingWriter) Close() error            { w.closed = true; return nil }

type closeCounter struct{ closed int }

func (*closeCounter) Write(b []byte) (int, error) { return len(b), nil }
func (c *closeCounter) Close() error              { c.closed++; return nil }

type keeper struct{ bytes.Buffer }

func (*keeper) Close() error { return nil }
