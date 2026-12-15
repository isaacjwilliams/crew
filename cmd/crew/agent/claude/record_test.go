package claude_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// record has the tests make each recording that's missing or out of date with
// real Claude Code, on Haiku. No test or suite passes it (CLAUDE.md): a test
// whose recording needs making fails, and says how.
var record = flag.Bool("record", false, "record, with real Claude Code on Haiku, each case whose recording is missing or out of date")

// root is the repo's root, from this package's directory, where go test runs
// its tests.
const root = "../../../.."

// pkg is this package, from the repo's root, for the command that records a
// case.
const pkg = "./cmd/crew/agent/claude"

// callLimit is how long a recorded call may take before it's given up on.
const callLimit = 3 * time.Minute

// recorded is rc's recordings, once they hold what crew sends rc's calls
// today. With -record, any that's missing or out of date is made with real
// Claude Code, which starts with none of the environment's CLAUDE* variables
// but the account's (withoutSession); without it, such a recording fails t,
// with the command that records it.
func recorded(t *testing.T, rc recordedCase) []recording {
	t.Helper()
	if *record {
		withoutSession(t)
	}
	rs, err := rc.current(t, *record, startClaude)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// current is rc's recordings, made again with run in claude's place when
// record is set and they're missing or out of date (stale). It refuses a case
// that check refuses before it looks at the recordings. Its error names the
// command that records rc: t's test, with -record.
func (rc recordedCase) current(t *testing.T, record bool, run claude.Runner) ([]recording, error) {
	if err := rc.check(root); err != nil {
		return nil, err
	}
	if why := rc.stale(t); why != "" {
		if !record {
			return nil, fmt.Errorf("%s %s\nRecord it, from the repo's root, with:\n\tgo test %s -run '^%s$' -record", rc.dir, why, pkg, t.Name())
		}
		if err := rc.record(run); err != nil {
			return nil, fmt.Errorf("recording %s: %w", rc.dir, err)
		}
	}
	return readRecordings(rc.dir)
}

// withoutSession unsets the environment's CLAUDE* variables until t ends,
// but for the account's, so claude starts as crew's tick would start it, not
// as part of the Claude Code session go test may run in: that session's
// variables would carry its settings into the calls, and so into the
// recordings.
func withoutSession(t *testing.T) {
	for _, e := range os.Environ() {
		if name, value, _ := strings.Cut(e, "="); strings.HasPrefix(name, "CLAUDE") && !slices.Contains(account, name) {
			t.Setenv(name, value) // which puts it back once t ends
			os.Unsetenv(name)
		}
	}
}

// account are the CLAUDE* variables that choose the account Claude Code runs
// as: its config directory and a login token.
var account = []string{"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN"}

// startClaude starts the real claude.
func startClaude(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return stdin, cmd.Wait, nil
}

// A call is what a recording holds of one call, besides its stdin and output.
type call struct {
	Session string   `json:"session"`
	Scratch string   `json:"scratch"` // the directory the case ran in
	Args    []string `json:"args"`    // the command line, as the call's group was given it
	Exit    int      `json:"exit"`    // claude's exit status
}

// record runs rc's calls in a scratch directory, with run in claude's place,
// and writes them to rc.dir, in place of what it held: for each call, the
// command line (n.json), what crew wrote to stdin (n.stdin) and the call's
// output file (n.output), with Claude Code's stderr in it as crew gets it,
// less what tells of the account (public). It writes nothing unless every
// call ran to the end of its turn and nothing it would write names this
// machine's home directory.
func (rc recordedCase) record(run claude.Runner) error {
	scratch, err := os.MkdirTemp("", "crew-record-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	if err := prepare(scratch, rc.role); err != nil {
		return err
	}
	calls, err := rc.run(scratch, func(int) claude.Runner { return run })
	if err != nil {
		return err
	}
	var files []file
	for i, c := range calls {
		recorded, err := json.MarshalIndent(c.call, "", "  ")
		if err != nil {
			return err
		}
		output, err := os.ReadFile(c.output)
		if err != nil {
			return err
		}
		if output, err = public(output); err != nil {
			return err
		}
		n := fmt.Sprint(i + 1)
		files = append(files, file{n + ".json", append(recorded, '\n')}, file{n + ".output", output}, file{n + ".stdin", c.stdin})
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	for _, f := range files {
		if bytes.Contains(f.data, []byte(home)) {
			return fmt.Errorf("%s names the home directory, %s", f.name, home)
		}
	}
	return write(rc.dir, files)
}

// prepare makes the scratch directory a case runs in: a work directory that
// holds role's profile, copied from agents/, and wait.log, and a directory to
// add to the call's. wait.log is for the cases that run a long command:
// Claude Code refuses a foreground sleep, so they tail it.
func prepare(scratch string, role agent.Role) error {
	agents := filepath.Join(scratch, "work", ".claude", "agents")
	if err := os.MkdirAll(agents, 0o755); err != nil {
		return err
	}
	if err := os.Mkdir(filepath.Join(scratch, "home"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(scratch, "work", "wait.log"), nil, 0o644); err != nil {
		return err
	}
	profile, err := os.ReadFile(filepath.Join(root, "agents", string(role)+".md"))
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(agents, string(role)+".md"), profile, 0o644)
}

// run runs rc's calls, in one session, in scratch, each with the runner
// claudeFor gives it in claude's place, and returns what crew sent each and
// where its output went.
func (rc recordedCase) run(scratch string, claudeFor func(call int) claude.Runner) ([]recording, error) {
	session := agent.NewUUID()
	var calls []recording
	for i := range rc.calls {
		spec := rc.spec(i, session, scratch)
		c := &capture{run: claudeFor(i)}
		if err := steer(claude.New(claude.Config{Run: c.start, Flags: flags}), spec, rc.calls[i].steps); err != nil {
			return nil, fmt.Errorf("call %d: %w", i+1, err)
		}
		calls = append(calls, recording{
			sent:   sent{call: call{Session: session, Scratch: scratch, Args: c.args, Exit: c.exit}, stdin: c.stdin.Bytes()},
			output: spec.Output,
		})
	}
	return calls, nil
}

// A file is one file of a recording.
type file struct {
	name string
	data []byte
}

// write puts files in dir, in place of what it held.
func write(dir string, files []file) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f.name), f.data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// accountFields are what Claude Code puts on a line about the account or the
// machine, not the call: when the login expires, on each result line, and a
// socket under /run/user/<uid>, on each init line.
var accountFields = []string{"credential_expires_at", "messaging_socket_path"}

var accountField = regexp.MustCompile(`,"(` + strings.Join(accountFields, "|") + `)":"(?:[^"\\]|\\.)*"`)

// public is a call's output without what tells of the account or the machine
// that made it: rate_limit_event lines, which report the account's usage, and
// accountFields. It refuses output still naming either once they're taken
// out, as it would if Claude Code wrote them some other way.
func public(output []byte) ([]byte, error) {
	var kept []byte
	for _, line := range bytes.SplitAfter(output, []byte("\n")) {
		var l claude.Line
		if json.Unmarshal(line, &l) == nil && l.Type == "rate_limit_event" {
			continue
		}
		kept = append(kept, accountField.ReplaceAll(line, nil)...)
	}
	for _, s := range append([]string{"rate_limit_event"}, accountFields...) {
		if bytes.Contains(kept, []byte(s)) {
			return nil, fmt.Errorf("the output still names %s once it's taken out: Claude Code must write it some other way now", s)
		}
	}
	return kept, nil
}

// steer starts spec's call, takes each of steps as its trigger shows in the
// call's output, then closes its input once the next turn has ended, and
// waits for the call to exit. A call that takes longer than callLimit has its
// group ended.
func steer(a *claude.Agent, spec agent.Spec, steps []step) error {
	c, err := a.Start(spec)
	if err != nil {
		return err
	}
	var offset int64
	closed := false
	follow := func() error {
		lines, next, err := claude.ReadLines(spec.Output, offset)
		offset = next
		for _, l := range lines {
			switch {
			case len(steps) > 0 && steps[0].when.shows(l):
				if err := steps[0].do(c); err != nil {
					return err
				}
				steps = steps[1:]
			// A step taken at a turn's end starts another turn, so the input
			// closes at the end of the turn after the last step's.
			case len(steps) == 0 && !closed && turnEnds.shows(l):
				closed = true
				if err := c.CloseInput(); err != nil {
					return err
				}
			}
		}
		return err
	}
	exited := make(chan error, 1)
	go func() { exited <- c.Wait() }()
	giveUp := time.After(callLimit)
	poll := time.NewTicker(200 * time.Millisecond)
	defer poll.Stop()
	for {
		select {
		case err := <-exited:
			if followErr := follow(); followErr != nil { // what it wrote before it exited
				return followErr
			}
			if err == nil && len(steps) > 0 {
				err = fmt.Errorf("it exited with %d of its steps not taken", len(steps))
			} else if err == nil && !closed {
				err = errors.New("it exited before its turn ended")
			}
			if err != nil {
				return fmt.Errorf("%w; its output ends:\n%s", err, tail(spec.Output))
			}
			return nil
		case <-giveUp:
			spec.Group.End(5 * time.Second)
			return fmt.Errorf("it took longer than %s; its output ends:\n%s", callLimit, tail(spec.Output))
		case <-poll.C:
			if err := follow(); err != nil {
				return err
			}
		}
	}
}

// capture is a runner that starts claude with run, and keeps its command
// line, what's written to its stdin and its exit status.
type capture struct {
	run   claude.Runner
	args  []string
	stdin bytes.Buffer
	exit  int
}

func (c *capture) start(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
	c.args = proc.Unwrap(cmd.Args)
	stdin, wait, err := c.run(cmd, g)
	if err != nil {
		return nil, nil, err
	}
	return tee{stdin, &c.stdin}, func() error {
		err := wait()
		var exit interface{ ExitCode() int } // as *exec.ExitError has
		if errors.As(err, &exit) {
			c.exit = exit.ExitCode()
		}
		return err
	}, nil
}

// tee writes to the call's stdin, and keeps what it wrote.
type tee struct {
	io.WriteCloser
	kept *bytes.Buffer
}

func (t tee) Write(b []byte) (int, error) {
	t.kept.Write(b)
	return t.WriteCloser.Write(b)
}

// tail is the end of a call's output, for an error to show.
func tail(output string) string {
	b, _ := os.ReadFile(output)
	return string(b[max(0, len(b)-2000):])
}

// A case that would run on another model is refused before anything starts
// or is written.
func TestCurrentRefusesAModelOtherThanHaiku(t *testing.T) {
	rc := recordedCase{dir: filepath.Join(t.TempDir(), "c"), role: agent.Implementer, model: "sonnet", calls: []callCase{{}}}
	_, err := rc.current(t, true, notStarted(t))
	if want := rc.dir + ` runs on "sonnet": recordings run on Haiku only`; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	if _, err := os.Stat(rc.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s was written: %v", rc.dir, err)
	}
}

func TestAMissingRecordingFailsWithTheCommandThatRecordsIt(t *testing.T) {
	rc := recordedCase{dir: filepath.Join(t.TempDir(), "c"), role: agent.Implementer, model: "haiku", calls: []callCase{{prompt: "p"}}}
	_, err := rc.current(t, false, notStarted(t))
	want := rc.dir + " has no recording\nRecord it, from the repo's root, with:\n" +
		"\tgo test ./cmd/crew/agent/claude -run '^TestAMissingRecordingFailsWithTheCommandThatRecordsIt$' -record"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// The message is what crew sends the call now and what the recording holds.
func TestAnOutOfDateRecordingFailsWithWhatCrewNowSends(t *testing.T) {
	rc := recordedCase{dir: filepath.Join(t.TempDir(), "c"), role: agent.Implementer, model: "haiku", calls: []callCase{{prompt: "p"}}}
	if err := rc.record(endsItsTurn(t)); err != nil {
		t.Fatal(err)
	}
	rc.calls[0].prompt = "q"
	_, err := rc.current(t, false, notStarted(t))
	want := rc.dir + " is out of date: crew sends call 1 a different stdin\n" +
		`     now: {"type":"user","message":{"role":"user","content":"q"}}` + "\n" +
		`recorded: {"type":"user","message":{"role":"user","content":"p"}}` + "\n" +
		"Record it, from the repo's root, with:\n" +
		"\tgo test ./cmd/crew/agent/claude -run '^TestAnOutOfDateRecordingFailsWithWhatCrewNowSends$' -record"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

func TestRecordMakesAMissingRecording(t *testing.T) {
	rc := recordedCase{dir: filepath.Join(t.TempDir(), "c"), role: agent.Implementer, model: "haiku", calls: []callCase{{prompt: "p"}}}
	if _, err := rc.current(t, true, endsItsTurn(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.current(t, false, notStarted(t)); err != nil {
		t.Errorf("not recorded: %v", err)
	}
}

func TestRecordLeavesACurrentRecordingAlone(t *testing.T) {
	rc := recordedCase{dir: filepath.Join(t.TempDir(), "c"), role: agent.Implementer, model: "haiku", calls: []callCase{{prompt: "p"}}}
	if err := rc.record(endsItsTurn(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.current(t, true, notStarted(t)); err != nil {
		t.Error(err)
	}
}

// claude starts with the account go test runs as, and without what the
// Claude Code session it may run in set.
func TestClaudeStartsWithTheAccountAndNotTheSession(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/config")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "token")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "session")
	withoutSession(t)
	var env []string
	claude.New(claude.Config{Run: func(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
		env = cmd.Env
		return nil, nil, errors.New("not started")
	}}).Start(agent.Spec{Output: filepath.Join(t.TempDir(), "output")})
	for _, e := range []string{"CLAUDE_CONFIG_DIR=/config", "CLAUDE_CODE_OAUTH_TOKEN=token"} {
		if !slices.Contains(env, e) {
			t.Errorf("claude's environment lacks %s", e)
		}
	}
	if slices.Contains(env, "CLAUDE_CODE_SESSION_ID=session") {
		t.Error("claude's environment has the session's CLAUDE_CODE_SESSION_ID")
	}
}

// notStarted stands in for a claude that mustn't start.
func notStarted(t *testing.T) claude.Runner {
	return func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) {
		t.Fatal("started claude")
		return nil, nil, nil
	}
}

// endsItsTurn stands in for a claude whose call ends its turn at once.
func endsItsTurn(t *testing.T) claude.Runner {
	output := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(output, []byte(`{"type":"result","terminal_reason":"completed"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return replayer{output: output}.run
}

func TestPublicTakesOutTheAccountsUsageAndDetails(t *testing.T) {
	output := `{"type":"system","subtype":"init","session_id":"s","messaging_socket_path":"/run/user/1000/cc-socks/1.sock","view_mode":"default"}
{"type":"rate_limit_event","rate_limit_info":{"utilization":0.89,"isUsingOverage":false},"session_id":"s"}
{"type":"result","terminal_reason":"completed","credential_expires_at":"2027-01-13T11:32:38.133Z","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	want := `{"type":"system","subtype":"init","session_id":"s","view_mode":"default"}
{"type":"result","terminal_reason":"completed","written_at":"2026-12-14T23:08:01.652Z"}
Error: a line of stderr
`
	got, err := public([]byte(output))
	if err != nil || string(got) != want {
		t.Errorf("got %v:\n%s\nwant:\n%s", err, got, want)
	}
}

// Should Claude Code write one of them some other way, the recording isn't
// written at all.
func TestPublicRefusesWhatItCantTakeOut(t *testing.T) {
	_, err := public([]byte(`{"type":"result","credential_expires_at":null}` + "\n"))
	if want := "the output still names credential_expires_at once it's taken out: Claude Code must write it some other way now"; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}
