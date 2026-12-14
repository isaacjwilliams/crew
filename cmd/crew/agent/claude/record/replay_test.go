package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// A recording is one recorded call, as the recording command wrote it.
type recording struct {
	call
	stdin  []byte
	output string // the path of its output file
}

func recordings(t *testing.T, rc recordedCase) []recording {
	t.Helper()
	var rs []recording
	for i := range rc.calls {
		base := filepath.Join("testdata", rc.name, fmt.Sprint(i+1))
		var r recording
		b, err := os.ReadFile(base + ".json")
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &r.call); err != nil {
			t.Fatal(err)
		}
		if r.stdin, err = os.ReadFile(base + ".stdin"); err != nil {
			t.Fatal(err)
		}
		r.output = base + ".output"
		rs = append(rs, r)
	}
	return rs
}

// lines is every line of a recorded call's output.
func (r recording) lines(t *testing.T) []claude.Line {
	t.Helper()
	lines, _, err := claude.ReadLines(r.output, 0)
	if err != nil {
		t.Fatal(err)
	}
	return lines
}

// replayer stands in for claude: it writes a recorded call's output at once,
// and keeps the command line and stdin crew gives it.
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

// replay runs rc's calls as the recording command ran them, in a new session
// and scratch directory, against its recordings. Each call comes back as the
// recording holds it, with what crew sent in place of what it sent then.
func replay(t *testing.T, rc recordedCase) []recording {
	t.Helper()
	session, scratch := agent.NewUUID(), t.TempDir()
	var sent []recording
	for i, r := range recordings(t, rc) {
		output, err := os.ReadFile(r.output)
		if err != nil {
			t.Fatal(err)
		}
		run := &replayer{output: output}
		spec := rc.spec(i, session, scratch)
		if err := steer(claude.New(claude.Config{Run: run.run, Flags: flags}), spec, rc.calls[i].steps); err != nil {
			t.Fatalf("call %d: %v", i+1, err)
		}
		sent = append(sent, recording{call: call{Session: session, Scratch: scratch, Args: run.args}, stdin: run.stdin.Bytes()})
	}
	return sent
}

// ids are the values that differ on every run of a stdin line: a message's
// uuid and an interrupt's request_id.
var ids = regexp.MustCompile(`"(uuid|request_id)":"[0-9a-f-]{36}"`)

// differs says how what crew sent differs from what a recording holds, setting
// aside only what differs on every run: the session ID, the scratch directory
// and the stdin lines' ids. (The group name isn't on claude's command line.)
func differs(recorded, sent recording) string {
	args := func(r recording) []string {
		var out []string
		for _, a := range r.Args {
			a = strings.ReplaceAll(a, r.Session, "<session>")
			out = append(out, strings.ReplaceAll(a, r.Scratch, "<scratch>"))
		}
		return out
	}
	if want, got := args(recorded), args(sent); !slices.Equal(got, want) {
		return fmt.Sprintf("command line\n got: %q\nwant: %q", got, want)
	}
	stdin := func(r recording) string { return ids.ReplaceAllString(string(r.stdin), `"$1":"<id>"`) }
	if want, got := stdin(recorded), stdin(sent); got != want {
		return fmt.Sprintf("stdin\n got: %s\nwant: %s", got, want)
	}
	return ""
}

func TestCallsSendWhatTheRecordingsHold(t *testing.T) {
	for _, rc := range cases {
		t.Run(rc.name, func(t *testing.T) {
			recorded := recordings(t, rc)
			for i, sent := range replay(t, rc) {
				if d := differs(recorded[i], sent); d != "" {
					t.Errorf("call %d: %s", i+1, d)
				}
			}
		})
	}
}

// Any change but to what differs on every run fails the comparison: here, a
// change to each argument and to each stdin line in turn.
func TestDiffersSetsAsideOnlyWhatChangesEachRun(t *testing.T) {
	for _, rc := range cases {
		replayed := replay(t, rc)
		for i, recorded := range recordings(t, rc) {
			sent := replayed[i]
			if d := differs(recorded, sent); d != "" {
				t.Fatalf("%s call %d differs before any change: %s", rc.name, i+1, d)
			}
			for j := range sent.Args {
				changed := sent
				changed.Args = slices.Clone(sent.Args)
				changed.Args[j] += "x"
				if differs(recorded, changed) == "" {
					t.Errorf("%s call %d: a change to argument %d (%q) went unseen", rc.name, i+1, j, sent.Args[j])
				}
			}
			lines := bytes.SplitAfter(sent.stdin, []byte("\n"))
			for j := range lines {
				changed := sent
				changed.stdin = slices.Concat(slices.Concat(lines[:j]...), []byte(" "), slices.Concat(lines[j:]...))
				if differs(recorded, changed) == "" {
					t.Errorf("%s call %d: a change to stdin line %d went unseen", rc.name, i+1, j+1)
				}
			}
		}
	}
}

func TestNewSessionRunsUnderTheChosenID(t *testing.T) {
	r := recordings(t, caseNamed(t, "new-session"))[0]
	if !slices.Contains(r.Args, "--session-id") {
		t.Fatalf("not started as a new session: %q", r.Args)
	}
	assertSession(t, r, r.Session)
}

