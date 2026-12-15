package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

// A recording is one recorded call, as the recording command wrote it: what
// crew sent it, and its output.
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

func recordings(t *testing.T, rc recordedCase) []recording {
	t.Helper()
	var rs []recording
	for i := range rc.calls {
		base := filepath.Join("testdata", rc.name, fmt.Sprint(i+1))
		r := recording{output: base + ".output"}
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

func TestNewSessionRunsUnderTheIDCrewChose(t *testing.T) {
	r := recordings(t, caseNamed(t, "new-session"))[0]
	if flagValue(r.Args, "--session-id") != r.Session {
		t.Fatalf("not started as a new session under %s: %q", r.Session, r.Args)
	}
	assertSession(t, r, r.Session)
}

// A resume carries on its first call's conversation: it returns the word only
// the first call was given.
func TestResumeCarriesOnTheConversationOfTheSessionItNamed(t *testing.T) {
	rs := recordings(t, caseNamed(t, "resume"))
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

func caseNamed(t *testing.T, name string) recordedCase {
	t.Helper()
	todo, err := named([]string{name})
	if err != nil {
		t.Fatal(err)
	}
	return todo[0]
}
