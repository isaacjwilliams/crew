package main

import (
	"slices"
	"strings"
	"testing"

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
		"nothing that would move the cursor": {
			[]agent.Event{agent.Said{Text: "\x1b[2J\x1b[31mred\x1b[0m\ttab\rback\a"}},
			[]string{"red    tabback"},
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
	shown.newCall("Call 1")
	for _, e := range []agent.Event{
		agent.Said{Text: "one two three four five six seven eight nine ten\neleven\n\ntwelve"},
		agent.ToolCall{ID: "1", Tool: "Bash", Input: `{"command":"thirteen fourteen fifteen sixteen"}`},
		agent.ToolDone{ID: "1", Output: "seventeen\neighteen nineteen twenty\ntwenty-one\ntwenty-two"},
	} {
		shown.tell(e)
	}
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
}

// Where the task stands is the last thing told while no call runs: again when it
// changes, and after anything else that comes.
func TestTheTranscriptEndsWithWhereTheTaskStands(t *testing.T) {
	var shown callTranscript
	for range 2 {
		shown.stands("It waits on the user.")
	}
	shown.crewSaid("synced\n")
	shown.stands("It waits on the user.")
	shown.stands("Crew goes on.")
	shown.newCall("Call 2")
	shown.stands("")
	want := []string{"", "It waits on the user.", "crew: synced", "", "It waits on the user.", "", "Crew goes on.", "Call 2"}
	if got := uncoloredLines(shown.lines(80)); !slices.Equal(got, want) {
		t.Errorf("the transcript is %q, want %q", got, want)
	}
}