func TestResumeCarriesOnTheNamedSession(t *testing.T) {
	rs := recordings(t, caseNamed(t, "resume"))
	if !slices.Contains(rs[1].Args, "--resume") {
		t.Fatalf("not started as a resume: %q", rs[1].Args)
	}
	assertSession(t, rs[1], rs[0].Session)
}

// assertSession checks every line of r's output that names a session names
// session, and that there's a turn's result.
func assertSession(t *testing.T, r recording, session string) {
	t.Helper()
	result := false
	for _, l := range r.lines(t) {
		if l.SessionID != "" && l.SessionID != session {
			t.Errorf("a %s line runs in session %s, not %s", l.Type, l.SessionID, session)
		}
		result = result || l.Type == "result" && l.TerminalReason == "completed"
	}
	if !result {
		t.Error("no turn completed")
	}
}

func TestMessageWhileAToolRunsIsQueuedUntilItEnds(t *testing.T) {
	r := recordings(t, caseNamed(t, "message-during-tool"))[0]
	uuid := sentUUID(t, r)
	var states []string
	toolEnded := false
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "system" && l.Subtype == "task_notification":
			toolEnded = true
		case l.Type == "command_lifecycle" && l.CommandUUID == uuid:
			if l.State == "queued" && toolEnded || l.State == "started" && !toolEnded {
				t.Errorf("%s came with the tool ended=%v", l.State, toolEnded)
			}
			states = append(states, l.State)
		}
	}
	if want := []string{"queued", "started", "completed"}; !slices.Equal(states, want) {
		t.Errorf("the message's lifecycle is %q, want %q", states, want)
	}
}

// A message to an idle call is taken in at once: started follows queued with
// nothing between them, and its replay starts the new turn.
func TestMessageToAnIdleCallIsTakenInAtOnce(t *testing.T) {
	r := recordings(t, caseNamed(t, "message-idle"))[0]
	uuid := sentUUID(t, r)
	var seen []string
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "command_lifecycle" && l.CommandUUID == uuid:
			seen = append(seen, l.State)
		case l.UUID == uuid && l.IsReplay:
			seen = append(seen, "replay")
		case len(seen) > 0 && l.Type != "system":
			seen = append(seen, l.Type)
		}
	}
	if len(seen) < 3 || !slices.Equal(seen[:3], []string{"queued", "started", "replay"}) || seen[len(seen)-1] != "completed" {
		t.Errorf("after the message was sent came %q, want queued, started, its replay, its turn and completed", seen)
	}
}

func TestInterruptEndsTheTurnAbortingItsTool(t *testing.T) {
	r := recordings(t, caseNamed(t, "interrupt"))[0]
	var sent struct {
		RequestID string `json:"request_id"`
	}
	stdin := bytes.Split(bytes.TrimSpace(r.stdin), []byte("\n"))
	if err := json.Unmarshal(stdin[len(stdin)-1], &sent); err != nil || sent.RequestID == "" {
		t.Fatalf("stdin ends with no interrupt: %s", stdin[len(stdin)-1])
	}
	answered, ended := false, false
	for _, l := range r.lines(t) {
		if l.Type == "control_response" && l.Response != nil && l.Response.RequestID == sent.RequestID {
			answered = l.Response.Subtype == "success"
		}
		if l.Type == "result" && l.Subtype == "error_during_execution" && l.TerminalReason == "aborted_tools" {
			ended = answered
		}
	}
	if !answered || !ended {
		t.Errorf("answered: %v; then the turn ended error_during_execution, aborted_tools: %v", answered, ended)
	}
}

// Every model the recordings name is Haiku: each assistant message's, and
// each result's usage, which counts subagents' models too.
func TestRecordingsRanOnlyOnHaiku(t *testing.T) {
	for _, rc := range cases {
		for i, r := range recordings(t, rc) {
			for _, l := range r.lines(t) {
				var models []string
				if l.Type == "assistant" && l.Message != nil {
					models = append(models, l.Message.Model)
				}
				for m := range l.ModelUsage {
					models = append(models, m)
				}
				for _, m := range models {
					if !haiku(m) {
						t.Errorf("%s call %d names the model %q", rc.name, i+1, m)
					}
				}
			}
		}
	}
}

func caseNamed(t *testing.T, name string) recordedCase {
	t.Helper()
	todo, err := named([]string{name})
	if err != nil {
		t.Fatal(err)
	}
	return todo[0]
}

// sentUUID is the uuid on the message crew sent after the prompt.
func sentUUID(t *testing.T, r recording) string {
	t.Helper()
	var sent struct {
		UUID string `json:"uuid"`
	}
	stdin := bytes.Split(bytes.TrimSpace(r.stdin), []byte("\n"))
	if len(stdin) < 2 || json.Unmarshal(stdin[1], &sent) != nil || sent.UUID == "" {
		t.Fatalf("no message with a uuid after the prompt: %s", r.stdin)
	}
	return sent.UUID
}
