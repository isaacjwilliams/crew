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
	"strconv"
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
	rs, err := rc.current(t, *record, playClaude)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// current is rc's recordings, as the current below gives them. It refuses a
// case that check refuses before it looks at the recordings.
func (rc recordedCase) current(t *testing.T, remake bool, play func() player) ([]recording, error) {
	if err := rc.check(root); err != nil {
		return nil, err
	}
	return current(t, rc.dir, rc.stale(t), rc.record, remake, play)
}

// current is the recordings in dir. stale says why they aren't current. When
// they aren't and remake is set, record makes them again, with run in claude's
// place. run starts with none of the environment's CLAUDE* variables but the
// account's (withoutSession). Without remake, the error says why, and names the
// command that records them: t's test, with -record.
func current[P any](t *testing.T, dir string, stale staleness, record func(P) error, remake bool, play P) ([]recording, error) {
	if stale.why != "" {
		if !remake {
			advice := "If that's intended, record it again"
			if stale.missing {
				advice = "Record it"
			}
			return nil, fmt.Errorf("%s: %s\n%s, from the repo's root, with:\n  go test %s -run '^%s$' -record", dir, stale.why, advice, pkg, t.Name())
		}
		withoutSession(t)
		if err := record(play); err != nil {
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
	want := rc.dir + ": has no recording\nRecord it, from the repo's root, with:\n" +
		"  go test ./cmd/crew/agent/claude -run '^TestAMissingRecordingFailsWithTheCommandThatRecordsIt$' -record"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// The message is what differs in what crew now sends the call, and the command
// that records it again, for when the difference is meant.
func TestARecordingThatDiffersFailsWithWhatDiffersAndTheCommandThatRecordsIt(t *testing.T) {
	rc := aCase(t)
	if err := rc.record(endsItsTurn(t)); err != nil {
		t.Fatal(err)
	}
	rc.calls[0].prompt = "q"
	_, err := rc.current(t, false, notStarted(t))
	want := rc.dir + ": crew's messages to claude in call 1 differ from the recording\n  changed:\n" +
		`    recorded: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"p\"}}\n"` + "\n" +
		`         now: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"q\"}}\n"` + "\n" +
		"If that's intended, record it again, from the repo's root, with:\n" +
		"  go test ./cmd/crew/agent/claude -run '^TestARecordingThatDiffersFailsWithWhatDiffersAndTheCommandThatRecordsIt$' -record"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// A replay that can't be followed to its end says what it was waiting for, and
// what differs in what crew sent. Replayed, it doesn't show the output the
// recording holds.
func TestAReplayThatFailsSaysWhatItWaitedForAndWhatWasNotSent(t *testing.T) {
	// The recording's one turn starts no command.
	never := step{when: commandRuns, do: send("more")}
	const waited = "call 1: it took longer than 100ms, waiting for a command to start running, for step 1 of 1"
	for _, tc := range []struct {
		name   string
		change func(*recordedCase)
		want   string
	}{
		{"a step whose trigger never shows", func(rc *recordedCase) { rc.calls[0].steps = []step{never} },
			"replaying it failed: " + waited},
		{"a changed prompt too", func(rc *recordedCase) { rc.calls[0].prompt, rc.calls[0].steps = "q", []step{never} },
			"crew's messages to claude in call 1 differ from the recording\n  changed:\n" +
				`    recorded: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"p\"}}\n"` + "\n" +
				`         now: "{\"type\":\"user\",\"message\":{\"role\":\"user\",\"content\":\"q\"}}\n"` + "\n" +
				"Replaying it failed: " + waited},
		{"a step sends a message the recording lacks", func(rc *recordedCase) { rc.calls[0].steps = []step{{when: turnEnds, do: send("more")}} },
			"crew's messages to claude in call 1 differ from the recording\n  added: " +
				strconv.Quote(`{"type":"user","uuid":"<id>","message":{"role":"user","content":"more"}}`+"\n") +
				"\nReplaying it failed: call 1: it took longer than 100ms, waiting for a turn to end, to close its input"},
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
			if got := rc.stale(t); got.why != tc.want || got.missing {
				t.Errorf("got %+v, want %q", got, tc.want)
			}
		})
	}
}

// A call a step cut has had its input closed, so what a timeout then waits for
// is its exit.
func TestACutCallThatNeverExitsFailsSayingItWaitedForTheExit(t *testing.T) {
	never := &neverExits{exit: make(chan struct{})}
	t.Cleanup(func() { close(never.exit) })
	rc := aCase(t)
	rc.calls[0].steps = []step{{when: turnEnds, cut: true}}
	rc.limit = 100 * time.Millisecond
	_, err := rc.run(t.TempDir(), func(int) player { return never })
	const want = "call 1: it took longer than 100ms, waiting for the call to exit, its input closed"
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// neverExits stands in for a claude whose call ends its turn, and then never
// exits, even once its input closes: it exits only once exit closes.
type neverExits struct {
	exit chan struct{}
	standIn
}

func (p *neverExits) start(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	_, err := io.WriteString(cmd.Stdout, `{"type":"result","terminal_reason":"completed"}`+"\n")
	p.startWaiting() // for good
	return nopWriteCloser{}, func() error { <-p.exit; return nil }, err
}

// nopWriteCloser is the stdin of a call that takes in nothing and closes at once.
type nopWriteCloser struct{}

func (nopWriteCloser) Write(b []byte) (int, error) { return len(b), nil }
func (nopWriteCloser) Close() error                { return nil }

// A recording that fails shows how Claude Code's output ended, since the
// scratch directory it was written in is removed.
func TestARecordingThatFailsShowsHowTheOutputEnded(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	const written = `{"type":"assistant","message":{"content":[]}}` + "\n"
	if err := os.WriteFile(output, []byte(written), 0o644); err != nil {
		t.Fatal(err)
	}
	rc := aCase(t)
	rc.limit = 100 * time.Millisecond
	err := rc.record(func() player { return &inputReplay{output: output} })
	const want = "call 1: it took longer than 100ms, waiting for a turn to end, to close its input; its output ends:\n" + written
	if err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
}

// A replay's result doesn't hang on when its output is written: one whose
// output ends after longer than the call's limit is followed to the end of its
// turn, and sent what one written at once is sent.
func TestAReplayWrittenSlowlyEndsAsOneWrittenAtOnce(t *testing.T) {
	output := filepath.Join(t.TempDir(), "output")
	const written = `{"type":"assistant","message":{"content":[]}}` + "\n" +
		`{"type":"result","terminal_reason":"completed"}` + "\n"
	if err := os.WriteFile(output, []byte(written), 0o644); err != nil {
		t.Fatal(err)
	}
	rc := aCase(t)
	rc.limit = 100 * time.Millisecond
	replay := func(pause time.Duration) []recording {
		calls, err := rc.run(t.TempDir(), func(int) player { return &inputReplay{output: output, pause: pause} })
		if err != nil {
			t.Fatalf("with a pause of %s: %v", pause, err)
		}
		return calls
	}
	if d := firstDifference(replay(0), replay(300*time.Millisecond)); d != "" {
		t.Error(d)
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
	started := false
	rc.record(func() player {
		return notStarting(func(cmd *exec.Cmd) error {
			started = true
			for _, name := range []agent.Role{rc.role, rc.subagent} {
				want, err := os.ReadFile(filepath.Join(root, "agents", string(name)+".md"))
				if err != nil {
					t.Fatal(err)
				}
				if got, err := os.ReadFile(filepath.Join(cmd.Dir, ".claude", "agents", string(name)+".md")); err != nil || string(got) != string(want) {
					t.Errorf("the call's %s profile: %v, %d bytes, want agents/%s.md's %d", name, err, len(got), name, len(want))
				}
			}
			return errors.New("not started")
		})
	})
	if !started {
		t.Error("claude wasn't started")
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
	aCase(t).current(t, true, func() player {
		return notStarting(func(cmd *exec.Cmd) error {
			env = cmd.Env
			return errors.New("not started")
		})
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

// notStarting stands in for a claude that doesn't start, for the reason it
// gives each call's command, which mustn't be nil. Since no call starts, steer
// never looks at one or ends it.
type notStarting func(cmd *exec.Cmd) error

func (why notStarting) start(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	return nil, nil, why(cmd)
}

func (notStarting) look() <-chan struct{}      { return nil }
func (notStarting) overdue(time.Duration) bool { return false }
func (notStarting) end(proc.Group) error       { return nil }

// notStarted stands in for a claude that mustn't start.
func notStarted(t *testing.T) func() player {
	return func() player {
		return notStarting(func(*exec.Cmd) error {
			t.Fatal("started claude")
			return nil
		})
	}
}

// endsItsTurn stands in for a claude whose call ends its turn at once.
func endsItsTurn(t *testing.T) func() player {
	output := filepath.Join(t.TempDir(), "output")
	if err := os.WriteFile(output, []byte(`{"type":"result","terminal_reason":"completed"}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return func() player { return &inputReplay{output: output} }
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
