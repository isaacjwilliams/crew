package main

// The transcript of a task's calls: what each call did, as its events tell it,
// crew's own lines, and where the task stands between calls.

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A callTranscript is all that's been told so far, in the order it came: it only
// grows at its end, so what's on the screen stays where it is. What came of
// a tool call is under it: its result, and what a subagent it started did.
type callTranscript struct {
	entries    []*entry
	tools      map[string]*entry // the tool calls, by ID
	background agent.Background  // what ran in the background at last word
	stood      string            // where the task stood when that was last told
	toldAt     int               // how many entries there were then
}

// An entry is one line of what the transcript tells.
type entry struct {
	text  string
	style lipgloss.Style
	brief bool   // whether it's cut to the screen's width, and not wrapped
	under *entry // the tool call it came of, if it came of one

	drawn    []string // its own lines, as last drawn
	drawnFor int      // the width they were drawn for
}

// briefLines is how many lines are shown of a text that's told in brief.
const briefLines = 3

// The transcript's styles. What an agent says has none.
var (
	callHeading = lipgloss.NewStyle().Reverse(true)
	crewsLines  = lipgloss.NewStyle().Italic(true)
	boldText    = lipgloss.NewStyle().Bold(true)  // tool calls, and where the task stands
	quietText   = lipgloss.NewStyle().Faint(true) // tool results, and what's said about the call
)

// add puts e's text at the end, an entry a line, and returns the last one. It goes
// under the tool call with the ID parent when it came of one: it's the call's
// result, or what the subagent it started did (an event's Agent).
func (t *callTranscript) add(parent string, e entry) *entry {
	if call, ok := t.tools[parent]; ok {
		t.backTo(call)
		e.under = call
	}
	lines := strings.Split(printable(e.text), "\n")
	if more := len(lines) - briefLines; e.brief && more > 0 {
		lines = append(lines[:briefLines], "… "+plural(more, "more line"))
	}
	for _, line := range lines {
		added := e
		added.text = line
		t.entries = append(t.entries, &added)
	}
	return t.entries[len(t.entries)-1]
}

// backTo repeats the tool call's line when something else came after it, so what
// comes of it next is under it.
func (t *callTranscript) backTo(call *entry) {
	for e := t.entries[len(t.entries)-1]; e != nil; e = e.under {
		if e == call {
			return
		}
	}
	if call.under != nil {
		t.backTo(call.under)
	}
	t.entries = append(t.entries, &entry{text: "… " + call.text, style: quietText, brief: true, under: call.under})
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

// stands tells where the task stands, unless it's the last thing told already.
// where is "" while a call runs, and then it adds nothing.
func (t *callTranscript) stands(where string) {
	if where == "" || where == t.stood && len(t.entries) == t.toldAt {
		return
	}
	t.add("", entry{text: "\n" + where, style: boldText})
	t.stood, t.toldAt = where, len(t.entries)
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
		if text != "" {
			t.add(e.ID, entry{text: text, style: quietText, brief: true})
		}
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
// first field that's text, such as the command run or the file read. Agents
// usually give a tool's main field first, so it reads them in order, which a map
// would lose. It's the whole input when no field is text.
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

// lines are the transcript's on a screen of that width.
func (t *callTranscript) lines(width int) []string {
	var lines []string
	for _, e := range t.entries {
		lines = append(lines, e.lines(width)...)
	}
	return lines
}

// A transcriptPlace is where a line of the transcript starts in its text, which
// stays the same however wide the screen is.
type transcriptPlace struct {
	entry int // which entry it's in
	past  int // how much of the entry's text comes before it
}

// placeOf is the place of a line, drawn for that width.
func (t *callTranscript) placeOf(line, width int) transcriptPlace {
	for i, e := range t.entries {
		drawn := e.lines(width)
		if line < len(drawn) {
			past := 0
			for _, before := range drawn[:line] {
				past += letters(before)
			}
			return transcriptPlace{i, past}
		}
		line -= len(drawn)
	}
	return transcriptPlace{} // there's nothing in it yet
}

// lineOf is the line that holds a place, when drawn for that width.
func (t *callTranscript) lineOf(p transcriptPlace, width int) int {
	line := 0
	for _, e := range t.entries[:min(p.entry, len(t.entries))] {
		line += len(e.lines(width))
	}
	if p.entry >= len(t.entries) {
		return line // there's nothing in it yet, or the place is from an earlier transcript
	}
	for i, drawn := range t.entries[p.entry].lines(width) {
		if p.past -= letters(drawn); p.past < 0 {
			return line + i
		}
	}
	return line // it's blank
}

// letters is how many characters a line shows, but for its spaces, which are all
// that wrapping adds or drops.
func letters(line string) int {
	return utf8.RuneCountInString(strings.Join(strings.Fields(ansi.Strip(line)), ""))
}

// lines are the entry's, indented under the tool call it came of. They're kept
// until the width changes, since its text never does.
func (e *entry) lines(width int) []string {
	if e.drawnFor == width {
		return e.drawn
	}
	indent := ""
	for call := e.under; call != nil; call = call.under {
		indent += "  "
	}
	indent = indent[:min(len(indent), width/2)] // deep work leaves room for its text
	room := width - len(indent)
	lines := []string{cutWithEllipsis(e.text, room)}
	if !e.brief {
		// Wrap lets some lines with hyphens or odd spaces run past the room.
		lines = strings.Split(ansi.Hardwrap(ansi.Wrap(e.text, room, ""), room, true), "\n")
	}
	for i, line := range lines {
		lines[i] = indent + e.style.Render(line)
	}
	e.drawn, e.drawnFor = lines, width
	return lines
}
