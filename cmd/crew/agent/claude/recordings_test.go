package claude_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// A recording is one recorded call, as record wrote it: what crew sent it,
// and its output.
type recording struct {
	sent
	output string // the path of its output file
}

// sent is what crew sent a call: its command line and its stdin, with the
// session and scratch directory the run that sent them chose.
type sent struct {
	call
	stdin []byte
}

// readRecordings reads the recording in dir: each call's files, from 1.json
// on, as record wrote them. It's none when dir holds no 1.json.
func readRecordings(dir string) ([]recording, error) {
	var rs []recording
	for n := 1; ; n++ {
		base := filepath.Join(dir, fmt.Sprint(n))
		b, err := os.ReadFile(base + ".json")
		if errors.Is(err, fs.ErrNotExist) {
			return rs, nil
		}
		if err != nil {
			return nil, err
		}
		r := recording{output: base + ".output"}
		if err := json.Unmarshal(b, &r.call); err != nil {
			return nil, fmt.Errorf("%s.json: %w", base, err)
		}
		if r.stdin, err = os.ReadFile(base + ".stdin"); err != nil {
			return nil, err
		}
		rs = append(rs, r)
	}
}

// everyRecording is each recording in testdata, by its directory, whichever
// case it records. Under -record it skips t: a case's test may be about to
// make or remake its recording, so the recordings are read on a run that
// records nothing.
func everyRecording(t *testing.T) map[string][]recording {
	t.Helper()
	if *record {
		t.Skip("the recordings may be about to change: run without -record to check them")
	}
	dirs, err := filepath.Glob("testdata/*")
	if err != nil || len(dirs) == 0 {
		t.Fatalf("no recordings in testdata: %v", err)
	}
	all := map[string][]recording{}
	for _, dir := range dirs {
		if all[dir], err = readRecordings(dir); err != nil {
			t.Fatal(err)
		}
	}
	return all
}

func TestRecordLeavesEveryRecordingUnread(t *testing.T) {
	defer func(was bool) { *record = was }(*record)
	*record = true
	read := false
	t.Run("check", func(t *testing.T) {
		everyRecording(t)
		read = true
	})
	if read {
		t.Error("read every recording under -record")
	}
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

// Every model a recording names is Haiku, whichever case it records: the
// init line's, each assistant message's, and each in a result's usage, which
// counts subagents' models too.
func TestRecordingsRanOnlyOnHaiku(t *testing.T) {
	for dir, recorded := range everyRecording(t) {
		for i, r := range recorded {
			for _, l := range r.lines(t) {
				models := slices.Collect(maps.Keys(l.ModelUsage))
				if l.Type == "system" && l.Subtype == "init" {
					models = append(models, l.Model)
				}
				if l.Type == "assistant" && l.Message != nil {
					models = append(models, l.Message.Model)
				}
				for _, m := range models {
					if !haiku(m) {
						t.Errorf("%s call %d names the model %q", dir, i+1, m)
					}
				}
			}
		}
	}
}

func TestNewSessionRunsUnderTheIDCrewChose(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/new-session", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "ready".`,
	}}})[0]
	if flagValue(r.Args, "--session-id") != r.Session {
		t.Fatalf("not started as a new session under %s: %q", r.Session, r.Args)
	}
	assertSession(t, r, r.Session)
}

