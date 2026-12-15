package claude_test

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// replayer stands in for claude: it writes a recorded call's output at once,
// keeps the command line and stdin crew gives it, and once crew closes its
// stdin, exits with the recorded call's exit status. With the output written
// before run returns, steer finds each of its steps' triggers already there.
type replayer struct {
	output []byte
	exit   int
	args   []string
	stdin  bytes.Buffer
	closed chan struct{}
}

func (r *replayer) run(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	r.args = proc.Unwrap(cmd.Args)
	if _, err := cmd.Stdout.Write(r.output); err != nil {
		return nil, nil, err
	}
	r.closed = make(chan struct{})
	return r, func() error {
		<-r.closed
		if r.exit != 0 {
			return exitStatus(r.exit)
		}
		return nil
	}, nil
}

func (r *replayer) Write(b []byte) (int, error) { return r.stdin.Write(b) }
func (r *replayer) Close() error                { close(r.closed); return nil }

// exitStatus is the error a runner's wait returns for a call that exited with
// a status other than 0: it reports the status as *exec.ExitError does.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

// replay runs rc's calls as the recording command runs them, from the same
// case table, in a new session and scratch directory, with each call's
// recorded output in claude's place. It returns what crew sent each call.
func replay(t *testing.T, rc recordedCase) []sent {
	t.Helper()
	session, scratch := agent.NewUUID(), t.TempDir()
	var replayed []sent
	for i, r := range recordings(t, rc) {
		now, err := replayCall(t, rc, i, r, session, scratch)
		if err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
		replayed = append(replayed, now)
	}
	return replayed
}

// replayCall runs rc's call i, in session and scratch, with r in claude's
// place, and returns what crew sent it and what steering it returned: Wait's
// error, or why it couldn't take every step.
func replayCall(t *testing.T, rc recordedCase, i int, r recording, session, scratch string) (sent, error) {
	t.Helper()
	output, err := os.ReadFile(r.output)
	if err != nil {
		t.Fatal(err)
	}
	run := &replayer{output: output, exit: r.Exit}
	err = steer(claude.New(claude.Config{Run: run.run, Flags: flags}), rc.spec(i, session, scratch), rc.calls[i].steps)
	return sent{call: call{Session: session, Scratch: scratch, Args: run.args, Exit: r.Exit}, stdin: run.stdin.Bytes()}, err
}

// ids are what differs on every run in a stdin line: a message's uuid and an
// interrupt's request_id.
var ids = regexp.MustCompile(`"(uuid|request_id)":"[0-9a-f-]{36}"`)

// differs says how what crew sent a call differs from what it sent the
// recorded one, setting aside only what differs on every run: the session ID,
// the scratch directory and the stdin lines' ids. (The group name never
// reaches claude's command line.)
func differs(recorded, now sent) string {
	args := func(r sent) []string {
		var out []string
		for _, a := range r.Args {
			a = strings.ReplaceAll(a, r.Session, "<session>")
			out = append(out, strings.ReplaceAll(a, r.Scratch, "<scratch>"))
		}
		return out
	}
	if want, got := args(recorded), args(now); !slices.Equal(got, want) {
		return fmt.Sprintf("command line\n got: %q\nwant: %q", got, want)
	}
	stdin := func(r sent) string { return ids.ReplaceAllString(string(r.stdin), `"$1":"<id>"`) }
	if want, got := stdin(recorded), stdin(now); got != want {
		return fmt.Sprintf("stdin\n got: %s\nwant: %s", got, want)
	}
	return ""
}

func TestCallsSendWhatTheRecordingsHold(t *testing.T) {
	for _, rc := range cases {
		t.Run(rc.name, func(t *testing.T) {
			recorded := recordings(t, rc)
			for i, now := range replay(t, rc) {
				if d := differs(recorded[i].sent, now); d != "" {
					t.Errorf("call %d: %s", i+1, d)
				}
			}
		})
	}
}

// What differs sets aside hides no other change to the command line: a change
// to any argument, the session's and the scratch directory's included, is
// seen.
func TestDiffersSeesAChangeToAnyArgument(t *testing.T) {
	for _, rc := range cases {
		replayed := replay(t, rc)
		for i, recorded := range recordings(t, rc) {
			now := replayed[i]
			for j := range now.Args {
				changed := now
				changed.Args = slices.Clone(now.Args)
				changed.Args[j] += "x"
				if differs(recorded.sent, changed) == "" {
					t.Errorf("%s call %d: a change to argument %d (%q) went unseen", rc.name, i+1, j, now.Args[j])
				}
			}
		}
	}
}

// What differs sets aside hides no other change to stdin: a change to any of
// its lines is seen.
func TestDiffersSeesAChangeToAnyStdinLine(t *testing.T) {
	for _, rc := range cases {
		replayed := replay(t, rc)
		for i, recorded := range recordings(t, rc) {
			now := replayed[i]
			lines := bytes.SplitAfter(now.stdin, []byte("\n"))
			for j := range lines {
				changed := now
				changed.stdin = slices.Concat(slices.Concat(lines[:j]...), []byte(" "), slices.Concat(lines[j:]...))
				if differs(recorded.sent, changed) == "" {
					t.Errorf("%s call %d: a change to stdin line %d went unseen", rc.name, i+1, j+1)
				}
			}
		}
	}
}
