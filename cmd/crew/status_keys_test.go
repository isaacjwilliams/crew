package main

import (
	"errors"
	"maps"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// everyKindOfLine are views, every line opened, that between them show each
// kind of line the live view has: actionsLedger's p, read-only, the same ledger
// with the other projects as the plain text counts them, and a ledger with no
// projects.
func everyKindOfLine(t *testing.T) []*liveStatus {
	t.Helper()
	atDesk(t)
	c := actionsLedger(t)
	r := liveReport(c, "p")
	r.ReadOnlyOn = "laptop"
	views := []*liveStatus{liveOn(r), liveOn(readReport(c, "p")), liveOn(statusReport{})}
	for _, v := range views {
		v.feed.openPR = c.openPR
		openAll(v)
	}
	return views
}

// offeredOn is what the bar should offer on l: s on a task, o on one with a PR,
// then the keys that work on every line.
func offeredOn(l shownLine) string {
	var keys []string
	if l.task != nil {
		keys = append(keys, "s show")
		if l.task.PR() != "" {
			keys = append(keys, "o open PR")
		}
	}
	return strings.Join(append(keys, "? keys", "q quit"), "  ")
}

// On each kind of line, the bar drawn at 80 columns offers the actions that line
// takes and the keys that work on every line, whole, however long the rest of
// the bar gets.
func TestLiveStatusBarOffersTheKeysTheCursorsLineTakes(t *testing.T) {
	states := []struct {
		name string
		set  func(m *liveStatus)
	}{
		{"with nothing more to say", func(m *liveStatus) {}},
		{"while reading GitHub", func(m *liveStatus) { m.readingGitHub.running = true }},
		{"with the tick a day off, its words at their longest", func(m *liveStatus) {
			m.reads.tick = &tickRead{service: tickService{next: tenOClock.Add(24 * time.Hour)}}
		}},
		{"with the settings error", func(m *liveStatus) {
			m.settingsErr = errors.New(`crew.env:1: want KEY=value, got "MAX_WORKERS = 6"`)
		}},
		{"with all of them", func(m *liveStatus) {
			m.readingGitHub.running = true
			m.reads.tick = &tickRead{service: tickService{next: tenOClock.Add(24 * time.Hour)}}
			m.settingsErr = errors.New(`crew.env:1: want KEY=value, got "MAX_WORKERS = 6"`)
		}},
	}
	seen := map[lineKind]bool{}
	for _, m := range everyKindOfLine(t) {
		m.now = func() time.Time { return tenOClock }
		for i, l := range m.shown {
			seen[l.kind] = true
			m.moveTo(i)
			for _, state := range states {
				state.set(m)
				shows := terminal(t, drawnWithoutColour(t, m, 80, 24), 80, 24)
				if bar, want := shows[len(shows)-1], offeredOn(l); !strings.HasSuffix(bar, "   "+want) {
					t.Errorf("on %q %s, the bar at 80 columns is %q, want it to end with %q", l.head, state.name, bar, want)
				}
				m.readingGitHub.running, m.reads.tick, m.settingsErr = false, nil, nil
			}
		}
	}
	if len(seen) != int(lineWarning)+1 {
		t.Errorf("the views show %d kinds of line, want all %d", len(seen), lineWarning+1)
	}
}

// An action the cursor's line doesn't take runs nothing, changes nothing and
// says why: o on a task without a PR, and on each line that isn't a task.
func TestLiveStatusSaysWhyALineDoesntTakeAnAction(t *testing.T) {
	for _, m := range everyKindOfLine(t) {
		opened := 0
		m.feed.openPR = func(string) prOpening { opened++; return prOpening{} }
		for i, l := range m.shown {
			if l.task != nil && l.task.PR() != "" {
				continue
			}
			m.moveTo(i)
			cursor, top, open, lines := m.cursor, m.top, maps.Clone(m.open), len(m.shown)
			cmd := press(m, "o")
			if cmd != nil || opened > 0 {
				t.Errorf("o on %q ran something", l.head)
			}
			if m.cursor != cursor || m.top != top || !maps.Equal(m.open, open) || len(m.shown) != lines {
				t.Errorf("o on %q moved the cursor or the screen, or folded a line", l.head)
			}
			want := "o opens a task's PR, and this line isn't a task"
			if l.task != nil {
				want = l.task.ID() + " has no PR to open"
			}
			if m.said != want {
				t.Errorf("o on %q says %q, want %q", l.head, m.said, want)
			}
		}
	}
}

// The view takes no key the legend doesn't list: any other key, on a task's
// line or on one that folds, changes nothing on the screen and runs nothing.
func TestTheLegendListsEveryKeyTheViewTakes(t *testing.T) {
	taken := map[string]bool{}
	for _, b := range bindings {
		for _, k := range b.keys {
			taken[k] = true
		}
	}
	var probes []tea.KeyPressMsg
	for r := rune(0x21); r < 0x7f; r++ {
		probes = append(probes, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	for r := 'a'; r <= 'z'; r++ {
		probes = append(probes, tea.KeyPressMsg{Code: r, Mod: tea.ModCtrl})
	}
	for _, code := range []rune{tea.KeyUp, tea.KeyDown, tea.KeyLeft, tea.KeyRight, tea.KeyEnter, tea.KeySpace, tea.KeyEscape,
		tea.KeyTab, tea.KeyBackspace, tea.KeyDelete, tea.KeyInsert, tea.KeyHome, tea.KeyEnd, tea.KeyPgUp, tea.KeyPgDown, tea.KeyF1} {
		probes = append(probes, tea.KeyPressMsg{Code: code})
	}
	m, _ := actionsView(t)
	for _, line := range []string{"013-risky", "goal 001-launch"} {
		goTo(t, m, line)
		for _, key := range probes {
			if taken[key.String()] {
				continue
			}
			before := m.View().Content
			if _, cmd := m.Update(key); cmd != nil || m.View().Content != before {
				t.Errorf("on %s, %s does something, and the legend doesn't list it", line, key)
			}
		}
	}
}

// Each key does one thing: press runs the first binding that holds a key, so
// one bound twice would never run its second binding.
func TestNoKeyIsBoundTwice(t *testing.T) {
	boundTo := map[string]string{}
	for _, b := range bindings {
		for _, k := range b.keys {
			if does, ok := boundTo[k]; ok {
				t.Errorf("%s is bound to %q and to %q", k, does, b.does)
			}
			boundTo[k] = b.does
		}
	}
}

// ? opens the legend over the view, and ?, q or esc close it, leaving the view
// as it was: the keys pressed while it's open go to the legend, not the view.
func TestLiveStatusLegendLeavesTheViewAsItWas(t *testing.T) {
	m, c := actionsView(t)
	goTo(t, m, "013-risky")
	before, open := m.View().Content, maps.Clone(m.open)
	for _, closeKey := range []string{"?", "q", "esc"} {
		press(m, "?")
		if !strings.Contains(m.View().Content, "show these keys") {
			t.Fatalf("? doesn't show the legend:\n%s", m.View().Content)
		}
		for _, key := range []string{"j", "down", "left", "enter", "s", "o", "r", "G"} {
			if cmd := press(m, key); cmd != nil {
				t.Errorf("%s over the legend ran something", key)
			}
		}
		if cmd := press(m, closeKey); cmd != nil {
			t.Errorf("%s ran something as it closed the legend", closeKey)
		}
		if got := m.View().Content; got != before || !maps.Equal(m.open, open) {
			t.Errorf("after the legend, closed with %s, the view is\n%s\nwant it as it was:\n%s", closeKey, got, before)
		}
	}
	if opened := fakesOf(c).gh.Opened; opened != nil {
		t.Errorf("o over the legend opened %v", opened)
	}
	press(m, "?")
	if !quits(press(m, "ctrl+c")) {
		t.Error("ctrl+c over the legend doesn't quit")
	}
}

// At 80 columns and any height down to 4 rows, every line of the legend shows
// whole on one screen or another as ↓ scrolls it, and its bar says how to close
// it on each.
func TestLiveStatusLegendReadsWholeOnAShortScreen(t *testing.T) {
	m, _ := actionsView(t)
	press(m, "?")
	for _, height := range []int{24, 12, 10, 4} {
		m.legendTop = 0
		read := map[string]bool{}
		for range bindings {
			shows := terminal(t, drawnWithoutColour(t, m, 80, height), 80, height)
			if bar := shows[height-1]; !strings.Contains(bar, "? close") {
				t.Errorf("at %d rows, the legend's bar is %q, want it to say how to close it", height, bar)
			}
			for _, line := range shows[:height-1] {
				read[strings.Join(strings.Fields(line), " ")] = true
			}
			press(m, "down")
		}
		for _, b := range bindings {
			if entry := b.names() + " " + b.does; !read[entry] {
				t.Errorf("at %d rows, the legend never shows %q whole", height, entry)
			}
		}
	}
}

// A legend scrolled down on a short screen shows all of itself once the screen
// grows tall enough for it.
func TestLiveStatusLegendShowsWholeOnceTheScreenGrows(t *testing.T) {
	m, _ := actionsView(t)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 4})
	press(m, "?")
	for range bindings {
		press(m, "down")
	}
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if shows := m.View().Content; !strings.Contains(shows, bindings[0].does) {
		t.Errorf("after the screen grew, the legend doesn't show its first line:\n%s", shows)
	}
}

// Over the legend, the wheel scrolls the legend and a click does nothing, so
// the view under it is as it was when the legend closes.
func TestLiveStatusLegendTakesTheMouse(t *testing.T) {
	m := mouseOn(t, tea.WindowSizeMsg{Width: 80, Height: 6})
	before, cursor, open := m.View().Content, m.cursor, maps.Clone(m.open)
	press(m, "?")
	wheeled(m, tea.MouseWheelDown, 2)
	if m.legendTop != 2 {
		t.Errorf("two turns of the wheel over the legend scrolled it to its line %d, want 2", m.legendTop)
	}
	clicked(m, m.width-1, len(m.headings)+startOf(m, 2))
	if m.cursor != cursor {
		t.Errorf("a click over the legend moved the cursor from line %d to %d", cursor, m.cursor)
	}
	press(m, "?")
	if got := m.View().Content; got != before || !maps.Equal(m.open, open) {
		t.Errorf("after the mouse over the legend, the view is\n%s\nwant it as it was:\n%s", got, before)
	}
}

// What an action says while the legend covers the view shows once the legend
// closes: the keys pressed over the legend don't take it away.
func TestLiveStatusSaysWhatHappenedUnderTheLegendOnceItCloses(t *testing.T) {
	m, _ := actionsView(t)
	goTo(t, m, "013-risky")
	opening := press(m, "o")
	press(m, "?")
	settle(m, opening)
	press(m, "down")
	press(m, "esc")
	if want := "opened 013-risky's PR in your browser: " + m.shown[m.cursor].task.PR(); m.said != want {
		t.Errorf("after the legend closed, the view says %q, want %q", m.said, want)
	}
}
