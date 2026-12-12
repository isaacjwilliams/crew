package main

import (
	tea "charm.land/bubbletea/v2"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// jumpTo types a query after /, and enter.
func jumpTo(m *liveStatus, query string) {
	press(m, "/")
	press(m, strings.Split(query, "")...)
	press(m, "enter")
}

// openStates is whether each line of the report is open, by its key, whether
// it's on show or not.
func openStates(m *liveStatus) map[string]bool {
	states := map[string]bool{}
	for _, l := range inTreeOrder(m.lines) {
		states[l.key] = m.isOpen(l.statusLine)
	}
	return states
}

// newlyOpen are the heads of the lines open in after and closed in before, in
// the report's order. A line that closed fails the test.
func newlyOpen(t *testing.T, m *liveStatus, before, after map[string]bool) []string {
	t.Helper()
	var heads []string
	for _, l := range inTreeOrder(m.lines) {
		switch was, is := before[l.key], after[l.key]; {
		case is && !was:
			heads = append(heads, l.head)
		case was && !is:
			t.Errorf("%q closed", l.head)
		}
	}
	return heads
}

// keyOf is the key of the report's line whose head is head, on show or not.
func keyOf(t *testing.T, m *liveStatus, head string) string {
	t.Helper()
	all := inTreeOrder(m.lines)
	i := slices.IndexFunc(all, func(l placedLine) bool { return l.head == head })
	if i < 0 {
		t.Fatalf("no line %q in the report", head)
	}
	return all[i].key
}

// cursorsTask is the ID of the task the cursor is on, or the line's head when
// it isn't a task's.
func cursorsTask(m *liveStatus) string {
	l, _ := m.current()
	if l.task == nil {
		return l.head
	}
	return l.task.ID()
}

// A query puts the cursor on the task it matches, by its number, part of its ID
// whatever the case, or its PR, wherever the task is, and opens the lines it's
// under, whether the view or the user closed them. It opens no other line, and
// closes none.
func TestLiveStatusJumpsToATaskWhereverItIs(t *testing.T) {
	r := liveReport(actionsLedger(t), "p")
	for _, tc := range []struct {
		name, query, task string
		closedByUser      []string // heads of lines the user closed first, in the order they closed them
		opens             []string // the beginnings of the heads of the lines the jump opens
	}{
		{"by its number, under a group's count", "7", "007-next", nil, []string{"… (2 more)"}},
		{"by its number with its zeros", "007", "007-next", nil, []string{"… (2 more)"}},
		{"by part of its ID in another case, in a closed goal and group", "IN-Flight", "001-in-flight",
			[]string{"in flight", "goal 001-launch"}, []string{"goal 001-launch", "in flight"}},
		{"under a stack the user closed", "011", "011-child", []string{"010-parent"}, []string{"010-parent"}},
		{"by its PR, in a stack under the drafts", "#47", "017-on-draft", nil, []string{"3 draft(s)"}},
		{"by its PR, in another project", "#3", "002-pr", nil, []string{"q: "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := liveOn(r)
			for _, head := range tc.closedByUser {
				goTo(t, m, head)
				press(m, "left")
			}
			m.moveTo(0)
			before := openStates(m)
			jumpTo(m, tc.query)
			if got := cursorsTask(m); got != tc.task {
				t.Errorf("%s goes to %s, want %s", tc.query, got, tc.task)
			}
			got := newlyOpen(t, m, before, openStates(m))
			if len(got) != len(tc.opens) {
				t.Fatalf("%s opened %q, want the lines that begin %q", tc.query, got, tc.opens)
			}
			for i, head := range got {
				if !strings.HasPrefix(head, tc.opens[i]) {
					t.Errorf("%s opened %q, want the lines that begin %q", tc.query, got, tc.opens)
				}
			}
		})
	}
}

// onAfter is the task the cursor is on and what the view says.
type onAfter struct{ task, says string }

func (o onAfter) String() string { return o.task + ", saying " + strconv.Quote(o.says) }

// where is the task the cursor is on, and what the view says.
func where(m *liveStatus) onAfter { return onAfter{cursorsTask(m), m.said} }

// stepsThrough jumps to query, then presses n, and fails the test unless the
// view is where want says after the jump and after each n.
func stepsThrough(t *testing.T, m *liveStatus, query string, want []onAfter) {
	t.Helper()
	jumpTo(m, query)
	for i, w := range want {
		if i > 0 {
			press(m, "n")
		}
		if got := where(m); got != w {
			t.Errorf("after the jump to %s and %d n, the view is on %v, want %v", query, i, got, w)
		}
	}
}

// Where several tasks match, the cursor goes to the first after it, n to the
// next one and round to the first after the last, and the view says which of
// how many it's on. Task numbers repeat across projects, and both match.
func TestLiveStatusStepsThroughTheTasksAJumpMatches(t *testing.T) {
	c := actionsLedger(t)
	reportTask(t, c, "q", "012-elsewhere", false, "status: ready")
	m := liveOn(liveReport(c, "p"))
	ofNext := func(n int) string { return fmt.Sprintf(`%d of 7 tasks that match "next": n goes to the next`, n) }

	stepsThrough(t, m, "next", []onAfter{{"002-next", ofNext(1)}, {"003-next", ofNext(2)}, {"004-next", ofNext(3)},
		{"005-next", ofNext(4)}, {"006-next", ofNext(5)}, {"007-next", ofNext(6)}, {"008-next", ofNext(7)}, {"002-next", ofNext(1)}})

	goTo(t, m, "005-next")
	jumpTo(m, "next")
	if got, w := where(m), (onAfter{"006-next", ofNext(5)}); got != w {
		t.Errorf("from 005-next, the jump is on %v, want %v", got, w)
	}

	m.moveTo(0)
	stepsThrough(t, m, "012", []onAfter{
		{"012-idea", `1 of 2 tasks that match "012": n goes to the next`},
		{"012-elsewhere", `2 of 2 tasks that match "012": n goes to the next`},
		{"012-idea", `1 of 2 tasks that match "012": n goes to the next`},
	})

	jumpTo(m, "13")
	if got, w := where(m), (onAfter{"013-risky", `the only task that matches "13"`}); got != w {
		t.Errorf("the jump to 13 is on %v, want %v", got, w)
	}
}

// n before any jump says there's nothing to go on from, and stays put.
func TestLiveStatusSaysNHasNothingToGoOnBeforeAJump(t *testing.T) {
	m, _ := actionsView(t)
	goTo(t, m, "005-next")
	press(m, "n")
	if got, want := where(m), (onAfter{"005-next", "no jump to go on from: / starts one"}); got != want {
		t.Errorf("n before a jump leaves the view on %v, want %v", got, want)
	}
}

// A query nothing matches says so, and moves nothing and opens nothing, nor
// does a jump the user cancels. Lines a jump opened stay open after it. A bare
// number is never a PR's (011-child's is #41), and #N never a task's number.
func TestLiveStatusLeavesTheViewAsItWasWhenAJumpFindsNothing(t *testing.T) {
	m := liveOn(liveReport(actionsLedger(t), "p"))
	goTo(t, m, "013-risky")
	jumpTo(m, "7")
	press(m, "j")
	cursor, top, states := m.cursor, m.top, openStates(m)
	for _, query := range []string{"zzz", "999", "41", "#7", "#next"} {
		jumpTo(m, query)
		if want := "no task matches " + strconv.Quote(query); m.said != want {
			t.Errorf("the jump to %s says %q, want %q", query, m.said, want)
		}
		if m.cursor != cursor || m.top != top || !maps.Equal(openStates(m), states) {
			t.Errorf("the jump to %s, which matches nothing, moved the cursor or the screen, or opened or closed a line", query)
		}
	}
	press(m, "/", "0", "0", "7", "esc")
	if m.typing || m.said != "" || m.cursor != cursor || m.top != top || !maps.Equal(openStates(m), states) {
		t.Errorf("a cancelled jump changed the view: typing %v, saying %q", m.typing, m.said)
	}
	if !states[keyOf(t, m, "… (2 more)")] {
		t.Error("the line the jump to 7 opened closed again")
	}
}

// While the user types a query, the keys they type go into it, and none does
// what it does in the view: q doesn't quit, o opens nothing, ? shows no legend.
// Once the jump ends, each key does what it did.
func TestLiveStatusTakesTheViewsKeysIntoAQuery(t *testing.T) {
	m, c := actionsView(t)
	goTo(t, m, "013-risky")
	cursor, states := m.cursor, openStates(m)
	press(m, "/")
	for _, key := range []string{"q", "o", "s", "?", "r", "j", "k", "G", "h", "l", "n", "/", "#", "down", "left"} {
		if cmd := press(m, key); cmd != nil {
			t.Errorf("%s, typed in a query, ran something", key)
		}
	}
	press(m, "backspace")
	if bar := uncolored(screen(m)[len(screen(m))-1]); !strings.HasPrefix(bar, "jump to: qos?rjkGhln/") || !strings.HasSuffix(bar, "enter jump  esc cancel") {
		t.Errorf("while typing, the bar is %q, want the query typed and how to end it", bar)
	}
	if m.cursor != cursor || m.legendOpen || !maps.Equal(openStates(m), states) || fakesOf(c).gh.Opened != nil {
		t.Error("the keys typed in a query moved the cursor, folded a line, showed the legend or opened a PR")
	}
	press(m, "esc")
	press(m, "j")
	if m.cursor != cursor+1 {
		t.Errorf("after the jump, j moved the cursor from line %d to %d, want %d", cursor, m.cursor, cursor+1)
	}
	if !quits(press(m, "q")) {
		t.Error("after the jump, q doesn't quit")
	}
	press(m, "/", "a")
	if !quits(press(m, "ctrl+c")) {
		t.Error("ctrl+c doesn't quit while the user types a query")
	}
}

// The legend lists the jump's keys.
func TestLiveStatusLegendListsTheJumpsKeys(t *testing.T) {
	m, _ := actionsView(t)
	press(m, "?")
	legend := words(strings.Join(m.legend(), " "))
	for _, entry := range []string{"/ jump to a task", "n go to the next task the jump matches"} {
		if !strings.Contains(legend, entry) {
			t.Errorf("the legend doesn't list %q: %s", entry, legend)
		}
	}
}

// Text pasted into a query goes into it, on one line, as if typed.
func TestLiveStatusTakesAPasteIntoAQuery(t *testing.T) {
	m, _ := actionsView(t)
	goTo(t, m, "013-risky")
	press(m, "/")
	m.Update(tea.PasteMsg{Content: "007-next\n"})
	if m.typed != "007-next" {
		t.Errorf("after the paste, the query is %q, want 007-next on one line", m.typed)
	}
	press(m, "enter")
	if got := cursorsTask(m); got != "007-next" {
		t.Errorf("the pasted query went to %s, want 007-next", got)
	}
}

// A report that comes in while the user types a query, or after a jump, leaves
// the query as it was and the cursor on the same task.
func TestLiveStatusKeepsAJumpAcrossReports(t *testing.T) {
	c := actionsLedger(t)
	m := liveOn(liveReport(c, "p"))
	goTo(t, m, "013-risky")
	press(m, "/", "0", "0")
	reportTask(t, c, "p", "010-also", false, "status: working", "base: main")
	m.Update(reportBuilt{report: liveReport(c, "p")})
	if !m.typing || m.typed != "00" || cursorsTask(m) != "013-risky" {
		t.Errorf("after a report mid-query, the query is %q (typing %v) on %s, want 00 still typed on 013-risky", m.typed, m.typing, cursorsTask(m))
	}
	press(m, "7", "enter")
	if cursorsTask(m) != "007-next" {
		t.Fatalf("the jump to 007 went to %s", cursorsTask(m))
	}
	reportTask(t, c, "p", "010-again", false, "status: working", "base: main")
	m.Update(reportBuilt{report: liveReport(c, "p")})
	if cursorsTask(m) != "007-next" {
		t.Errorf("after a report, the cursor is on %s, want 007-next, where the jump left it", cursorsTask(m))
	}
	press(m, "n")
	if got, w := where(m), (onAfter{"007-next", `the only task that matches "007"`}); got != w {
		t.Errorf("after a report, n is on %v, want %v", got, w)
	}
}
