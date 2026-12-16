package claude_test

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// record has the tests make each recording that's missing or out of date with
// real Claude Code, on Haiku, but for subagentOnSonnet's subagent. No test or
// suite passes it (CLAUDE.md): a test whose recording needs making fails, and
// says how.
var record = flag.Bool("record", false, "record, with real Claude Code on Haiku (and one subagent on Sonnet), each case whose recording is missing or out of date")

// pkg is this package, from the repo's root, for the command that records a
// case.
const pkg = "./cmd/crew/agent/claude"

// recorded is rc's recordings, once they hold what crew sends rc's calls
// today. With -record, any that's missing or out of date is made with real
// Claude Code; without it, such a recording fails t, with the command that
// records it.
func recorded(t *testing.T, rc recordedCase) []recording {
	t.Helper()
	rs, err := rc.current(t, *record, startClaude)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// A recordable is calls of real Claude Code that a recording holds: a
// recordedCase, or one of the Contract's checks (contractCase).
type recordable interface {
	recordingDir() string
	// stale says why the recording isn't current: "" when it is.
	stale(t *testing.T) string
	// record makes the recording, with run in claude's place.
	record(run claude.Runner) error
}

func (rc recordedCase) recordingDir() string { return rc.dir }

// current is rc's recordings (current), once check has passed rc.
func (rc recordedCase) current(t *testing.T, remake bool, run claude.Runner) ([]recording, error) {
	if err := rc.check(root); err != nil {
		return nil, err
	}
	return current(t, rc, remake, run)
}

// current is c's recordings, made again with run in claude's place when
// remake is set and they're missing or out of date (stale). run starts with
// none of the environment's CLAUDE* variables but the account's
// (withoutSession). Its error names the command that records c: t's test,
// with -record.
func current(t *testing.T, c recordable, remake bool, run claude.Runner) ([]recording, error) {
	dir := c.recordingDir()
	if why := c.stale(t); why != "" {
		if !remake {
			return nil, fmt.Errorf("%s %s\nRecord it, from the repo's root, with:\n\tgo test %s -run '^%s$' -record", dir, why, pkg, t.Name())
		}
		withoutSession(t)
		if err := c.record(run); err != nil {
			return nil, fmt.Errorf("recording %s: %w", dir, err)
		}
	}
	return readRecordings(dir)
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

// A case that would run on another model is refused before anything starts
// or is written.
func TestCurrentRefusesAModelOtherThanHaiku(t *testing.T) {
	rc := aCase(t)
	rc.model = "sonnet"
	_, err := rc.current(t, true, notStarted(t))
	if want := rc.dir + ` runs on "sonnet": recordings run on Haiku only`; err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	if _, err := os.Stat(rc.dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s was written: %v", rc.dir, err)
	}
}

func TestAMissingRecordingFailsWithTheCommandThatRecordsIt(t *testing.T) {
	rc := aCase(t)
	_, err := rc.current(t, false, notStarted(t))
	want := rc.dir + " has no recording\nRecord it, from the repo's root, with:\n" +
		"\tgo test ./cmd/crew/agent/claude -run '^TestAMissingRecordingFailsWithTheCommandThatRecordsIt$' -record"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// The message is what crew sends the call now and what the recording holds.
func TestAnOutOfDateRecordingFailsWithWhatCrewNowSends(t *testing.T) {
	rc := aCase(t)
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
	rc := aCase(t)
	if _, err := rc.current(t, true, endsItsTurn(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.current(t, false, notStarted(t)); err != nil {
		t.Errorf("not recorded: %v", err)
	}
}

func TestRecordRemakesAnOutOfDateRecording(t *testing.T) {
	rc := aCase(t)
	if err := rc.record(endsItsTurn(t)); err != nil {
		t.Fatal(err)
	}
	rc.calls[0].prompt = "q"
	if _, err := rc.current(t, true, endsItsTurn(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := rc.current(t, false, notStarted(t)); err != nil {
		t.Errorf("not recorded again: %v", err)
	}
}

// Claude Code loads the profiles a call runs as from its directory's
// .claude/agents, so the role's and the subagent's are there as agents/ has
// them.
func TestRecordGivesTheCallItsRoleAndSubagentProfiles(t *testing.T) {
	rc := aCase(t)
	rc.subagent = agent.Observer
	ends := endsItsTurn(t)
	err := rc.record(func(cmd *exec.Cmd, g proc.Group) (io.WriteCloser, func() error, error) {
		for _, name := range []agent.Role{rc.role, rc.subagent} {
			want, err := os.ReadFile(filepath.Join(root, "agents", string(name)+".md"))
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(filepath.Join(cmd.Dir, ".claude", "agents", string(name)+".md")); err != nil || string(got) != string(want) {
				t.Errorf("the call's %s profile: %v, %d bytes, want agents/%s.md's %d", name, err, len(got), name, len(want))
			}
		}
		return ends(cmd, g)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRecordLeavesACurrentRecordingAlone(t *testing.T) {
	rc := aCase(t)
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
	var env []string
	aCase(t).current(t, true, func(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
		env = cmd.Env
		return nil, nil, errors.New("not started")
	})
	for _, e := range []string{"CLAUDE_CONFIG_DIR=/config", "CLAUDE_CODE_OAUTH_TOKEN=token"} {
		if !slices.Contains(env, e) {
			t.Errorf("claude's environment lacks %s", e)
		}
	}
	if slices.Contains(env, "CLAUDE_CODE_SESSION_ID=session") {
		t.Error("claude's environment has the session's CLAUDE_CODE_SESSION_ID")
	}
}

// aCase is a case of one call, with nothing recorded yet.
func aCase(t *testing.T) recordedCase {
	return recordedCase{dir: filepath.Join(t.TempDir(), "c"), role: agent.Implementer, model: "haiku", calls: []callCase{{prompt: "p"}}}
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
