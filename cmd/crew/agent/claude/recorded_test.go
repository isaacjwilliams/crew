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
	"time"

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

// current is rc's recordings, as the current below gives them. It refuses a
// case that check refuses before it looks at the recordings.
func (rc recordedCase) current(t *testing.T, remake bool, run claude.Runner) ([]recording, error) {
	if err := rc.check(root); err != nil {
		return nil, err
	}
	return current(t, rc.dir, rc.stale(t), rc.record, remake, run)
}

// current is the recordings in dir. stale says why they aren't current. When
// they aren't and remake is set, record makes them again, with run in claude's
// place. run starts with none of the environment's CLAUDE* variables but the
// account's (withoutSession). Without remake, the error names the command that
// records them: t's test, with -record.
func current(t *testing.T, dir string, stale staleness, record func(run claude.Runner) error, remake bool, run claude.Runner) ([]recording, error) {
	if stale.why != "" {
		if !remake {
			advice := "Record it"
			if stale.inDoubt {
				advice = "Either the recording is out of date, or crew misread the output. If the recording is out of date, record it"
			}
			return nil, fmt.Errorf("%s %s\n%s, from the repo's root, with:\n\tgo test %s -run '^%s$' -record", dir, stale.why, advice, pkg, t.Name())
		}
		withoutSession(t)
		if err := record(run); err != nil {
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

// A failure in doubt leads with what failed, and offers the command that
// records for one of its two causes only. -record still records it again.
func TestAFailureInDoubtGivesAnOutOfDateRecordingAsOneCause(t *testing.T) {
	doubt := staleness{why: "failed", inDoubt: true}
	recording := false
	record := func(claude.Runner) error { recording = true; return nil }
	_, err := current(t, "c", doubt, record, false, notStarted(t))
	want := "c failed\nEither the recording is out of date, or crew misread the output. " +
		"If the recording is out of date, record it, from the repo's root, with:\n" +
		"\tgo test ./cmd/crew/agent/claude -run '^TestAFailureInDoubtGivesAnOutOfDateRecordingAsOneCause$' -record"
	if err == nil || err.Error() != want || recording {
		t.Errorf("got %v (recorded: %v), want %q", err, recording, want)
	}
	if _, err := current(t, t.TempDir(), doubt, record, true, notStarted(t)); err != nil || !recording {
		t.Errorf("got %v (recorded: %v), want it recorded again", err, recording)
	}
}

// A replay crew can't follow to its end leaves the cause in doubt, unless crew
// sent what the recording doesn't hold.
func TestAReplayThatFailsIsInDoubtUnlessCrewSentWhatIsUnrecorded(t *testing.T) {
	// The recording's one turn starts no command.
	never := step{when: commandRuns, do: send("more")}
	const timedOut = "call 1: it took longer than 100ms"
	for _, tc := range []struct {
		name    string
		change  func(*recordedCase)
		starts  string
		inDoubt bool
	}{
		{"a step whose trigger never shows", func(rc *recordedCase) { rc.calls[0].steps = []step{never} },
			"failed to replay: " + timedOut, true},
		{"a changed prompt too", func(rc *recordedCase) { rc.calls[0].prompt, rc.calls[0].steps = "q", []step{never} },
			"is out of date: crew sends call 1 a different stdin", false},
		{"a step sends a message the recording lacks", func(rc *recordedCase) { rc.calls[0].steps = []step{{when: turnEnds, do: send("more")}} },
			"is out of date: crew sends call 1 a different stdin", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Two calls: the replay fails on the first, and never starts the second.
			rc := aCase(t)
			rc.calls = append(rc.calls, callCase{resume: true, prompt: "again"})
			if err := rc.record(endsItsTurn(t)); err != nil {
				t.Fatal(err)
			}
			rc.limit = 100 * time.Millisecond
			tc.change(&rc)
			got := rc.stale(t)
			if got.inDoubt != tc.inDoubt || !strings.HasPrefix(got.why, tc.starts) || !strings.Contains(got.why, timedOut) {
				t.Errorf("got %+v, want it to start %q, say %q, and be in doubt: %v", got, tc.starts, timedOut, tc.inDoubt)
			}
		})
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
	return inputReplay{output: output}.run
}

// Only go test -race can fail this one: it reads a capture while its call's
// Wait sets the exit status, as run does after a call steer gave up on.
func TestACaptureCanBeReadWhileItsCallIsStillExiting(t *testing.T) {
	c := &capture{run: func(*exec.Cmd, proc.Group) (io.WriteCloser, func() error, error) {
		return nil, func() error { return claude.ExitStatus(1) }, nil
	}}
	output, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	cmd := exec.Command("claude")
	cmd.Stdout = output
	_, wait, err := c.start(cmd, proc.Group{})
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan error)
	go func() { waited <- wait() }()
	c.recording("", "")
	<-waited
}
