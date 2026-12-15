package main

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// replayer stands in for claude: it writes a recorded call's output at once,
// and keeps the command line and stdin crew gives it. With the output written
// before run returns, steer finds the turn already ended, and the call has
// exited.
type replayer struct {
	output []byte
	args   []string
	stdin  bytes.Buffer
}

func (r *replayer) run(cmd *exec.Cmd, _ proc.Group) (io.WriteCloser, func() error, error) {
	r.args = proc.Unwrap(cmd.Args)
	if _, err := cmd.Stdout.Write(r.output); err != nil {
		return nil, nil, err
	}
	return nopCloser{&r.stdin}, func() error { return nil }, nil
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// replay runs rc's calls as the recording command runs them, from the same
// case table, in a new session and scratch directory, with each call's
// recorded output in claude's place. It returns what crew sent each call.
func replay(t *testing.T, rc recordedCase) []sent {
	t.Helper()
	session, scratch := agent.NewUUID(), t.TempDir()
	var replayed []sent
	for i, r := range recordings(t, rc) {
		output, err := os.ReadFile(r.output)
		if err != nil {
			t.Fatal(err)
		}
		run := &replayer{output: output}
		if err := steer(claude.New(claude.Config{Run: run.run, Flags: flags}), rc.spec(i, session, scratch)); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
		replayed = append(replayed, sent{call: call{Session: session, Scratch: scratch, Args: run.args}, stdin: run.stdin.Bytes()})
	}
	return replayed
}

// differs says how what crew sent a call differs from what it sent the
// recorded one, setting aside only what differs on every run: the session ID
// and the scratch directory. (The group name never reaches claude's command
// line.)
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
	if want, got := recorded.stdin, now.stdin; !bytes.Equal(got, want) {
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