// A resume carries on its first call's conversation: it returns the word only
// the first call was given.
func TestResumeCarriesOnTheConversationOfTheSessionItNamed(t *testing.T) {
	rs := recorded(t, recordedCase{dir: "testdata/resume", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Remember the word "lantern", and return the reply "noted".`,
	}, {
		resume: true,
		prompt: task + "Return as the reply the word I asked you to remember.",
	}}})
	first, resumed := rs[0], rs[1]
	if flagValue(resumed.Args, "--resume") != first.Session {
		t.Fatalf("not started as a resume of %s: %q", first.Session, resumed.Args)
	}
	result := assertSession(t, resumed, first.Session)
	const word = "lantern"
	if !bytes.Contains(first.stdin, []byte(word)) || bytes.Contains(resumed.stdin, []byte(word)) {
		t.Fatalf("the first call should be given %q, and the resume not", word)
	}
	var returned struct {
		Reply string `json:"reply"`
	}
	if err := json.Unmarshal(result.StructuredOutput, &returned); err != nil || returned.Reply != word {
		t.Errorf("the resume returned %s, want the reply %q", result.StructuredOutput, word)
	}
}

// A message sent while a tool runs is replayed and queued at once, and taken
// in only once the tool has ended.
func TestAMessageWhileAToolRunsIsTakenInOnceItEnds(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/message-during-tool", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 20 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{{when: commandRuns, do: send(`When you return your reply, make it "done, and heard you" instead.`)}},
	}}})[0]
	id := sentID(t, r, "uuid")
	var seen []string
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "system" && l.Subtype == "task_started":
			seen = append(seen, "tool runs")
		case l.Type == "system" && l.Subtype == "task_notification":
			seen = append(seen, "tool ends")
		case l.Type == "command_lifecycle" && l.CommandUUID == id:
			seen = append(seen, l.State)
		case l.UUID == id && l.IsReplay:
			seen = append(seen, "replay")
		}
	}
	// It waits in the queue while the tool runs, and its turn starts once the
	// tool has ended.
	if want := []string{"tool runs", "queued", "tool ends", "replay", "started", "completed"}; !slices.Equal(seen, want) {
		t.Errorf("got %q, want %q", seen, want)
	}
}

// A message sent to an idle call is taken in at once, before its replay, and
// completed once the turn it starts has ended.
func TestAMessageToAnIdleCallIsTakenInAtOnce(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/message-idle", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + `Return the reply "first".`,
		steps:  []step{{when: turnEnds, do: send(task + `Return the reply "second".`)}},
	}}})[0]
	id := sentID(t, r, "uuid")
	var seen []string
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "command_lifecycle" && l.CommandUUID == id:
			seen = append(seen, l.State)
		case l.UUID == id && l.IsReplay:
			seen = append(seen, "replay")
		case l.Type == "result":
			seen = append(seen, "result")
		}
	}
	// The first result ends the prompt's turn, and the second the message's.
	// Here completed comes just after that result; in message-during-tool it
	// comes just before.
	if want := []string{"result", "queued", "started", "replay", "result", "completed"}; !slices.Equal(seen, want) {
		t.Errorf("got %q, want %q", seen, want)
	}
}

func TestAnInterruptedCall(t *testing.T) {
	r := recorded(t, recordedCase{dir: "testdata/interrupt", role: agent.Implementer, model: "haiku", calls: []callCase{{
		prompt: task + "Run this command with Bash, in the foreground: timeout 120 tail -f wait.log\n" +
			`Once it has ended, return the reply "done".`,
		steps: []step{{when: commandRuns, do: interrupt}},
	}}})[0]

	// An interrupt is answered, and ends the turn and the tool it was running.
	t.Run("ends its turn and its tool", func(t *testing.T) {
		id := sentID(t, r, "request_id")
		var seen []string
		var tool string
		for _, l := range r.lines(t) {
			switch {
			case l.Type == "system" && l.Subtype == "task_started":
				tool = l.TaskID
				seen = append(seen, "tool runs")
			case l.Type == "system" && l.Subtype == "task_notification" && l.TaskID == tool:
				seen = append(seen, "tool "+l.Status)
			case l.Type == "control_response" && l.Response != nil && l.Response.RequestID == id:
				seen = append(seen, "answered "+l.Response.Subtype)
			case l.Type == "result":
				seen = append(seen, "result "+l.Subtype+" "+l.TerminalReason)
			}
		}
		if want := []string{"tool runs", "answered success", "tool stopped", "result error_during_execution aborted_tools"}; !slices.Equal(seen, want) {
			t.Errorf("got %q, want %q", seen, want)
		}
	})

	// Claude Code exits 1 once an interrupted call's input closes, which Wait
	// takes as an exit of the call's own accord.
	t.Run("exits 1", func(t *testing.T) {
		if r.Exit != 1 {
			t.Errorf("claude exited %d, not 1", r.Exit)
		}
	})
}

// sentID is the value of field on the last line crew wrote to r's stdin.
func sentID(t *testing.T, r recording, field string) string {
	t.Helper()
	var sent map[string]any
	lines := bytes.Split(bytes.TrimSpace(r.stdin), []byte("\n"))
	last := lines[len(lines)-1]
	if json.Unmarshal(last, &sent) != nil {
		t.Fatalf("stdin ends with a line that isn't JSON: %s", last)
	}
	id, _ := sent[field].(string)
	if id == "" {
		t.Fatalf("stdin ends with no %s: %s", field, last)
	}
	return id
}

// assertSession checks that r's output has an init line and a completed
// result, both naming session, and returns the result.
func assertSession(t *testing.T, r recording, session string) claude.Line {
	t.Helper()
	var init, result *claude.Line
	for _, l := range r.lines(t) {
		switch {
		case l.Type == "system" && l.Subtype == "init":
			init = &l
		case l.Type == "result" && l.TerminalReason == "completed":
			result = &l
		}
	}
	if init == nil || result == nil {
		t.Fatalf("the output has an init line: %v, and a completed result: %v", init != nil, result != nil)
	}
	if init.SessionID != session || result.SessionID != session {
		t.Errorf("the init line names the session %q and the result %q, not %s", init.SessionID, result.SessionID, session)
	}
	return *result
}

// flagValue is the value that follows flag in args, or "".
func flagValue(args []string, flag string) string {
	if i := slices.Index(args, flag); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}
