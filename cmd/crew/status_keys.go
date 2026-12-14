package main

// The keys the live view takes. One table says what each key does: press runs
// it, the legend lists it, and the bar offers the ones it names. While the
// legend is open, its own keys, to scroll it and close it, are pressInLegend's,
// and while the user types a query to jump to a task, every key is the
// query's (status_jump.go).

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// binding is a key the view takes: the keys that press it, as bubbletea names
// them, and what it does.
type binding struct {
	keys []string
	// does is what the legend says it does.
	does string
	// bar is how the bar offers it, or "" when only the legend lists it.
	bar string
	// refuses is for an action, a key that acts on the cursor's line's task: it
	// says why the line doesn't take it, or "" when it does. It's nil for a key
	// that works on every line.
	refuses func(l shownLine) string
	act     func(m *liveStatus) tea.Cmd
}

// bindings are the keys the view takes, in the legend's order.
var bindings = []binding{
	{keys: []string{"up", "k"}, does: "move up a line", act: func(m *liveStatus) tea.Cmd { m.step(-1); return nil }},
	{keys: []string{"down", "j"}, does: "move down a line", act: func(m *liveStatus) tea.Cmd { m.step(1); return nil }},
	{keys: []string{"pgup"}, does: "move up a screen", act: func(m *liveStatus) tea.Cmd { m.page(-1); return nil }},
	{keys: []string{"pgdown"}, does: "move down a screen", act: func(m *liveStatus) tea.Cmd { m.page(1); return nil }},
	{keys: []string{"home", "g"}, does: "go to the first line", act: func(m *liveStatus) tea.Cmd { m.moveTo(0); return nil }},
	{keys: []string{"end", "G"}, does: "go to the last line", act: func(m *liveStatus) tea.Cmd { m.moveTo(len(m.shown) - 1); return nil }},
	{keys: []string{"left", "h"}, does: "close the line, or go up to the one it's under", act: func(m *liveStatus) tea.Cmd { m.closeOrUp(); return nil }},
	{keys: []string{"right", "l"}, does: "open the line", act: func(m *liveStatus) tea.Cmd { m.setOpen(true); return nil }},
	{keys: []string{"enter", "space"}, does: "open or close the line", act: func(m *liveStatus) tea.Cmd { m.toggle(); return nil }},
	{keys: []string{"s"}, does: "show the task in your pager", bar: "s show", act: (*liveStatus).showTask,
		refuses: func(l shownLine) string {
			if l.task == nil {
				return "s shows a task, and this line isn't one"
			}
			return ""
		}},
	{keys: []string{"o"}, does: "open the task's PR, or copy or show its URL where no browser can", bar: "o open PR", act: (*liveStatus).openPR,
		refuses: func(l shownLine) string {
			switch {
			case l.task == nil:
				return "o opens a task's PR, and this line isn't a task"
			case l.task.PR() == "":
				return l.task.ID() + " has no PR to open"
			}
			return ""
		}},
	{keys: []string{"/"}, does: "jump to a task by its number, part of its ID, or #PR",
		act: func(m *liveStatus) tea.Cmd { m.typing, m.typed = true, ""; return nil }},
	{keys: []string{"n"}, does: "go to the next task the jump matches", act: func(m *liveStatus) tea.Cmd { m.jumpAgain(); return nil }},
	{keys: []string{"r"}, does: "read the workers, branches, GitHub and the tick again now", act: (*liveStatus).refresh},
	{keys: []string{"t"}, does: "run crew tick now, as the timer does", act: (*liveStatus).tickNow},
	{keys: []string{"?"}, does: "show these keys", bar: "? keys", act: func(m *liveStatus) tea.Cmd { m.legendOpen, m.legendTop = true, 0; return nil }},
	{keys: []string{"q", "ctrl+c"}, does: "quit", bar: "q quit", act: func(*liveStatus) tea.Cmd { return tea.Quit }},
}

// refusal says why l doesn't take b, or is "" when it does.
func (b binding) refusal(l shownLine) string {
	if b.refuses == nil {
		return ""
	}
	return b.refuses(l)
}

// names is how the legend names b's keys: as bubbletea does, with arrows for
// the arrow keys.
func (b binding) names() string {
	names := make([]string, len(b.keys))
	for i, k := range b.keys {
		names[i] = cmp.Or(arrows[k], k)
	}
	return strings.Join(names, " ")
}

var arrows = map[string]string{"up": "↑", "down": "↓", "left": "←", "right": "→"}

// press runs what key does, on the line the cursor is on. An action the line
// doesn't take does nothing, and the view says why. While the legend is open,
// the keys are the legend's, and while the user types a query, the query's.
func (m *liveStatus) press(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	switch {
	case m.typing:
		return m.typeQuery(msg)
	case m.legendOpen:
		return m.pressInLegend(key)
	}
	i := slices.IndexFunc(bindings, func(b binding) bool { return slices.Contains(b.keys, key) })
	if i < 0 {
		return nil
	}
	b := bindings[i]
	l, _ := m.current()
	if why := b.refusal(l); why != "" {
		m.say(why)
		return nil
	}
	return b.act(m)
}

// barKeys are the keys the bar offers on the cursor's line: the actions the
// line takes, then the keys that work on every line.
func (m *liveStatus) barKeys() string {
	l, _ := m.current()
	var offered []string
	for _, b := range bindings {
		if b.bar != "" && b.refusal(l) == "" {
			offered = append(offered, b.bar)
		}
	}
	return strings.Join(offered, "  ")
}

// The legend lists every key the view takes, over the whole screen, with a
// bar of its own under it. While it's open, ↑↓ (or k j) scroll it when it's
// taller than the screen, ? q or esc close it, and ctrl+c quits. The view
// under it carries on as it was.

// pressInLegend runs a key while the legend is open.
func (m *liveStatus) pressInLegend(key string) tea.Cmd {
	switch key {
	case "ctrl+c":
		return tea.Quit
	case "?", "q", "esc":
		m.legendOpen = false
	case "up", "k":
		m.scrollLegend(-1)
	case "down", "j":
		m.scrollLegend(1)
	}
	return nil
}

// scrollLegend moves the legend a line up or down, and not past either end.
func (m *liveStatus) scrollLegend(by int) {
	m.legendTop = max(0, min(m.legendTop+by, len(bindings)-m.legendRows()))
}

// legendRows is how many of the legend's lines the screen shows at once: all
// of it but the legend's bar, and at least one.
func (m *liveStatus) legendRows() int { return max(1, m.height-1) }

// legend is the screen while the legend is open: a line for each key the view
// takes, from legendTop, then a bar that says how to close it and, when the
// legend is taller than the screen, which of its lines show. A screen that
// grew since the legend scrolled shows it from higher up, to fill the room.
func (m *liveStatus) legend() []string {
	width := 0
	for _, b := range bindings {
		width = max(width, lipgloss.Width(b.names()))
	}
	rows := m.legendRows()
	top := min(m.legendTop, max(0, len(bindings)-rows))
	var screen []string
	for _, b := range bindings[top:min(len(bindings), top+rows)] {
		names := b.names()
		pad := strings.Repeat(" ", width-lipgloss.Width(names))
		screen = append(screen, fit("  "+names+pad+"  "+b.does, m.width))
	}
	bar := "? close"
	if len(bindings) > rows {
		bar = fmt.Sprintf("↑↓ scroll  ? close   keys %d–%d of %d", top+1, top+len(screen), len(bindings))
	}
	for len(screen) < rows {
		screen = append(screen, "")
	}
	return append(screen, fit(bar, m.width))
}
