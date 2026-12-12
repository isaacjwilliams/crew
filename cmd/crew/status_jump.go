package main

// Jumping to a task in the live view. / starts a query, typed on the bar;
// enter puts the cursor on the first task after it that the query names, as a
// command's argument does (namedBy), and opens every line above that task, so
// it's on show. n goes to the next
// one, round to the first after the last. A query matches across the whole
// report, closed lines and other projects included.

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// placedLine is a line of the report with the keys of the lines it's under,
// the outermost first.
type placedLine struct {
	statusLine
	under []string
}

// inTreeOrder is every line of the report, whether it's on show or not, in the
// order the view lists them once every line is open.
func inTreeOrder(lines []statusLine) []placedLine {
	var all []placedLine
	var add func(lines []statusLine, under []string)
	add = func(lines []statusLine, under []string) {
		for _, l := range lines {
			all = append(all, placedLine{l, under})
			add(l.kids, append(slices.Clone(under), l.key))
		}
	}
	add(lines, nil)
	return all
}

// jump puts the cursor on the first task after it that q matches, round to
// the first when none after it does, and opens every line above that task.
// "After" is in the order of the whole report, closed lines included. It says
// which of the tasks that match it's on. When none does, it says so and
// changes nothing.
func (m *liveStatus) jump(q string) {
	all := inTreeOrder(m.lines)
	from := -1
	if l, ok := m.current(); ok {
		from = slices.IndexFunc(all, func(p placedLine) bool { return p.key == l.key })
	}
	var found []int
	for i, l := range all {
		if l.task != nil && l.task.namedBy(q) {
			found = append(found, i)
		}
	}
	if len(found) == 0 {
		m.say(fmt.Sprintf("no task matches %q", q))
		return
	}
	nth := slices.IndexFunc(found, func(i int) bool { return i > from })
	if nth < 0 {
		nth = 0 // none after the cursor: round to the first
	}
	to := all[found[nth]]
	for _, key := range to.under {
		m.open[key] = true
	}
	m.layOut()
	m.moveTo(m.indexOf(to.key))
	if len(found) == 1 {
		m.say(fmt.Sprintf("the only task that matches %q", q))
	} else {
		m.say(fmt.Sprintf("%d of %d tasks that match %q: n goes to the next", nth+1, len(found), q))
	}
}

// jumpAgain runs the last query again, from the cursor: n.
func (m *liveStatus) jumpAgain() {
	if m.lastQuery == "" {
		m.say("no jump to go on from: / starts one")
		return
	}
	m.jump(m.lastQuery)
}

// While the user types a query, every key they type goes into it: enter jumps,
// esc leaves the query, backspace takes back the last character, and ctrl+c
// still quits. No other key does anything.

// typeQuery runs a key while the user types a query.
func (m *liveStatus) typeQuery(key tea.KeyPressMsg) tea.Cmd {
	switch key.String() {
	case "ctrl+c":
		return tea.Quit
	case "esc":
		m.typing = false
	case "enter":
		m.typing = false
		if q := strings.TrimSpace(m.typed); q != "" {
			m.lastQuery = q
			m.jump(q)
		}
	case "backspace":
		typed := []rune(m.typed)
		m.typed = string(typed[:max(0, len(typed)-1)])
	default:
		m.typed += key.Text // empty for a key that types nothing, such as an arrow
	}
	return nil
}

// pasteIntoQuery adds pasted text to the query being typed, on one line, as if
// the user had typed it. The view takes a paste only into a query.
func (m *liveStatus) pasteIntoQuery(text string) {
	if m.typing {
		m.typed += strings.Join(strings.Fields(text), " ")
	}
}
