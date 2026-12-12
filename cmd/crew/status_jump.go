package main

// Jumping to a task in the live view. / starts a query, typed on the bar;
// enter puts the cursor on the first task after it that the query matches,
// and opens every line above that task, so it's on show. n goes to the next
// one, round to the first after the last. A query matches across the whole
// report, closed lines and other projects included.

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// matches is whether the query q matches task t: #N its PR's number, a bare
// number its own number (7 and 007 are both 007-…), and anything else a part
// of its ID, whatever the case.
func matches(q string, t *Task) bool {
	if pr, ok := strings.CutPrefix(q, "#"); ok {
		return t.PR() != "" && sameNumber(pr, t.PRNumber())
	}
	if allDigits.MatchString(q) {
		n, ok := fileNumber(t.Path)
		return ok && sameNumber(q, strconv.Itoa(n))
	}
	return strings.Contains(strings.ToLower(t.ID()), strings.ToLower(q))
}

// sameNumber is whether a and b are the same whole number, so 007 is 7.
func sameNumber(a, b string) bool {
	x, errA := strconv.Atoi(a)
	y, errB := strconv.Atoi(b)
	return errA == nil && errB == nil && x == y
}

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
			add(l.kids, append(under[:len(under):len(under)], l.key))
		}
	}
	add(lines, nil)
	return all
}

// jump puts the cursor on the first task after it that q matches, round to
// the first when none after it does, and opens every line above that task.
// It says which of the tasks that match it's on, or that none does, and then
// changes nothing.
func (m *liveStatus) jump(q string) {
	all := inTreeOrder(m.lines)
	from := -1
	if l, ok := m.current(); ok {
		from = slices.IndexFunc(all, func(p placedLine) bool { return p.key == l.key })
	}
	var found []int
	for i, l := range all {
		if l.task != nil && matches(q, l.task) {
			found = append(found, i)
		}
	}
	if len(found) == 0 {
		m.say(fmt.Sprintf("no task matches %q", q))
		return
	}
	nth := max(0, slices.IndexFunc(found, func(i int) bool { return i > from }))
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
	if m.query == "" {
		m.say("n goes to the next task a jump matches, and there's been no jump: / starts one")
		return
	}
	m.jump(m.query)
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
			m.query = q
			m.jump(q)
		}
	case "backspace":
		typed := []rune(m.typed)
		m.typed = string(typed[:max(0, len(typed)-1)])
	default:
		m.typed += key.Text
	}
	return nil
}

// prompt is the bar while the user types a query: what they've typed so far,
// and the keys that end it.
func (m *liveStatus) prompt() string {
	keys := "   enter jump  esc cancel"
	return cutWithEllipsis("jump to: "+m.typed, max(0, m.width-lipgloss.Width(keys))) + keys
}
