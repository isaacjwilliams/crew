package main

import (
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// The transcript shows what an agent says in full and only the start of what a
// tool gives, with what a subagent does under the call that started it.
func TestTheTranscriptTellsWhatACallDid(t *testing.T) {
	for name, c := range map[string]struct {
		events []agent.Event
		want   []string
	}{
		"what the worker says, wrapped": {
			[]agent.Event{agent.Said{Text: "I'll read the brief, then the code it names.\nThen I'll plan."}},
			[]string{"I'll read the brief, then", "the code it names.", "Then I'll plan."},
		},
		"an indented address that's too long for a line, with no blank line before it": {
			[]agent.Event{agent.Said{Text: "Read:\n    https://example.com/abcdefghijk"}},
			[]string{"Read:", "https://example.com/abcdef", "ghijk"},
		},
		"a tool call by its input's first text, and the start of its result": {
			[]agent.Event{
				agent.ToolCall{ID: "1", Tool: "Bash", Input: `{"timeout":5,"command":"go test\n ./...","description":"Test"}`},
				agent.ToolDone{ID: "1", Output: "ok one\nok two, which took a long while\nok three\nok four\nok five\n"},
			},
			[]string{"Bash: go test ./...", "  ok one", "  ok two, which took a lo…", "  ok three", "  … 2 more lines"},
		},
		"a tool call whose input has no text, and a result that failed": {
			[]agent.Event{agent.ToolCall{ID: "1", Tool: "Pick", Input: `{"n":3}`}, agent.ToolDone{ID: "1", Output: "no 3", Failed: true}},
			[]string{`Pick: {"n":3}`, "  failed: no 3"},
		},
		"a tool call that gave nothing": {
			[]agent.Event{agent.ToolCall{ID: "1", Tool: "Bash", Input: `{"command":"true"}`}, agent.ToolDone{ID: "1"}},
			[]string{"Bash: true"},
		},
		"a subagent's work, under the call that started it, named again after other work": {
			[]agent.Event{
				agent.ToolCall{ID: "1", Tool: "Agent", Input: `{"prompt":"Look"}`},
				agent.ToolCall{ID: "2", Tool: "Bash", Input: `{"command":"make"}`},
				agent.Said{Agent: "1", Text: "Looking."},
				agent.ToolCall{Agent: "1", ID: "3", Tool: "Read", Input: `{"file_path":"a.go"}`},
				agent.ToolDone{ID: "2", Output: "built"},
				agent.ToolDone{Agent: "1", ID: "3", Output: "package a"},
				agent.ToolDone{ID: "1", Output: "It's fine."},
			},
			[]string{"Agent: Look", "Bash: make", "… Agent: Look", "  Looking.", "  Read: a.go", "… Bash: make", "  built",
				"… Agent: Look", "  … Read: a.go", "    package a", "  It's fine."},
		},
		"background work, as it starts and ends": {
			[]agent.Event{
				agent.Background{Running: []string{"a server"}, IDs: []string{"1"}},
				agent.Background{Running: []string{"a server", "the suite"}, IDs: []string{"1", "2"}},
				agent.Background{Running: []string{"the suite"}, IDs: []string{"2"}},
			},
			[]string{"started in the background:", "a server", "started in the background:", "the suite", "ended in the background: a", "server"},
		},
		"a warning, and a turn with no return": {
			[]agent.Event{agent.Diagnostic{Text: "low on disk"}, agent.TurnEnded{Return: agent.Return{Err: agent.Failed{Why: "overloaded"}}}},
			[]string{"low on disk", "the turn ended with no", "return: overloaded"},
		},
		"text without its terminal codes, and tabs as spaces": {
			[]agent.Event{agent.Said{Text: "\x1b[2J\x1b[31mred\x1b[0m\ttab"}},
			[]string{"red    tab"},
		},
		"the lines after a terminal code that's cut short": {
			[]agent.Event{agent.Said{Text: "one \x1b]0;title\ntwo"}},
			[]string{"one ", "two"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			var shown callTranscript
			for _, e := range c.events {
				shown.tell(e)
			}
			if got := uncoloredLines(shown.lines(26)); !slices.Equal(got, c.want) {
				t.Errorf("the transcript shows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// A line's place in the transcript is on the line with the same text at any
// width, however the text before it wraps.
func TestAPlaceInTheTranscriptHoldsAtAnyWidth(t *testing.T) {
	var shown callTranscript
	if at := shown.lineOf(shown.placeOf(0, 26), 26); at != 0 {
		t.Errorf("before anything is told, the place is at line %d", at)
	}
	shown.newCall("Call 1")
	for _, e := range []agent.Event{
		agent.Said{Text: "one two three four five six seven eight nine ten\neleven\n\ntwelve"},
		agent.ToolCall{ID: "1", Tool: "Bash", Input: `{"command":"thirteen fourteen fifteen sixteen"}`},
		agent.ToolDone{ID: "1", Output: "seventeen\neighteen nineteen twenty\ntwenty-one\ntwenty-two"},
	} {
		shown.tell(e)
	}
	shown.stands("The task waits until Friday for an answer from its reviewer.")
	from := uncoloredLines(shown.lines(26))
	for _, width := range []int{14, 26, 80} {
		to := uncoloredLines(shown.lines(width))
		for i, line := range from {
			at := shown.lineOf(shown.placeOf(i, 26), width)
			first, _, _ := strings.Cut(strings.TrimSpace(line), " ")
			if !strings.Contains(to[at], first) || (first == "") != (to[at] == "") {
				t.Errorf("at width %d, the line %q is at %q", width, line, to[at])
			}
		}
	}
	if at := shown.lineOf(transcriptPlace{entry: 99}, 26); at != len(from) {
		t.Errorf("a place from a longer transcript is at line %d, want the end, %d", at, len(from))
	}
}

// What's told already stays where it is, so a reader who scrolled up isn't moved,
// and what's new is at the end, even when it came of an earlier tool call.
func TestTheTranscriptOnlyGrowsAtItsEnd(t *testing.T) {
	var shown callTranscript
	shown.tell(agent.ToolCall{ID: "1", Tool: "Agent", Input: `{"prompt":"Look"}`})
	shown.tell(agent.Said{Text: "Meanwhile, I'll read on."})
	shown.stands("It waits on the user.")
	before := shown.lines(26)
	shown.tell(agent.Said{Agent: "1", Text: "Looking."})
	shown.tell(agent.Said{Text: "Done."})
	want := append(uncoloredLines(before), "… Agent: Look", "  Looking.", "Done.")
	if got := uncoloredLines(shown.lines(26)); !slices.Equal(got, want) {
		t.Errorf("the transcript is %q, want %q", got, want)
	}
}

// What an agent or a tool writes can't move the cursor or colour the screen, and
// its lines fit the screen, however deep in subagents it was written.
func TestWhatAnAgentWritesCannotDisturbTheScreen(t *testing.T) {
	const text = "\x1b[2J\x1b[31mred\x1b[0m\ttab\rback\a \u009b5A日本語日本語 background: -- a-long-hyphenated-word"
	var shown callTranscript
	parent := ""
	for _, id := range []string{"1", "2", "3", "4", "5", "6", "7"} {
		shown.tell(agent.Said{Agent: parent, Text: text})
		shown.tell(agent.ToolCall{Agent: parent, ID: id, Tool: "Agent", Input: `{"prompt":"日本語日本語日本語"}`})
		shown.tell(agent.ToolDone{Agent: parent, ID: id, Output: text})
		parent = id
	}
	// From wide to narrow, so lines still wrapped for the last width would run past.
	for width := 60; width >= 12; width-- {
		for _, line := range shown.lines(width) {
			if ansi.StringWidth(line) > width {
				t.Errorf("at width %d, a line runs past it: %q", width, line)
			}
			if strings.Contains(line, "\x1b[31m") || strings.ContainsFunc(uncolored(line), unicode.IsControl) {
				t.Errorf("at width %d, a line holds what the agent wrote for the terminal: %q", width, line)
			}
		}
	}
}

// Where the task stands is the last thing told while no call runs: again when it
// changes, and after anything else that comes.
func TestTheTranscriptEndsWithWhereTheTaskStands(t *testing.T) {
	var shown callTranscript
	for range 2 {
		shown.stands("It waits on the user.")
	}
	shown.crewSaid("synced\nrestacked\n")
	shown.stands("It waits on the user.")
	shown.stands("Crew goes on.")
	shown.newCall("Call 2")
	shown.stands("")
	want := []string{"", "It waits on the user.", "crew: synced", "crew: restacked", "", "It waits on the user.", "", "Crew goes on.", "Call 2"}
	if got := uncoloredLines(shown.lines(80)); !slices.Equal(got, want) {
		t.Errorf("the transcript is %q, want %q", got, want)
	}
}

// Work a call left in the background isn't told as ending in the next call, which
// never had it.
func TestACallStartsWithNothingInTheBackground(t *testing.T) {
	var shown callTranscript
	shown.tell(agent.Background{Running: []string{"a server"}, IDs: []string{"1"}})
	shown.newCall("Call 2")
	shown.tell(agent.Background{})
	want := []string{"started in the background: a server", "Call 2"}
	if got := uncoloredLines(shown.lines(80)); !slices.Equal(got, want) {
		t.Errorf("the transcript is %q, want %q", got, want)
	}
}
