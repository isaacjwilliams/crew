package main

// The transcript of a task's calls: what each call did, as its events tell it,
// crew's own lines, and where the task stands between calls. It's for a live
// view: lines is what to draw, and placeOf and lineOf keep a reader who scrolled
// up at the same text when the width changes.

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
	stood      string            // where the task stands, while that's the last thing told
}

// An entry is one line of what the transcript tells.
type entry struct {
	text  string
	style lipgloss.Style
	brief bool   // whether only its text's first briefLines lines are told, each cut to the screen's width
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
	boldText    = lipgloss.NewStyle().Bold(true)  // tool calls, where the task stands, and what the view itself says
	quietText   = lipgloss.NewStyle().Faint(true) // tool results, and what's said about the call
)

// add puts an entry like e at the end for each line of e's text, and returns the
// last. They go under the tool call with the ID parent when they came of one:
// they're its result, or what the subagent it started did (an event's Agent).
func (t *callTranscript) add(parent string, e entry) *entry {
	if call, ok := t.tools[parent]; ok {
		t.backTo(call)
		e.under = call
	}
	t.stood = ""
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
// comes of it next is under it. The repeat is only a line to read: what comes
// next is still under call itself.
func (t *callTranscript) backTo(call *entry) {
	if t.endsUnder(call) {
		return
	}
	if call.under != nil {
		t.backTo(call.under)
	}
	t.entries = append(t.entries, &entry{text: "… " + call.text, style: quietText, brief: true, under: call.under})
}

// endsUnder says whether the last entry is the tool call or came of it.
func (t *callTranscript) endsUnder(call *entry) bool {
	for e := t.entries[len(t.entries)-1]; e != nil; e = e.under {
		if e == call {
			return true
		}
	}
	return false
}

// newCall starts a call's part of the transcript, with nothing in the background
// yet: nothing the call before left there is told as ending.
func (t *callTranscript) newCall(heading string) {
	t.background = agent.Background{}
	t.add("", entry{text: heading, style: callHeading})
}

// crewSaid adds texts of crew's own, a line at a time.
func (t *callTranscript) crewSaid(texts ...string) {
	for _, text := range texts {
		for line := range strings.Lines(text) {
			t.add("", entry{text: "crew: " + line, style: crewsLines})
		}
	}
}

// stands tells where the task stands, after a blank line, unless it's the last
// thing told already. where is "" while a call runs, and then it adds nothing.
func (t *callTranscript) stands(where string) {
	if where == "" || where == t.stood {
		return
	}
	t.add("", entry{text: "\n" + where, style: boldText})
	t.stood = where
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
		for _, started := range onlyIn(e, t.background) {
			t.add("", entry{text: "started in the background: " + started, style: quietText})
		}
		for _, ended := range onlyIn(t.background, e) {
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

// onlyIn describes the background work that's in a and not in b.
func onlyIn(a, b agent.Background) []string {
	var work []string
	for i, id := range a.IDs {
		if !slices.Contains(b.IDs, id) {
			work = append(work, a.Running[i])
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
// change its colours, as a command's output may. It goes line by line, so
// a terminal code that's cut short hides only the rest of its own line.
func printable(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return -1
			}
			return r
		}, strings.ReplaceAll(ansi.Strip(line), "\t", "    "))
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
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
// stays the same however wide the screen is. Spaces don't count, since wrapping
// adds and drops them, and nothing else.
type transcriptPlace struct {
	entry  int // which entry it's in
	before int // how many of the entry's characters come before it, but for spaces
}

// placeOf is the place of a line, drawn for that width.
func (t *callTranscript) placeOf(line, width int) transcriptPlace {
	for i, e := range t.entries {
		drawn := e.lines(width)
		if line < len(drawn) {
			before := 0
			for _, earlier := range drawn[:line] {
				before += nonSpaces(earlier)
			}
			return transcriptPlace{i, before}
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
		if p.before -= nonSpaces(drawn); p.before < 0 {
			return line + i
		}
	}
	return line // it's blank
}

// nonSpaces is how many characters a line shows, but for its spaces.
func nonSpaces(line string) int {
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
	var lines []string
	if e.brief {
		lines = []string{cutWithEllipsis(e.text, room)}
	} else {
		// Wrap lets some lines with hyphens or odd spaces run past the room.
		lines = strings.Split(ansi.Hardwrap(ansi.Wrap(e.text, room, ""), room, true), "\n")
		// It also puts a blank line before a long word that's indented.
		if nonSpaces(e.text) > 0 {
			lines = slices.DeleteFunc(lines, func(line string) bool { return nonSpaces(line) == 0 })
		}
	}
	for i, line := range lines {
		lines[i] = indent + e.style.Render(line)
	}
	e.drawn, e.drawnFor = lines, width
	return lines
}
