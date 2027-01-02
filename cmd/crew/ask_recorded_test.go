package main

// Asks a question crew puts to an agent, and has a recording of real Claude Code
// answer it, so a test can check what a prompt gets from the model crew runs it on.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude/recordings"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// askRecorded has ask put its one question to crew's agent, and the recording in
// dir answer it, once that holds what crew's own code sends today. remake lets
// it record a recording that doesn't. Its error is ask's, or says how the
// recording differs and how to record it.
func askRecorded(t *testing.T, dir string, ask func(c *Crew) error, remake bool) error {
	t.Helper()
	held, stale := recordings.ToJudge(dir)
	if stale.Why == "" {
		sent, askErr := replayQuestion(t, held[0], ask)
		stale.Why = recordings.FirstDifference(held, []recordings.Call{sent})
		// askErr counts only when the recording is current: a stale one answers
		// another question than ask's.
		if stale.Why == "" {
			return askErr
		}
	}
	record := func() error {
		onTheMachine(t)
		return recordQuestion(t, dir, realTools{}, ask)
	}
	held, err := recordings.Current(t, "./cmd/crew", dir, stale, record, remake)
	if err != nil {
		return err
	}
	_, err = replayQuestion(t, held[0], ask)
	return err
}

// replayQuestion has ask put its question with held's output as the answer. It
// returns what crew sent, and ask's error, or one that says held ran on another
// model than crew asked for.
func replayQuestion(t *testing.T, held recordings.Call, ask func(c *Crew) error) (recordings.Call, error) {
	t.Helper()
	output, err := os.ReadFile(held.Output)
	if err != nil {
		t.Fatal(err)
	}
	f := newFakes(t)
	f.claude.StreamSays = string(output)
	err = ask(&Crew{Home: t.TempDir(), tools: tools{toolset: f}})
	if len(f.claude.Prints) != 1 {
		t.Fatalf("crew asked %d questions, want 1: %v", len(f.claude.Prints), err)
	}
	args := append([]string{"claude"}, f.claude.Prints[0]...)
	if wrongModel := ranOnItsModel(held); wrongModel != nil {
		err = fmt.Errorf("%s: %w", held.Output, wrongModel)
	}
	return recordings.Call{Sent: recordings.Sent{
		Session: flagValue(args, "--session-id"), Scratch: t.TempDir(), Args: args, Stdin: []byte(f.claude.StreamHeard),
	}}, err
}

// recordQuestion has ask put its question to the claude that claude starts, real
// Claude Code but in the harness's own tests, and writes the call to dir. It
// writes nothing when ask fails, or when another model than the one asked for
// answered: replay would refuse that recording, and -record wouldn't remake it.
func recordQuestion(t *testing.T, dir string, claude toolset, ask func(c *Crew) error) error {
	return recordings.Make(dir, func(scratch string) ([]recordings.Call, error) {
		r := &recordingTools{toolset: claude, output: filepath.Join(scratch, "output")}
		if err := ask(&Crew{Home: t.TempDir(), tools: tools{toolset: r}}); err != nil {
			return nil, err
		}
		call := recordings.Call{Output: r.output, Sent: recordings.Sent{
			Session: flagValue(r.args, "--session-id"), Scratch: scratch, Args: r.args, Stdin: r.stdin.Bytes(),
		}}
		return []recordings.Call{call}, ranOnItsModel(call)
	})
}

// recordingTools are the tools they're given, and keep what crew sends the one call it
// starts, and the call's output.
type recordingTools struct {
	toolset
	output string // where to keep the output
	args   []string
	stdin  bytes.Buffer
}

// startInGroup starts a copy of cmd, which copies what crew writes on its way to
// claude. cmd.Stdin is the read end of cmd.StdinPipe, and starting cmd itself
// would close it here, before anything could be read from it.
func (r *recordingTools) startInGroup(cmd *exec.Cmd, g proc.Group, l limit) (running, error) {
	r.args = slices.Clone(proc.Unwrap(cmd.Args))
	// crew removes the output once it has its answer, but not this link to it.
	if err := os.Link(cmd.Stdout.(*os.File).Name(), r.output); err != nil {
		return nil, err
	}
	call := g.Command(r.args[0], r.args[1:]...)
	call.Env, call.Stdout, call.Stderr = cmd.Env, cmd.Stdout, cmd.Stderr
	call.Stdin = struct {
		io.Reader
		io.Closer // which exec ignores, and the fakes call
	}{io.TeeReader(cmd.Stdin, &r.stdin), cmd.Stdin.(io.Closer)}
	call.WaitDelay = time.Second // should claude exit with its input still open
	return r.toolset.startInGroup(call, g, l)
}

