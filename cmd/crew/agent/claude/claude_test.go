package claude

import (
	"bytes"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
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

func TestLightRunsOnSonnet(t *testing.T) {
	args := New(Config{}).args(agent.Spec{Model: agent.Light})
	if i := slices.Index(args, "--model"); i < 0 || args[i+1] != "sonnet" {
		t.Errorf("got %q", args)
	}
}

func TestACallTakesNoMessageOnceItsInputIsClosed(t *testing.T) {
	var stdin bytes.Buffer
	run := func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) {
		return nopCloser{&stdin}, func() error { return nil }, nil
	}
	dir := t.TempDir()
	c, err := New(Config{Run: run}).Start(agent.Spec{Output: filepath.Join(dir, "output"), Group: proc.Group{Name: "g", Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CloseInput(); err != nil {
		t.Fatal(err)
	}
	if err := c.CloseInput(); err != nil {
		t.Errorf("closing it again: %v", err)
	}
	if _, err := c.Send("late"); err == nil || err.Error() != "the call's input is closed" {
		t.Errorf("sending: got %v", err)
	}
	if err := c.Interrupt(); err == nil {
		t.Error("interrupting: no error")
	}
}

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

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }
