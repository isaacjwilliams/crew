package main

// The transcript the live view of a task's calls shows: what each call did, as
// its events tell it, and crew's own lines.

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A callTranscript is what the view has read so far, oldest first. What came of a
// tool call is under it: its result, and what a subagent it started did.
type callTranscript struct {
	entries    []*entry
	tools      map[string]*entry // the tool calls, by ID
	background agent.Background  // what ran in the background at last word
}

// An entry is one thing the transcript tells.
type entry struct {
	text  string
	style lipgloss.Style
	// brief is whether it shows only the start of its text: briefLines lines at
	// most, each cut to the screen's width. Otherwise it's all there, wrapped.
	brief bool
	under []*entry

	drawn    []string // its own lines, as last drawn
	drawnFor int      // the width they were drawn for
}

// briefLines is how many lines a brief entry shows of its text.
const briefLines = 3

// The view's styles. What an agent says has none.
var (
	callHeading = lipgloss.NewStyle().Reverse(true)
	crewsLines  = lipgloss.NewStyle().Italic(true)
	boldText    = lipgloss.NewStyle().Bold(true)  // tool calls, and where the task stands
	quietText   = lipgloss.NewStyle().Faint(true) // tool results, and what's said about the call
)

// add puts e at the end of what came of the tool call with the ID tool, or at
// the end of the transcript when it holds no such call, as for the ID "".
func (t *callTranscript) add(tool string, e entry) *entry {
	e.text = printable(e.text)
	if call, ok := t.tools[tool]; ok {
		call.under = append(call.under, &e)
	} else {
		t.entries = append(t.entries, &e)
	}
	return &e
}

// newCall starts a call's part of the transcript.
func (t *callTranscript) newCall(heading string) {
	t.background = agent.Background{}
	t.add("", entry{text: heading, style: callHeading})
}

// crewSaid adds lines of crew's own.
func (t *callTranscript) crewSaid(text string) {
	for line := range strings.Lines(text) {
		t.add("", entry{text: "crew: " + line, style: crewsLines})
	}
}

// tell adds what an event says of the call, if it says anything to a reader.
func (t *callTranscript) tell(e agent.Event) {
	switch e := e.(type) {
	case agent.Said:
		t.add(e.Agent, entry{text: e.Text})
	case agent.ToolCall:
		if t.tools == nil {
			t.tools = map[string]*entry{}
		}
		t.tools[e.ID] = t.add(e.Agent, entry{text: e.Tool + ": " + oneLine(mainInput(e.Input)), style: boldText, brief: true})
	case agent.ToolDone:
		text := e.Output
		if e.Failed {
			text = "failed: " + text
		}
		t.add(e.ID, entry{text: text, style: quietText, brief: true})
	case agent.Background:
		for _, started := range notIn(e, t.background) {
			t.add("", entry{text: "started in the background: " + started, style: quietText})
		}
		for _, ended := range notIn(t.background, e) {
			t.add("", entry{text: "ended in the background: " + ended, style: quietText})
		}
		t.background = e
	case agent.Diagnostic:
		t.add("", entry{text: e.Text, style: quietText})
	case agent.TurnEnded:
		if e.Return.Err != nil {
			t.add("", entry{text: "the turn ended with no return: " + e.Return.Err.Error(), style: quietText})
		}
	}
}

// notIn describes the background work that's in b and not in other.
func notIn(b, other agent.Background) []string {
	var work []string
	for i, id := range b.IDs {
		if !slices.Contains(other.IDs, id) {
			work = append(work, b.Running[i])
		}
	}
	return work
}

// mainInput is the part of a tool call's input that says most about it: its
// first field that's text, such as the command run or the file read. It's the
// whole input when it has none.
func mainInput(input string) string {
	fields := json.NewDecoder(strings.NewReader(input))
	if start, err := fields.Token(); err != nil || start != json.Delim('{') {
		return input
	}
	for fields.More() {
		var value any
		if _, err := fields.Token(); err != nil || fields.Decode(&value) != nil {
			break
		}
		if text, ok := value.(string); ok {
			return text
		}
	}
	return input
}

// printable is s with nothing in it that would move the terminal's cursor or
// change its colours, as a command's output may.
func printable(s string) string {
	s = strings.ReplaceAll(strings.TrimRight(ansi.Strip(s), "\n"), "\t", "    ")
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' {
			return -1
		}
		return r
	}, s)
}

// lines are the transcript's lines on a screen of that width.
func (t *callTranscript) lines(width int) []string { return treeLines(t.entries, width) }

// treeLines are the lines of the entries, each with what's under it indented.
func treeLines(entries []*entry, width int) []string {
	const indent = "  "
	var lines []string
	for _, e := range entries {
		lines = append(lines, e.lines(width)...)
		for _, line := range treeLines(e.under, max(1, width-len(indent))) {
			lines = append(lines, indent+line)
		}
	}
	return lines
}

// lines are the entry's own lines. They're kept until the width changes, since
// its text never does.
func (e *entry) lines(width int) []string {
	if e.drawnFor == width {
		return e.drawn
	}
	e.drawn, e.drawnFor = nil, width
	if e.brief {
		lines := strings.Split(e.text, "\n")
		for _, line := range lines[:min(briefLines, len(lines))] {
			e.drawn = append(e.drawn, e.style.Render(cutWithEllipsis(line, width)))
		}
		if more := len(lines) - briefLines; more > 0 {
			e.drawn = append(e.drawn, e.style.Render(cutWithEllipsis("… "+plural(more, "more line"), width)))
		}
		return e.drawn
	}
	for line := range strings.SplitSeq(ansi.Wrap(e.text, width, ""), "\n") {
		e.drawn = append(e.drawn, e.style.Render(line))
	}
	return e.drawn
}