// ranOnItsModel says whether a recorded call ran on the model crew asked for.
func ranOnItsModel(held recordings.Call) error {
	lines, _, err := claudecode.ReadLines(held.Output, 0)
	if err != nil {
		return err
	}
	asked := flagValue(held.Args, "--model")
	for _, l := range lines {
		for model := range l.ModelUsage {
			if !strings.Contains(model, asked) {
				return fmt.Errorf("crew asked for the model %s, and the recording ran on %s", asked, model)
			}
		}
	}
	return nil
}

// cannedRecording records ask's question with a claude that answers SKIP on
// model, for a test of the harness: so it doesn't depend on a case's committed
// recording. It returns the recording's directory, and recordQuestion's error.
func cannedRecording(t *testing.T, model string, ask func(c *Crew) error) (string, error) {
	t.Helper()
	f := newFakes(t)
	f.claude.StreamSays = fmt.Sprintf(`{"type":"result","subtype":"success","is_error":false,`+
		`"structured_output":{"reason":"Nothing the check exercises changed.","decision":"SKIP"},"modelUsage":{%q:{"outputTokens":1}}}`+"\n", model)
	dir := filepath.Join(t.TempDir(), "canned")
	return dir, recordQuestion(t, dir, f, ask)
}

// A recording answers only the question it was made with.
func TestARecordedQuestionFailsOnceCrewAsksAnother(t *testing.T) {
	t.Parallel()
	jc := judgeCases[0]
	dir, err := cannedRecording(t, "claude-sonnet-5", jc.ask)
	if err != nil {
		t.Fatal(err)
	}
	jc.criterion = "An order of any size ships free."
	err = jc.judge(t, dir, false)
	for _, want := range []string{
		dir + ": ",
		"An order of any size ships free.",
		"go test ./cmd/crew -run '^TestARecordedQuestionFailsOnceCrewAsksAnother$' -record",
	} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v, want an error with %q", err, want)
		}
	}
}

// Recording finds the claude, the home and the account that go test ran with, which
// TestMain hides from every other test. ask stands in for the question, so no claude starts.
func TestAQuestionIsRecordedOnTheMachine(t *testing.T) {
	asked := errors.New("asked")
	err := askRecorded(t, filepath.Join(t.TempDir(), "none"), func(*Crew) error {
		for name, want := range map[string]string{"PATH": goTestPath, "HOME": goTestHome, "CLAUDE_CONFIG_DIR": goTestClaudeDir} {
			if got, set := os.LookupEnv(name); got != want || set != (want != "") {
				t.Errorf("%s is %q (set: %v), want go test's own, %q", name, got, set, want)
			}
		}
		return asked
	}, true)
	if !errors.Is(err, asked) {
		t.Errorf("got %v, want the question asked to record it", err)
	}
}

func TestARecordedQuestionFailsOnAnotherModelsAnswer(t *testing.T) {
	output := filepath.Join(t.TempDir(), "1.output")
	if err := os.WriteFile(output, []byte(`{"type":"result","modelUsage":{"claude-haiku-4-5":{"outputTokens":1}}}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := ranOnItsModel(recordings.Call{Output: output, Sent: recordings.Sent{Args: []string{"claude", "--model", "sonnet"}}})
	if want := "crew asked for the model sonnet, and the recording ran on claude-haiku-4-5"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// Replay would refuse such a recording and -record would leave it as it is, so
// it's never written.
func TestAnotherModelsAnswerIsNotRecorded(t *testing.T) {
	dir, err := cannedRecording(t, "claude-haiku-4-5", judgeCases[0].ask)
	if want := "crew asked for the model sonnet, and the recording ran on claude-haiku-4-5"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s was written: %v", dir, err)
	}
}
