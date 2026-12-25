package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// says is a line's fields, as the plain text has them, for a test that looks
// for a value in any of them.
func says(l statusLine) string { return strings.Join(texts(l.fields), "  ") }

// showsLive is a line's fields as the live view shows them without color.
func showsLive(l statusLine) string {
	var lives []string
	for _, f := range l.fields {
		lives = append(lives, uncolored(f.live))
	}
	return strings.Join(lives, "  ")
}

// liveReport is the report the live view builds on c's ledger for scope, from
// one round of its reads. (Its error only says the test ledger has no shared
// settings to read again.)
func liveReport(c *Crew, scope string) statusReport {
	feed := feedOf(c, scope, othersInFull, false)
	r, _ := feed.build(statusReads{prs: feed.readPRs(), workers: feed.listWorkers(), branches: feed.readBranches()})
	return r
}

// liveOn is the live view showing r, as it is once its first report comes in.
func liveOn(r statusReport) *liveStatus {
	m := newLiveStatus(statusFeed{})
	m.Update(reportBuilt{report: r})
	return m
}

// keyCodes are the keys press takes by name.
var keyCodes = map[string]rune{"up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft, "right": tea.KeyRight,
	"enter": tea.KeyEnter, "end": tea.KeyEnd, "home": tea.KeyHome, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown,
	"esc": tea.KeyEscape, "backspace": tea.KeyBackspace}

// press sends keys to the view, as a person types them, and returns the last
// key's command.
func press(m *liveStatus, keys ...string) tea.Cmd {
	var cmd tea.Cmd
	for _, k := range keys {
		key := tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
		if code, ok := keyCodes[k]; ok {
			key = tea.KeyPressMsg{Code: code}
		}
		_, cmd = m.Update(key)
	}
	return cmd
}

// lineOf is where the line that ends with text is on show, or -1.
func lineOf(m *liveStatus, text string) int {
	return slices.IndexFunc(m.shown, func(l shownLine) bool { return strings.HasSuffix(l.head, text) })
}

// goTo puts the cursor on the line that ends with text.
func goTo(t *testing.T, m *liveStatus, text string) {
	t.Helper()
	i := lineOf(m, text)
	if i < 0 {
		t.Fatalf("no line %q on show", text)
	}
	m.moveTo(i)
}

// openAll opens every line.
func openAll(m *liveStatus) {
	_, keys := treeOf(m.lines)
	for _, k := range keys {
		m.open[k] = true
	}
	m.layOut()
}

// screen is what the view shows, a line each, with the cursor's style left in.
func screen(m *liveStatus) []string {
	return strings.Split(m.View().Content, "\n")
}

// body is the screen lines that show the report's lines, between the headings
// and the strip.
func body(m *liveStatus) []string {
	lines := screen(m)
	return lines[len(m.headings) : len(lines)-1-len(m.saying())-len(m.strip())]
}

// stripOn is the screen lines the strip takes, above what the view says and
// the bar.
func stripOn(m *liveStatus) []string {
	lines := screen(m)
	end := len(lines) - 1 - len(m.saying())
	return lines[end-len(m.strip()) : end]
}

// ansiCodes are the escapes that style the view: its colors and the cursor's
// line.
var ansiCodes = regexp.MustCompile(`\x1b\[[0-9;:]*m`)

// uncolored is s as a screen without color shows it.
func uncolored(s string) string { return ansiCodes.ReplaceAllString(s, "") }

// uncoloredLines are lines as a screen without color shows them.
func uncoloredLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		out = append(out, uncolored(l))
	}
	return out
}

// unmarked is a screen line without the mark at its left edge, uncolored.
func unmarked(line string) string {
	runes := []rune(uncolored(line))
	return string(runes[min(markWidth, len(runes)):])
}

// words is a line's words, without the tree's markers or the cursor's style.
func words(line string) string {
	line = uncolored(line)
	return strings.Join(strings.FieldsFunc(line, func(r rune) bool {
		return r == ' ' || r == '▸' || r == '▾'
	}), " ")
}

func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// settle runs the commands the view gives one at a time, and hands the view
// their messages, until it gives no more.
func settle(m *liveStatus, cmd tea.Cmd) {
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		cmd, queue = queue[0], queue[1:]
		if cmd == nil {
			continue
		}
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		_, then := m.Update(msg)
		queue = append(queue, then)
	}
}

// inBackground runs the commands the view gives each on its own, as bubbletea
// does, and sends their messages to msgs.
func inBackground(cmd tea.Cmd, msgs chan<- tea.Msg) {
	if cmd == nil {
		return
	}
	go func() {
		msg := cmd()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, c := range batch {
				inBackground(c, msgs)
			}
			return
		}
		msgs <- msg
	}()
}

// next is the next message a command in the background sends.
func next(t *testing.T, msgs <-chan tea.Msg) tea.Msg {
	t.Helper()
	select {
	case msg := <-msgs:
		return msg
	case <-time.After(10 * time.Second):
		t.Fatal("no command the view gave has finished")
		return nil
	}
}

// release lets one of the feed's builds finish.
func release(t *testing.T, letBuild chan<- struct{}) {
	t.Helper()
	select {
	case letBuild <- struct{}{}:
	case <-time.After(10 * time.Second):
		t.Fatal("the view isn't building a report")
	}
}

// tenOClock is when the tests' views open.
var tenOClock = time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)

func TestLiveStatusShowsWhatTheTextShows(t *testing.T) {
	c := fullStatusLedger(t)
	text := readReport(c, "p")
	text.ReadOnlyOn = "laptop"
	r := liveReport(c, "p")
	r.ReadOnlyOn = "laptop"
	m := liveOn(r)
	m.Update(tea.WindowSizeMsg{Width: 400, Height: 200})
	openAll(m)
	var view []string
	for _, l := range screen(m) {
		view = append(view, words(unmarked(l)))
	}
	// Every line the text prints is a line of the view, as the text words it:
	// the headings, each project's and goal's line, every task with its status,
	// worker, PR, model, effort and notes, and the counts. The view has no
	// heading over the other projects: what waits in each is on its own line.
	headings := len(m.headings)
	lines := slices.Clone(view[:headings])
	for _, l := range m.shown {
		lines = append(lines, words(l.head+" "+says(l.statusLine)))
	}
	for _, l := range strings.Split(plainText(text), "\n") {
		if l != "" && !strings.HasPrefix(l, elsewhereHeading) && !slices.Contains(lines, words(l)) {
			t.Errorf("the text's line %q isn't in the view:\n%s", l, strings.Join(screen(m), "\n"))
		}
	}
	// Every line of the tree, the ones the text only counts too, with its
	// fields as the live view words them, under the line it's under in the
	// tree. At this width, each takes one line, under the headings. A task's
	// status, worker, model and effort read as the text has them, and its PR
	// starts with the text's number.
	parents, _ := treeOf(reportLines(r))
	for i, l := range m.shown {
		if want := words(l.head + " " + showsLive(l.statusLine)); view[headings+i] != want {
			t.Errorf("the view shows %q where the tree has %q", view[headings+i], want)
		}
		for _, f := range []int{statusField, workerField, modelField, effortField} {
			if l.hasFields() && l.fields[f].live != l.fields[f].text {
				t.Errorf("the view shows %s's %s as %q, where the text has %q", l.head, columns[f].heading, l.fields[f].live, l.fields[f].text)
			}
		}
		if l.hasFields() && !strings.HasPrefix(l.fields[prField].live, l.fields[prField].text) {
			t.Errorf("the view shows %s's PR as %q, where the text has %q", l.head, l.fields[prField].live, l.fields[prField].text)
		}
		parent := ""
		if j := m.above(i); j >= 0 {
			parent = m.shown[j].head
		}
		if want := parents[l.head]; parent != want {
			t.Errorf("%q is under %q, want %q", l.head, parent, want)
		}
	}
	if len(m.shown) != len(parents) {
		t.Errorf("the view shows %d lines, want the tree's %d", len(m.shown), len(parents))
	}
}

func TestLiveStatusListsAGoalsTasksInTheTextsOrder(t *testing.T) {
	r := buildReport(goalLedger(t, boardsGoal...), []string{"p"}, othersWaiting, false, statusReads{})
	m := liveOn(r)
	m.Update(tea.WindowSizeMsg{Width: 400, Height: 200})
	openAll(m)
	goalTasks := map[string]bool{}
	for _, task := range boardsGoal {
		goalTasks[strings.Fields(task)[0]] = true
	}
	// The goal's tasks a listing names, in its order.
	tasks := func(lines []string) []string {
		var ids []string
		for _, l := range lines {
			if f := strings.Fields(strings.ReplaceAll(words(unmarked(l)), "└", "")); len(f) > 0 && goalTasks[f[0]] {
				ids = append(ids, f[0])
			}
		}
		return ids
	}
	want := []string{"160", "259", "195", "235", "165", "236", "170", "242", "166", "148", "243", "244"}
	if text := tasks(strings.Split(plainText(r), "\n")); !slices.Equal(text, want) {
		t.Errorf("the text lists the goal's tasks as %v, want %v", text, want)
	}
	if view := tasks(screen(m)); !slices.Equal(view, want) {
		t.Errorf("the view lists the goal's tasks as %v, want %v", view, want)
	}
}

func TestLiveStatusFoldsGoalsStacksAndWhatTheTextCounts(t *testing.T) {
	m := liveOn(readReport(statusLedger(t), "p"))
	for _, folded := range []string{"007-next", "008-next", "012-idea"} {
		if lineOf(m, folded) >= 0 {
			t.Errorf("%s is on show before its fold is opened", folded)
		}
	}
	goTo(t, m, "… (2 more)")
	press(m, "right")
	goTo(t, m, "1 draft(s)  (crew list --project p --status draft)")
	press(m, "enter")
	for _, folded := range []string{"007-next", "008-next", "012-idea"} {
		if lineOf(m, folded) < 0 {
			t.Errorf("%s isn't on show once its fold is opened", folded)
		}
	}

	goTo(t, m, "goal 001-launch")
	press(m, "left")
	if lineOf(m, "001-in-flight") >= 0 || lineOf(m, "009-parked") >= 0 {
		t.Error("a closed goal still shows its tasks")
	}
	press(m, "right")
	if lineOf(m, "001-in-flight") < 0 || lineOf(m, "007-next") < 0 {
		t.Error("an opened goal doesn't show its tasks as they were")
	}

	goTo(t, m, "010-parent")
	press(m, "h")
	if lineOf(m, "011-child") >= 0 {
		t.Error("a closed stack still shows the task stacked on it")
	}
	press(m, "h")
	if got := m.shown[m.cursor].head; got != "p" {
		t.Errorf("left on a closed line goes to %q, want the line it's under", got)
	}
	goTo(t, m, "010-parent")
	press(m, "space")
	if lineOf(m, "011-child") < 0 {
		t.Error("an opened stack doesn't show the task stacked on it")
	}
}

// On a line with nothing under it, ← goes up to the line it's under, as h does.
func TestLiveStatusLeftOnALineWithNothingUnderItGoesUp(t *testing.T) {
	m := liveOn(readReport(statusLedger(t), "p"))
	for _, key := range []string{"left", "h"} {
		goTo(t, m, "013-risky")
		press(m, key)
		if got := m.shown[m.cursor].head; got != "p" {
			t.Errorf("%s on 013-risky goes to %q, want p, the line it's under", key, got)
		}
	}
}

// The view opens on its project in full, with every other project on one
// folded line that says what waits on the user there, as the text's line for
// it does. Opened, another project shows what its reads found, and the view
// keeps the user's folds from one report to the next.
func TestLiveStatusOpensOnItsProjectWithTheOthersFolded(t *testing.T) {
	l := newLiveCrew(t)
	l.moveOn(t, "agent/lower")
	m := liveOn(liveReport(l.Crew, "q"))
	if lineOf(m, "002-pr") < 0 {
		t.Errorf("q, the view's project, starts folded:\n%s", strings.Join(screen(m), "\n"))
	}
	p := m.indexOf("project p")
	if p < 0 || m.indexOf("elsewhere") >= 0 {
		t.Fatalf("want p on a line of its own, and no other projects' heading:\n%s", strings.Join(screen(m), "\n"))
	}
	text := reportLines(readReport(l.Crew, "q"))
	if want := text[len(text)-1].kids[0].head; m.shown[p].head != want {
		t.Errorf("p's folded line says %q, want the text's %q", m.shown[p].head, want)
	}
	if lineOf(m, "021-upper") >= 0 {
		t.Errorf("p starts open:\n%s", strings.Join(screen(m), "\n"))
	}

	m.moveTo(p)
	press(m, "right")
	if got := says(m.shown[lineOf(m, "021-upper")].statusLine); !strings.Contains(got, "needs restack: 020-lower moved") {
		t.Errorf("opened, p shows 021-upper as %q, want its restack note", got)
	}
	if got := says(m.shown[lineOf(m, "024-ready")].statusLine); !strings.Contains(got, "can merge") {
		t.Errorf("opened, p shows 024-ready as %q, want its merge check from GitHub", got)
	}
	for _, folded := range []string{"--status draft)", "more)"} {
		if i := lineOf(m, folded); i < 0 || m.shown[i].open {
			t.Errorf("%q isn't on show folded, with p opened", folded)
		}
	}

	m.moveTo(m.indexOf("project q"))
	press(m, "left")
	m.Update(reportBuilt{report: liveReport(l.Crew, "q")})
	if lineOf(m, "002-pr") >= 0 || lineOf(m, "021-upper") < 0 {
		t.Errorf("a new report undid the user's folds, closing q and opening p:\n%s", strings.Join(screen(m), "\n"))
	}

	m = liveOn(liveReport(l.Crew, ""))
	if lineOf(m, "002-pr") < 0 || lineOf(m, "021-upper") < 0 {
		t.Errorf("for every project, the view starts with one folded:\n%s", strings.Join(screen(m), "\n"))
	}
}

// A folded project whose memory suggestions crew can't count warns, as the
// text's line for it under elsewhereHeading does.
func TestLiveStatusWarnsOnAFoldedProjectWhoseMemoryItCantCount(t *testing.T) {
	q := projectReport{Name: "q", Waiting: waitingOnUser{MemoryUnread: errors.New("q's ledger isn't migrated")}}
	folded := q
	folded.Folded = true
	text := reportLines(statusReport{Projects: []projectReport{{Name: "p", InScope: true}, q}})
	live := reportLines(statusReport{Projects: []projectReport{{Name: "p", InScope: true}, folded}})
	want, got := text[len(text)-1].kids[0], live[len(live)-1]
	if got.key != "project q" || got.kind != want.kind {
		t.Errorf("q's folded line %q is of kind %v, want the text's %v", got.head, got.kind, want.kind)
	}
}

func TestLiveStatusKeepsItsPlaceAcrossReports(t *testing.T) {
	c := statusLedger(t)
	m := liveOn(readReport(c, "p"))
	goTo(t, m, "goal 001-launch")
	press(m, "left")
	goTo(t, m, "014-later")
	before := m.cursor
	reportTask(t, c, "p", "010-also", false, "status: working", "base: main")
	m.Update(reportBuilt{report: readReport(c, "p")})
	if got := m.shown[m.cursor].head; got != "014-later" || m.cursor != before+1 {
		t.Errorf("after a task came in above it, the cursor is on %q at %d, want 014-later at %d", got, m.cursor, before+1)
	}
	if lineOf(m, "001-in-flight") >= 0 {
		t.Error("a closed goal opened again with a new report")
	}

	at := m.cursor
	reportTask(t, c, "p", "014-later", false, "status: merged")
	m.Update(reportBuilt{report: readReport(c, "p")})
	if m.cursor != at || m.shown[m.cursor].head != "015-earlier" {
		t.Errorf("once its task was gone, the cursor went to %q at %d, want the next line, at %d", m.shown[m.cursor].head, m.cursor, at)
	}
}

// TestLiveStatusStaysUsableWhileItsFeedHangs runs the view on a feed whose
// every part hangs until the test lets a build finish.
func TestLiveStatusStaysUsableWhileItsFeedHangs(t *testing.T) {
	c := statusLedger(t)
	hang, letBuild := make(chan struct{}), make(chan struct{})
	defer close(hang)
	var pulls, listings, branchesRead, reads, tickReads atomic.Int32
	feed := feedOf(c, "p", othersInFull, false)
	build := feed.build
	feed.pullLedger = func() { pulls.Add(1); <-hang }
	feed.listWorkers = func() *workerList { listings.Add(1); <-hang; return nil }
	feed.readBranches = func() branchReads { branchesRead.Add(1); <-hang; return nil }
	feed.readPRs = func() prReads { reads.Add(1); <-hang; return nil }
	feed.readTick = func() *tickRead { tickReads.Add(1); <-hang; return nil }
	feed.build = func(r statusReads) (statusReport, error) { <-letBuild; return build(r) }
	clock := tenOClock
	m := newLiveStatus(feed)
	m.now = func() time.Time { return clock }
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	msgs := make(chan tea.Msg, 8)

	inBackground(m.Init(), msgs)
	if got := m.bar(); !strings.HasPrefix(got, "loading…") {
		t.Errorf("before its first report, the view says %q, want loading…", got)
	}
	press(m, "j", "down", "l", "enter", "h")
	if !quits(press(m, "q")) {
		t.Error("q doesn't quit before the first report")
	}

	release(t, letBuild)
	m.Update(next(t, msgs))
	if lineOf(m, "010-parent") < 0 {
		t.Fatal("the first report isn't on show")
	}
	if got := m.bar(); strings.Contains(got, "tick") {
		t.Errorf("while its read of the tick's timer hangs, the bar says %q, want no tick", got)
	}
	clock = clock.Add(buildEvery)
	_, cmd := m.Update(beat{})
	if !m.building.running {
		t.Fatal("the view doesn't build a report when one is due")
	}
	inBackground(cmd, msgs)
	goTo(t, m, "goal 001-launch")
	press(m, "j")
	if got := m.shown[m.cursor].head; got != "in flight" {
		t.Errorf("down went to %q while a report was being built", got)
	}
	press(m, "h", "h")
	if lineOf(m, "001-in-flight") >= 0 || m.shown[m.cursor].head != "goal 001-launch" {
		t.Error("the goal didn't close while a report was being built")
	}
	if !slices.ContainsFunc(screen(m), func(l string) bool { return strings.Contains(l, "010-parent") }) {
		t.Error("the view doesn't show the last report while the next is built")
	}
	// A refresh, and a beat long after every job fell due again, start none of
	// them a second time while the first is under way.
	refresh := press(m, "r")
	clock = clock.Add(time.Hour)
	if _, later := m.Update(beat{}); refresh != nil || later != nil {
		t.Error("the view started a job while the same one was under way")
	}
	if pulls.Load() != 1 || listings.Load() != 1 || branchesRead.Load() != 1 || reads.Load() != 1 || tickReads.Load() != 1 {
		t.Errorf("the view pulled the ledger %d times, listed the workers %d times, read the branches %d times, read GitHub %d times and read the tick's timer %d times, want once each",
			pulls.Load(), listings.Load(), branchesRead.Load(), reads.Load(), tickReads.Load())
	}
	if !quits(press(m, "q")) {
		t.Error("q doesn't quit while a report is being built")
	}
	release(t, letBuild)
}

// TestLiveStatusKeepsBuildingWhileItsReadsHang changes a task while the view's
// first reads (GitHub, the workers, the branches and the tick's timer) and its
// pull of the ledger hang, and sees it on screen within 5 seconds.
func TestLiveStatusKeepsBuildingWhileItsReadsHang(t *testing.T) {
	c := statusLedger(t)
	hang := make(chan struct{})
	defer close(hang)
	feed := feedOf(c, "p", othersInFull, false)
	feed.pullLedger = func() { <-hang }
	feed.listWorkers = func() *workerList { <-hang; return nil }
	feed.readBranches = func() branchReads { <-hang; return nil }
	feed.readPRs = func() prReads { <-hang; return nil }
	feed.readTick = func() *tickRead { <-hang; return nil }
	clock := tenOClock
	m := newLiveStatus(feed)
	m.now = func() time.Time { return clock }
	msgs := make(chan tea.Msg, 8)
	inBackground(m.Init(), msgs)
	m.Update(next(t, msgs)) // the first report; the reads and the pull still hang

	reportTask(t, c, "p", "010-parent", false, "status: needs-input", "base: main", "branch: agent/parent")
	for range 5 {
		clock = clock.Add(time.Second)
		_, cmd := m.Update(beat{})
		if cmd != nil {
			inBackground(cmd, msgs)
			m.Update(next(t, msgs))
		}
	}
	if i := lineOf(m, "010-parent"); i < 0 || m.shown[i].fields[statusField].text != "needs-input" {
		t.Error("5 seconds after a task changed, while the reads and the pull hang, the view doesn't show it")
	}
}

func TestLiveStatusReadsTheSharedSettingsForEachReport(t *testing.T) {
	c := statusLedger(t)
	writeFile(t, c, "MAX_WORKERS=3\nGOAL_MAX_IN_FLIGHT=2\n", "config", "defaults.env")
	feed := feedOf(c, "p", othersInFull, false)
	feed.pullLedger = func() {}
	feed.readPRs = func() prReads { return nil }
	m := newLiveStatus(feed)
	settle(m, m.Init())
	writeFile(t, c, "MAX_WORKERS=6\n", "config", "crew.env")
	settle(m, press(m, "r"))
	if l := m.shown[0].head; !strings.Contains(l, "1/6") {
		t.Errorf("after MAX_WORKERS went from 3 to 6 in crew.env, the view says %q", l)
	}
}

func TestLiveStatusSaysWhenItCantReadTheSharedSettings(t *testing.T) {
	c := statusLedger(t)
	writeFile(t, c, "MAX_WORKERS=3\nGOAL_MAX_IN_FLIGHT=2\n", "config", "defaults.env")
	feed := feedOf(c, "p", othersInFull, false)
	feed.pullLedger = func() {}
	feed.readPRs = func() prReads { return nil }
	m := newLiveStatus(feed)
	m.width = 1000 // wide enough for the error's whole path, however long the temp dir's
	settle(m, m.Init())
	writeFile(t, c, "MAX_WORKERS = 6\n", "config", "crew.env")
	settle(m, press(m, "r"))
	if got := m.bar(); !strings.Contains(got, "crew.env:1") {
		t.Errorf("with a line crew.env can't parse, the bar says %q, want it to name crew.env:1", got)
	}
	writeFile(t, c, "MAX_WORKERS=6\n", "config", "crew.env")
	settle(m, press(m, "r"))
	if got := m.bar(); strings.Contains(got, "crew.env") {
		t.Errorf("once crew.env parses again, the bar still says %q", got)
	}
}

func TestLiveStatusFitsTheScreen(t *testing.T) {
	m := liveOn(readReport(fullStatusLedger(t), "p"))
	openAll(m)
	for _, width := range []int{60, 100, 160} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		for _, keys := range [][]string{{"end"}, {"pgup"}, {"home"}, {"pgdown"}, {"G", "k", "k"}} {
			press(m, keys...)
			lines := screen(m)
			if len(lines) != 12 {
				t.Errorf("at width %d, after %v, the view is %d lines high, want 12", width, keys, len(lines))
			}
			for _, l := range lines {
				if w := lipgloss.Width(l); w > width {
					t.Errorf("at width %d, a line is %d wide: %q", width, w, l)
				}
			}
			if !onScreen(m) {
				t.Errorf("at width %d, after %v, the cursor's line %q isn't all on screen:\n%s", width, keys, m.shown[m.cursor].head, strings.Join(lines, "\n"))
			}
		}
	}
}

// onScreen: every line the cursor's line is drawn on is on the screen, between
// the headings and the strip.
func onScreen(m *liveStatus) bool {
	var cursor []string
	for _, l := range body(m) {
		if strings.Contains(l, "\x1b[7m") { // the cursor's style: reversed
			cursor = append(cursor, strings.TrimRight(unmarked(l), " "))
		}
	}
	return slices.Equal(cursor, uncoloredLines(m.shown[m.cursor].drawn))
}

// variedReport is fullStatusLedger's report with values of every length a
// column meets: a status longer than its column, a worker idle while a
// background command it started runs, and a goal whose lead is idle and whose slots are
// full. Its rows also have a long merge check, a stack and a goal's group.
func variedReport(t *testing.T) statusReport {
	c := fullStatusLedger(t)
	reportTask(t, c, "p", "016-feedback", false, "status: addressing-feedback", "pr: https://github.com/o/r/pull/1234", "model: opus", "effort: medium")
	r := readReport(c, "p")
	p := &r.Projects[slices.IndexFunc(r.Projects, func(p projectReport) bool { return p.Name == "p" })]
	g := &p.Goals[0]
	g.InFlight = slots{2, 2}
	inFlight := &g.Groups[0].Rows[0]
	if inFlight.Task.ID() != "001-in-flight" {
		t.Fatalf("the goal's first row is %s, want 001-in-flight", inFlight.Task.ID())
	}
	inFlight.Worker = Agent{ID: "w1", State: "working", PID: true, TurnEnded: true, Background: backgroundWork{running: commandsOnly("bin/rails server")}}
	return r
}

// longHandle is a task's ID 45 characters long.
const longHandle = "017-move-the-counts-out-of-the-trees-of-tasks"

// crowdedReport is the varied report with each kind of line, and with what
// makes a line long: a project heading that's paused and full, a read-only
// line, more PRs awaiting review than a screen is wide, a 45-character handle, a
// long goal title, a status and a worker state the live view shortens, a PR with CI
// and conflict signs, and notes longer than the screen.
func crowdedReport(t *testing.T) statusReport {
	c := fullStatusLedger(t)
	if len(longHandle) != 45 {
		t.Fatalf("longHandle is %d long", len(longHandle))
	}
	reportTask(t, c, "p", "016-feedback", false, "status: addressing-feedback", "pr: https://github.com/o/r/pull/1234", "model: opus", "effort: medium")
	reportTask(t, c, "p", longHandle, false, "status: working", "base: main")
	longGoal := "002-a-goal-whose-title-runs-on-well-past-the-width-of-its-column"
	writeFile(t, c, "---\nid: "+longGoal+"\nstatus: running\n---\n# long\n\n## Log\n", "projects", "p", "goals", longGoal+".md")
	reportTask(t, c, "p", "018-in-the-long-goal", false, "goal: "+longGoal, "status: ready", "base: main")
	r := readReport(c, "p")
	r.ReadOnlyOn = "laptop"
	p := &r.Projects[slices.IndexFunc(r.Projects, func(p projectReport) bool { return p.Name == "p" })]
	p.Paused, p.Workers = true, slots{3, 3}
	for range 4 {
		p.ToReview = append(p.ToReview, p.ToReview...)
	}
	feedback := &p.Rows[slices.IndexFunc(p.Rows, func(r taskRow) bool { return r.Task.ID() == "016-feedback" })]
	feedback.PR = gitHubPR{State: "OPEN", CI: ciFailing, Mergeable: conflicting}
	for i := range 80 {
		feedback.Notes = append(feedback.Notes, forUser(fmt.Sprintf("question %d on the plan", i), fmt.Sprintf("q%d", i)))
	}
	inFlight := &p.Goals[0].Groups[0].Rows[0]
	inFlight.Worker = Agent{ID: "w1", State: "working", PID: true, TurnEnded: true, Background: backgroundWork{running: commandsOnly("bin/rails server")}}
	return r
}

// In columns, each line takes one screen line, whatever it holds. A value too
// long for its column, or a line too long for the screen, ends in ….
func TestLiveStatusDrawsEveryLineOnOneScreenLine(t *testing.T) {
	r := crowdedReport(t)
	for _, width := range []int{120, 200} {
		m := liveOn(r)
		openAll(m)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 200})
		if !m.inColumns {
			t.Fatalf("at width %d, the rows are cards", width)
		}
		for _, holds := range []string{"paused", "workers full", longHandle, "goal 002-a-goal-whose-title", "feedback", "idle, 1 bg task", "CI✗ ↯", "awaiting review in p", "q79"} {
			if !slices.ContainsFunc(m.shown, func(l shownLine) bool { return strings.Contains(l.head+" "+showsLive(l.statusLine), holds) }) {
				t.Fatalf("the report has no line with %q", holds)
			}
		}
		cut := 0
		for _, l := range m.shown {
			if len(l.drawn) != 1 {
				t.Errorf("at width %d, %s takes %d screen lines: %q", width, l.head, len(l.drawn), l.drawn)
				continue
			}
			if w := lipgloss.Width(l.drawn[0]); w > width {
				t.Errorf("at width %d, %s is drawn %d wide", width, l.head, w)
			}
			drawn := uncolored(l.drawn[0])
			if !l.hasFields() {
				if !readsAs(strings.Join(strings.Fields(drawn), " "), l.indent()+l.head) {
					t.Errorf("at width %d, %q reads %q", width, l.head, drawn)
				}
			} else {
				cells := cellsOf(m.table, l.drawn)
				if !readsAs(cells[0], l.indent()+l.head) {
					t.Errorf("at width %d, the ID column reads %q, want %q", width, cells[0], l.head)
				}
				for i, f := range l.fields {
					if !readsAs(cells[i+1], uncolored(f.live)) {
						t.Errorf("at width %d, %s's %s column reads %q, want %q", width, l.head, columns[i].heading, cells[i+1], f.live)
					}
				}
			}
			if strings.HasSuffix(strings.TrimRight(drawn, " "), "…") || strings.Contains(drawn, "… ") {
				cut++
			}
		}
		if cut == 0 {
			t.Errorf("at width %d, no line is cut", width)
		}
	}
}

// With the cursor on any line, each value that line cuts short reads in full
// somewhere on the screen, at 120 and 200 columns. Its notes read in full as
// the plain text words them.
func TestLiveStatusShowsInFullWhatTheCursorsLineCuts(t *testing.T) {
	r := crowdedReport(t)
	for _, width := range []int{120, 200} {
		m := liveOn(r)
		openAll(m)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 200})
		cut := 0
		for i := range m.shown {
			m.moveTo(i)
			l := m.shown[i]
			var full []string
			if !l.hasFields() {
				if strings.HasSuffix(strings.TrimRight(uncolored(l.drawn[0]), " "), "…") {
					full = append(full, l.head)
				}
			} else {
				cells := cellsOf(m.table, l.drawn)
				if strings.HasSuffix(cells[0], "…") {
					full = append(full, l.head)
				}
				for f, field := range l.fields {
					switch {
					case !strings.HasSuffix(cells[f+1], "…"):
					case f == notesField:
						full = append(full, field.text)
					default:
						full = append(full, uncolored(field.live))
					}
				}
			}
			on := squeezed(uncolored(strings.Join(screen(m), "")))
			for _, value := range full {
				cut++
				if !strings.Contains(on, squeezed(value)) {
					t.Errorf("at width %d, with the cursor on %s, the screen doesn't read %q", width, l.head, value)
				}
			}
		}
		if cut < 3 {
			t.Errorf("at width %d, only %d values are cut", width, cut)
		}
	}
}

// On a screen too narrow for the columns, a card whose head is cut has the
// head read in full on the screen when the cursor is on it. The indent's
// spaces give way before the head is cut, but its ▸ or ▾ doesn't.
func TestLiveStatusShowsInFullTheHeadACardCuts(t *testing.T) {
	r := crowdedReport(t)
	cut := 0
	for width := 8; width <= 60; width++ {
		m := liveOn(r)
		openAll(m)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 200})
		if m.inColumns {
			continue
		}
		for i, l := range m.shown {
			if !l.hasFields() || !strings.HasSuffix(uncolored(l.drawn[0]), "…") {
				continue
			}
			cut++
			m.moveTo(i)
			if !strings.Contains(squeezed(uncolored(strings.Join(screen(m), ""))), squeezed(l.head)) {
				t.Errorf("at width %d, with the cursor on %s, the screen doesn't read its head", width, l.head)
			}
		}
	}
	if cut == 0 {
		t.Error("no card's head is cut")
	}
}

// cell is one cell of a drawn line: its text, and the styles its escapes left
// on there, sorted, such as "bold underline".
type cell struct{ text, look string }

// cellsWithLooks reads a drawn line cell by cell. At the ASCII profile, the
// terminal shows no colours, so ascii leaves them out, as the profile does.
func cellsWithLooks(line string, ascii bool) []cell {
	on := map[string]string{}
	set := func(params []string) {
		for i := 0; i < len(params); i++ {
			p := params[i]
			n, _ := strconv.Atoi(p)
			switch {
			case p == "" || p == "0":
				clear(on)
			case p == "1":
				on["bold"] = "bold"
			case p == "2":
				on["faint"] = "faint"
			case p == "22":
				delete(on, "bold")
				delete(on, "faint")
			case p == "3":
				on["italic"] = "italic"
			case p == "23":
				delete(on, "italic")
			case p == "4" || strings.HasPrefix(p, "4:") && p != "4:0":
				on["underline"] = "underline"
			case p == "24" || p == "4:0":
				delete(on, "underline")
			case p == "7":
				on["reverse"] = "reverse"
			case p == "27":
				delete(on, "reverse")
			case p == "38" || p == "48" || p == "58":
				end := i + 3
				if i+1 < len(params) && params[i+1] == "2" {
					end = i + 5
				}
				end = min(end, len(params))
				if !ascii {
					on["colour"+p] = strings.Join(params[i:end], ";")
				}
				i = end - 1
			case n >= 30 && n <= 37 || n >= 90 && n <= 97:
				if !ascii {
					on["colour38"] = p
				}
			case n >= 40 && n <= 47 || n >= 100 && n <= 107:
				if !ascii {
					on["colour48"] = p
				}
			case p == "39":
				delete(on, "colour38")
			case p == "49":
				delete(on, "colour48")
			}
		}
	}
	var cells []cell
	read := func(text string) {
		var look []string
		for _, v := range on {
			look = append(look, v)
		}
		slices.Sort(look)
		for _, r := range text {
			cells = append(cells, cell{string(r), strings.Join(look, " ")})
		}
	}
	at := 0
	for _, code := range ansiCodes.FindAllStringIndex(line, -1) {
		read(line[at:code[0]])
		set(strings.Split(line[code[0]+2:code[1]-1], ";"))
		at = code[1]
	}
	read(line[at:])
	return cells
}

// headLook is the look of a drawn line's head, the cells after its indent and
// before its other columns: one look for every cell of the head but spaces and
// the … that cuts it, or an error.
func headLook(m *liveStatus, l shownLine, ascii bool) (string, error) {
	cells := cellsWithLooks(l.drawn[0], ascii)
	from, to := lipgloss.Width(l.indent()), len(cells)
	if l.hasFields() {
		to = min(to, m.table.id)
	}
	head := cells[from:min(to, from+lipgloss.Width(l.head))]
	var looks []string
	for _, c := range head {
		if c.text != " " && c.text != "…" && !slices.Contains(looks, c.look) {
			looks = append(looks, c.look)
		}
	}
	if len(looks) != 1 {
		return "", fmt.Errorf("%q shows in %d looks: %q", l.head, len(looks), looks)
	}
	return looks[0], nil
}

// lineKindOf says what kind a line is from its key alone, as a person would
// name it: a project heading, a goal, a group label, a task, or a summary.
func lineKindOf(l shownLine) string {
	switch {
	case strings.HasSuffix(l.key, " more"):
		return "summary"
	case strings.Contains(l.key, " group "):
		return "group label"
	case strings.HasPrefix(l.key, "task "):
		return "task"
	case strings.HasPrefix(l.key, "goal "):
		return "goal"
	case strings.HasPrefix(l.key, "project ") && strings.Count(l.key, " ") == 1:
		return "project heading"
	}
	return "summary"
}

// Each kind of line has a look of its own, with colour and at the ASCII
// profile: no look of one kind is a look of another, and every task, goal,
// project heading and group label of a kind shows alike, open or folded.
func TestLiveStatusGivesEachKindOfLineALookOfItsOwn(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		looks := map[string]map[string]bool{} // by kind
		for _, folded := range []bool{false, true} {
			m := liveOn(crowdedReport(t))
			openAll(m)
			if folded {
				for _, l := range m.shown {
					if lineKindOf(l) == "group label" {
						m.open[l.key] = false
					}
				}
				m.layOut()
			}
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 200})
			for _, l := range m.shown {
				look, err := headLook(m, l, ascii)
				if err != nil {
					t.Error(err)
				}
				kind := lineKindOf(l)
				if looks[kind] == nil {
					looks[kind] = map[string]bool{}
				}
				looks[kind][look] = true
			}
		}
		for kind, of := range looks {
			if kind != "summary" && len(of) != 1 {
				t.Errorf("ascii %v: %ss show in %d looks: %v", ascii, kind, len(of), of)
			}
			for other, others := range looks {
				for look := range of {
					if other != kind && others[look] {
						t.Errorf("ascii %v: %ss and %ss share the look %q", ascii, kind, other, look)
					}
				}
			}
		}
		if len(looks) != 5 {
			t.Errorf("ascii %v: the report shows %d kinds of line, want 5: %v", ascii, len(looks), looks)
		}
	}
}

// Group labels, and the lines that count drafts, open proposals, workers
// running or the tasks a group leaves out, are faint. No other line shows a
// faint cell: not a task, a goal or a project heading, not what waits on the
// user (PRs awaiting review, memory suggestions), and not a warning (read-only,
// paused, workers full, a count crew can't make). With colour and at the ASCII
// profile.
func TestLiveStatusQuietensOnlyTheQuietLines(t *testing.T) {
	warnings := crowdedReport(t)
	warnings.NoneDispatch = true
	p := &warnings.Projects[slices.IndexFunc(warnings.Projects, func(p projectReport) bool { return p.Name == "p" })]
	p.Waiting.MemoryUnread = errors.New("p's ledger isn't migrated")
	quiet := []string{"workers running: 1/3", "1 draft(s)", "open proposals in p", "… ("}
	loud := []string{"awaiting review in p", "memory suggestions in p: 1", "memory suggestions in p: can't count them", "read-only", "workers running: 1/3: full, nothing dispatches", "p  paused"}
	for _, ascii := range []bool{false, true} {
		seen := map[string]bool{}
		for _, r := range []statusReport{crowdedReport(t), warnings} {
			m := liveOn(r)
			openAll(m)
			m.Update(tea.WindowSizeMsg{Width: 120, Height: 200})
			for _, l := range m.shown {
				faint := 0
				for _, c := range cellsWithLooks(l.drawn[0], ascii) {
					if c.text != " " && strings.Contains(c.look, "faint") {
						faint++
					}
				}
				startsWith := func(heads []string) bool {
					i := slices.IndexFunc(heads, func(h string) bool { return strings.HasPrefix(l.head, h) })
					if i >= 0 {
						seen[heads[i]] = true
					}
					return i >= 0
				}
				seen[lineKindOf(l)] = true
				switch look, _ := headLook(m, l, ascii); {
				case lineKindOf(l) == "group label" || startsWith(quiet) && !startsWith(loud):
					if !strings.Contains(look, "faint") {
						t.Errorf("ascii %v: %q isn't faint: %q", ascii, l.head, look)
					}
				case faint > 0:
					t.Errorf("ascii %v: %q shows %d faint cells", ascii, l.head, faint)
				}
				startsWith(loud)
			}
		}
		for _, want := range slices.Concat(quiet, loud, []string{"task", "goal", "project heading", "group label"}) {
			if !seen[want] {
				t.Errorf("ascii %v: the reports show no line %q", ascii, want)
			}
		}
	}
}

// markedReport is the every-note ledger's report, finished tasks and all, with
// workers that say three of its tasks' workers are blocked on the user, with
// the prompt they wait on or without, and one is working, and a done spike a
// lead has dismissed.
func markedReport(t *testing.T) statusReport {
	t.Helper()
	c, reads := everyNoteLedger(t)
	reportTask(t, c, "p", "401-blocked-on-a-prompt", false, "status: working", "worker_job: prompting")
	reportTask(t, c, "p", "402-blocked", false, "status: working", "worker_job: stuck")
	reportTask(t, c, "p", "403-merged-asks", true, "status: merged")
	reportTask(t, c, "p", "404-working", false, "status: working", "worker_job: busy")
	add(t, reportTask(t, c, "p", "405-spike-dismissed", false, "status: done", "kind: spike"), Record{Payload: &Dismissed{}})
	reads.workers.agents = append(reads.workers.agents,
		Agent{ID: "prompting", State: "blocked", WaitingFor: "Allow Bash?", PID: true},
		Agent{ID: "stuck", State: "blocked", PID: true})
	return buildReport(c, []string{"p"}, othersInFull, true, reads)
}

// taskRowsOf is every task row in the report.
func taskRowsOf(r statusReport) []taskRow {
	var rows []taskRow
	for _, p := range r.Projects {
		for _, g := range p.Goals {
			for _, group := range g.Groups {
				rows = append(rows, group.Rows...)
			}
		}
		rows = append(rows, p.Rows...)
	}
	return rows
}

// wantMark is the sign a task's row is marked with, as the text and the
// workers' states say: a question, or a worker blocked on the user, asks for
// an answer; a PR waiting on the user asks for a merge when its merge check
// says it can merge now, and for a review when it can't yet; a done spike
// waiting on the user asks for its report to be read. A row that asks nothing
// shows a space.
func wantMark(r taskRow, says string) string {
	waits := waitsOnUser(r.Task)
	switch {
	case waits && r.Task.MayHaveOpenQuestions() || r.Worker.State == "blocked":
		return answerSign.symbol
	case waits && strings.Contains(says, "can merge"):
		return mergeSign.symbol
	case waits && strings.Contains(says, "report to read"):
		return readSign.symbol
	case waits:
		return reviewSign.symbol
	}
	return " "
}

// screenRows are the screen lines that show each shown line's first drawn
// line, by key, for a view whose lines all fit on its screen.
func screenRows(t *testing.T, m *liveStatus, screen []string) map[string]string {
	t.Helper()
	rows := map[string]string{}
	for i, l := range m.shown {
		n := len(m.headings) + startOf(m, i) - m.top
		if n < len(m.headings) || n >= len(screen)-1-len(m.strip()) {
			t.Fatalf("%s isn't on the screen", l.key)
		}
		rows[l.key] = screen[n]
	}
	return rows
}

// Every row the text counts as waiting on the user, and every row whose worker
// is blocked on them, is marked at the screen's left edge, and no other row is.
// A PR that can merge now is marked apart from one that can't yet, with colour
// and without it.
func TestLiveStatusMarksWhatWaitsOnTheUser(t *testing.T) {
	r := markedReport(t)
	m := liveOn(r)
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 200})
	rows := screenRows(t, m, screen(m))
	for _, ascii := range []bool{false, true} {
		marks := map[string]cell{} // by the task's ID
		for _, row := range taskRowsOf(r) {
			id, key := row.Task.ID(), "task "+row.Task.Path
			marks[id] = cellsWithLooks(rows[key], ascii)[0]
			says := says(m.shown[m.indexOf(key)].statusLine)
			if got, want := marks[id].text, wantMark(row, says); got != want {
				t.Errorf("ascii %v: %s is marked %q, want %q", ascii, id, got, want)
			}
		}
		for id, want := range map[string]string{
			"101-merge-now": mergeSign.symbol, "106-ci-running": reviewSign.symbol,
			"120-asks": answerSign.symbol, "210-asks": answerSign.symbol,
			"401-blocked-on-a-prompt": answerSign.symbol, "402-blocked": answerSign.symbol,
			"403-merged-asks": " ", "404-working": " ",
			"222-spike-done": readSign.symbol, "405-spike-dismissed": " ",
		} {
			if got := marks[id].text; got != want {
				t.Errorf("ascii %v: %s is marked %q, want %q", ascii, id, got, want)
			}
		}
		merge, review := marks["101-merge-now"], marks["106-ci-running"]
		if merge.text == review.text || !ascii && merge.look == review.look {
			t.Errorf("ascii %v: can merge is marked as %+v, and not yet as %+v", ascii, merge, review)
		}
	}
}

// oneFrame is the live view in a program that quits as it starts, once it has
// drawn the view.
type oneFrame struct{ *liveStatus }

func (oneFrame) Init() tea.Cmd { return tea.Quit }

// drawnWithoutColour is what a program shows of the view, on a screen of
// width by height whose terminal shows no colour, as it writes to the terminal.
func drawnWithoutColour(t *testing.T, m *liveStatus, width, height int) string {
	t.Helper()
	// The program may quit, and draw the view, before its own size message comes.
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	var out strings.Builder
	p := tea.NewProgram(oneFrame{m}, tea.WithInput(nil), tea.WithOutput(&out), tea.WithWindowSize(width, height),
		tea.WithEnvironment([]string{"NO_COLOR=1", "TTY_FORCE=1", "TERM=xterm-256color"}))
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// terminal is what a terminal of width by height shows once it's sent out, a
// line each, without the styles: it follows the moves and erases a program
// sends, and fails the test on any other it doesn't know.
func terminal(t *testing.T, out string, width, height int) []string {
	t.Helper()
	cells := make([][]string, height)
	for y := range cells {
		cells[y] = slices.Repeat([]string{" "}, width)
	}
	x, y, last := 0, 0, " "
	put := func(s string) {
		if x < width && y < height {
			cells[y][x] = s
		}
		x++
	}
	p := ansi.NewParser()
	var state byte
	for len(out) > 0 {
		seq, w, n, newState := ansi.DecodeSequence(out, state, p)
		out, state = out[n:], newState
		arg := func(i, def int) int {
			v, _, _ := p.Params().Param(i, def)
			return max(v, def)
		}
		cmd := ansi.Cmd(p.Command())
		switch {
		case seq == "\n":
			x, y = 0, y+1
		case seq == "\r":
			x = 0
		case w > 0:
			put(seq)
			x += w - 1
			last = seq
		case !ansi.HasCsiPrefix(seq) || cmd.Prefix() == '?' || cmd.Final() == 'm':
		case cmd.Final() == 'H':
			y, x = arg(0, 1)-1, arg(1, 1)-1
		case cmd.Final() == 'G':
			x = arg(0, 1) - 1
		case cmd.Final() == 'd':
			y = arg(0, 1) - 1
		case cmd.Final() == 'A':
			y -= arg(0, 1)
		case cmd.Final() == 'B':
			y += arg(0, 1)
		case cmd.Final() == 'C':
			x += arg(0, 1)
		case cmd.Final() == 'X':
			from := x
			for range arg(0, 1) {
				put(" ")
			}
			x = from
		case cmd.Final() == 'b':
			for range arg(0, 1) {
				put(last)
			}
		case cmd.Final() == 'J' && arg(0, 0) == 2:
			for _, row := range cells {
				for i := range row {
					row[i] = " "
				}
			}
		default:
			t.Fatalf("the terminal doesn't know %q", seq)
		}
	}
	lines := make([]string, height)
	for y, row := range cells {
		lines[y] = strings.TrimRight(strings.Join(row, ""), " ")
	}
	return lines
}

// colourCodes are the parameters of a style's escape that set a colour.
var colourCodes = regexp.MustCompile(`(^|;)(3[0-9]|4[0-9]|9[0-7]|10[0-7]|58)(;|:|$)`)

// Where the terminal shows no colour, the view sends no colour codes, and its
// marks still say what they did: each is a sign in a column of its own, so it
// takes no kind's look, nor the bold of the user's words nor the cursor's
// reverse, and a row that asks nothing has nothing there.
func TestLiveStatusMarksWithoutColour(t *testing.T) {
	r := markedReport(t)
	m := liveOn(r)
	openAll(m)
	const width, height = 200, 200
	out := drawnWithoutColour(t, m, width, height)
	styled := false
	for _, code := range ansiCodes.FindAllString(out, -1) {
		params := strings.TrimSuffix(strings.TrimPrefix(code, "\x1b["), "m")
		if colourCodes.MatchString(params) {
			t.Errorf("without colour, the view sends the colour code %q", code)
		}
		styled = styled || params == "1"
	}
	if !styled {
		t.Fatal("the view sends no bold, so the terminal is taken for one without styles")
	}

	shows := terminal(t, out, width, height)
	want := uncoloredLines(screen(m))
	for i, l := range want {
		want[i] = strings.TrimRight(l, " ")
	}
	if !slices.Equal(shows, want) {
		t.Fatalf("the terminal shows:\n%s\nwant the view:\n%s", strings.Join(shows, "\n"), strings.Join(want, "\n"))
	}
	rows := screenRows(t, m, shows)
	for _, row := range taskRowsOf(r) {
		key := "task " + row.Task.Path
		says := says(m.shown[m.indexOf(key)].statusLine)
		if got, want := string([]rune(rows[key])[:markWidth]), wantMark(row, says)+" "; got != want {
			t.Errorf("without colour, %s starts %q, want %q", row.Task.ID(), got, want)
		}
	}
	lines := screen(m)
	for i, line := range lines[:len(lines)-1-len(m.strip())] {
		// The cursor's line is reversed, mark and all.
		if line == "" || i == len(m.headings)+m.cursor-m.top {
			continue
		}
		if mark := cellsWithLooks(line, true)[0]; mark.look != "" {
			t.Errorf("without colour, the mark %q on line %d looks %q", mark.text, i, mark.look)
		}
	}
}

// A folded project's line is marked exactly when something in it waits on the
// user: a row the text counts, a worker blocked on them, or memory suggestions
// alone. Its words stay the text's.
func TestLiveStatusMarksAFoldedProjectThatWaitsOnTheUser(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	c := &Crew{Home: t.TempDir(), Host: "here", Settings: Settings{"MAX_WORKERS": "3"}}
	writeFile(t, c, "here\n", "host")
	for _, p := range []string{"home", "pr", "question", "blocked", "memory", "spike", "quiet"} {
		writeFile(t, c, "", "projects", p, "project.env")
	}
	reportTask(t, c, "home", "001-home", false, "status: working")
	reportTask(t, c, "pr", "001-pr", false, "status: pr-open", "risk: low")
	reportTask(t, c, "question", "001-asks", true, "status: draft")
	reportTask(t, c, "blocked", "001-blocked", false, "status: working", "worker_job: stuck")
	suggestFact(t, c, "memory", "A")
	reportTask(t, c, "spike", "001-done", false, "status: done", "kind: spike")
	reportTask(t, c, "quiet", "001-working", false, "status: working", "worker_job: busy")
	reportTask(t, c, "quiet", "002-merged-asks", true, "status: merged")
	add(t, reportTask(t, c, "quiet", "003-spike-dismissed", false, "status: done", "kind: spike"), Record{Payload: &Dismissed{}})
	reads := statusReads{workers: &workerList{agents: Agents{{ID: "stuck", State: "blocked", PID: true}, {ID: "busy", State: "working", PID: true}}}}

	m := liveOn(buildReport(c, []string{"home"}, othersInFull, false, reads))
	rows := screenRows(t, m, screen(m))
	text := strings.Split(plainText(buildReport(c, []string{"home"}, othersWaiting, false, reads)), "\n")
	for project, want := range map[string]string{
		"pr": reviewSign.symbol, "question": answerSign.symbol, "blocked": answerSign.symbol,
		"memory": answerSign.symbol, "spike": readSign.symbol, "quiet": " ",
	} {
		key := "project " + project
		if got := cellsWithLooks(rows[key], false)[0].text; got != want {
			t.Errorf("%s's folded line is marked %q, want %q", project, got, want)
		}
		head := m.shown[m.indexOf(key)].head
		inText := slices.ContainsFunc(text, func(l string) bool { return strings.TrimSpace(l) == head })
		if counted := project != "blocked" && project != "quiet"; counted != inText || !counted && head != project {
			t.Errorf("%s's folded line says %q; want the text's line for it, or its name if the text counts nothing in it", project, head)
		}
	}
}

// squeezed is s without its spaces, to compare a value with the same value
// wrapped onto more than one line.
func squeezed(s string) string { return strings.ReplaceAll(s, " ", "") }

// cellsOf reads a row of the table back from the lines it's drawn on: the
// text in each column, uncolored, with its lines joined, the ID's first.
func cellsOf(tb table, drawn []string) []string {
	widths := append([]int{tb.id}, tb.fields[:]...)
	cells := make([]string, len(widths))
	for _, line := range drawn {
		runes := []rune(uncolored(line))
		start := 0
		for i, w := range widths {
			if end := min(len(runes), start+w); start < end {
				cells[i] += string(runes[start:end]) + " "
			}
			start += w + len(columnGap)
		}
	}
	for i := range cells {
		cells[i] = strings.Join(strings.Fields(cells[i]), " ")
	}
	return cells
}

func TestTheCappedColumnsFitIn120(t *testing.T) {
	wide := table{id: 200}
	for i := range wide.fields {
		wide.fields[i] = 200
	}
	if _, inColumns := wide.fit(120); !inColumns {
		t.Fatal("a report whose every column is past its cap should still fit in columns at 120")
	}
}

func TestLiveStatusLinesUpItsColumns(t *testing.T) {
	m := liveOn(variedReport(t))
	openAll(m)
	for _, width := range []int{120, 160} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 60})
		if !m.inColumns {
			t.Fatalf("at width %d, the rows are cards", width)
		}
		want := append([]string{idHeading}, texts(headings().fields)...)
		if got := cellsOf(m.table, m.headings); !slices.Equal(got, want) {
			t.Errorf("at width %d, the headings read %q, want %q", width, got, want)
		}
		// Every value starts in its column and stays inside it, on its row's
		// one line: read back column by column, each row has its values, or
		// as much of them as fits.
		for _, l := range m.shown {
			if !l.hasFields() {
				continue
			}
			if len(l.drawn) != 1 {
				t.Errorf("at width %d, %s's row takes %d lines: %q", width, l.head, len(l.drawn), l.drawn)
			}
			got := cellsOf(m.table, l.drawn)
			if !readsAs(got[0], l.indent()+l.head) {
				t.Errorf("at width %d, the ID column reads %q, want %q", width, got[0], l.head)
			}
			for i, f := range l.fields {
				if !readsAs(got[i+1], uncolored(f.live)) {
					t.Errorf("at width %d, %s's %s column reads %q, want %q:\n%s", width, l.head, columns[i].heading, got[i+1], f.live, strings.Join(l.drawn, "\n"))
				}
			}
		}
	}
}

// Under --all, the live view shows the counts of PRs awaiting review, memory
// suggestions and open proposals above every project, outside the tree of
// tasks, each naming its project.
func TestLiveStatusCountsEachProjectAboveTheProjects(t *testing.T) {
	m := liveOn(readReport(fullStatusLedger(t), "p", "q", "r"))
	openAll(m)
	firstProject := slices.IndexFunc(m.shown, func(l shownLine) bool { return lineKindOf(l) == "project heading" })
	var counts []string
	for i, l := range m.shown {
		for _, count := range []string{"awaiting review", "memory suggestions", "open proposals"} {
			if !strings.HasPrefix(l.head, count) {
				continue
			}
			if i > firstProject || l.depth != 0 {
				t.Errorf("%q is line %d at depth %d, among the projects from line %d", l.head, i, l.depth, firstProject)
			}
			counts = append(counts, strings.SplitN(l.head, ":", 2)[0])
		}
	}
	want := []string{"awaiting review in p", "memory suggestions in p", "open proposals in p", "awaiting review in q", "memory suggestions in q"}
	if !slices.Equal(counts, want) {
		t.Errorf("the counts are %q, want %q", counts, want)
	}
}

// The live view words a status or a worker's state in shorter words where they
// say as much, and the plain text keeps the full ones.
func TestLiveStatusShortensWordsThePlainTextKeeps(t *testing.T) {
	r := variedReport(t)
	p := &r.Projects[slices.IndexFunc(r.Projects, func(p projectReport) bool { return p.Name == "p" })]
	p.Goals[0].Groups[0].Rows[0].Worker = Agent{ID: "w1", State: "working", PID: true, TurnEnded: true}
	m := liveOn(r)
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	text := plainText(r)
	for _, c := range []struct{ id, plain, live string }{
		{"016-feedback", "addressing-feedback", "feedback"},
		{"001-in-flight", "idle, background task running", "idle, bg work"},
	} {
		l := m.shown[lineOf(m, c.id)]
		if got := cellsOf(m.table, l.drawn); !slices.Contains(got, c.live) {
			t.Errorf("%s's row reads %q, want %q in a column", c.id, got, c.live)
		}
		if !strings.Contains(text, " "+c.plain) {
			t.Errorf("the plain text doesn't say %q:\n%s", c.plain, text)
		}
	}
}

// readsAs is whether a cell reads value: all of it, or as much as fits, cut
// short with ….
func readsAs(cell, value string) bool {
	value = strings.Join(strings.Fields(value), " ")
	start, cut := strings.CutSuffix(cell, "…")
	return cell == value || cut && strings.HasPrefix(value, start) && start != value
}

// A worker or goal lead waiting on background work takes one line in the
// worker column, at every width the report is in columns, however long the
// work's labels: the column says how many, as the plain text does, and the
// strip names each on a line of its own when the cursor is on its row.
func TestLiveStatusKeepsABackgroundWaitOnOneLine(t *testing.T) {
	for _, commands := range [][]string{{longCommand}, {longCommand, longCommand + " --verbose", "bin/rails server"}} {
		r := waitingReport(t, commands...)
		m := liveOn(r)
		openAll(m)
		worker := plural(len(commands), "bg task")
		inColumns := 0
		for width := 60; width <= 240; width += 5 {
			m.Update(tea.WindowSizeMsg{Width: width, Height: 400})
			if !m.inColumns {
				continue
			}
			inColumns++
			for _, id := range []string{"001-in-flight", "goal 001-launch"} {
				goTo(t, m, id)
				l := m.shown[m.cursor]
				if got := cellsOf(m.table, l.drawn[:1])[workerField+1]; got != "idle, "+worker {
					t.Errorf("at width %d, %s's worker column starts %q, want all of %q", width, id, got, "idle, "+worker)
				}
				if got := cellsOf(m.table, l.drawn)[workerField+1]; got != "idle, "+worker {
					t.Errorf("at width %d, %s's worker column reads %q over its lines, want %q", width, id, got, "idle, "+worker)
				}
				strip := stripOn(m)
				for i, c := range commands {
					if got := words(strip[len(strip)-len(commands)+i]); !readsAs(got, backgroundNote(c)) {
						t.Errorf("at width %d, on %s the strip's line for %.30q says %q", width, id, c, got)
					}
				}
			}
		}
		if inColumns < 20 {
			t.Errorf("the report is in columns at only %d widths", inColumns)
		}
		if text := plainText(r); !strings.Contains(text, " idle, "+worker+" ") {
			t.Errorf("the plain text doesn't say %q:\n%s", "idle, "+worker, text)
		}
	}
}

// heredocCommand is a background command as a worker might run one to write a
// file: about 1,100 characters over many lines, with no description.
var heredocCommand = "cat > tmp/notes.md <<'EOF'\n" + strings.Repeat("A line of the notes the worker writes, long enough to wrap twice.\n", 16) + "EOF"

// Each piece of background work takes one line of the strip, however long its
// words and however many lines they span, so the report shows the same rows as
// it does for a short piece, and the strip differs only on the piece's line.
func TestLiveStatusGivesEachPieceOfBackgroundWorkOneLineOfTheStrip(t *testing.T) {
	short := backgroundPiece{command: "bin/rails server"}
	longSummary := strings.Repeat("writes the notes the worker took to a file ", 5)
	for _, c := range []struct {
		name    string
		piece   backgroundPiece
		summary string // Haiku's, for the piece's command
		reads   string
	}{
		{"a command over many lines", backgroundPiece{command: heredocCommand}, "", "cat > tmp/notes.md <<'EOF' …"},
		{"a long command", backgroundPiece{command: longCommand}, "", longCommand},
		{"a long description", backgroundPiece{description: strings.Repeat("Run every suite again, slowly ", 12), command: "bin/test"},
			"", strings.Repeat("Run every suite again, slowly ", 12)},
		{"a summary over several long lines", backgroundPiece{command: "bin/notes"}, longSummary + "\n\n" + longSummary,
			strings.TrimSpace(longSummary) + " …"},
	} {
		for _, width := range []int{60, 100, 160} {
			on := func(p backgroundPiece) []string {
				m := liveOn(waitingOn(t, p))
				m.Update(summarized{c.piece.command, c.summary})
				openAll(m)
				m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
				goTo(t, m, "001-in-flight")
				return screen(m)
			}
			got, want := on(c.piece), on(short)
			if len(got) != len(want) {
				t.Fatalf("%s, at width %d: the screen has %d lines, want %d as for a short piece", c.name, width, len(got), len(want))
			}
			var differ []int
			for i := range got {
				if got[i] != want[i] {
					differ = append(differ, i)
				}
			}
			if len(differ) != 1 || !readsAs(words(got[differ[0]]), backgroundNote(c.reads)) {
				t.Errorf("%s, at width %d: the screen differs from a short piece's on lines %v, want only the piece's, reading %.60q:\n%s",
					c.name, width, differ, backgroundNote(c.reads), strings.Join(got, "\n"))
			}
		}
	}
}

// until gives the view the messages its commands send, and starts each command
// it gives back, until it's had one that done says it waits for.
func until(t *testing.T, m *liveStatus, msgs chan tea.Msg, done func(tea.Msg) bool) {
	t.Helper()
	for {
		msg := next(t, msgs)
		_, cmd := m.Update(msg)
		inBackground(cmd, msgs)
		if done(msg) {
			return
		}
	}
}

// backgroundLines are the strip's last n lines, on the background work of the
// cursor's line, in words.
func backgroundLines(m *liveStatus, n int) []string {
	strip := stripOn(m)
	var out []string
	for _, l := range strip[len(strip)-n:] {
		out = append(out, words(l))
	}
	return out
}

// A background command that came with no description is named in the strip by
// its first line until Haiku's summary is in, and for good when none comes,
// while a command with a description keeps it.
func TestLiveStatusNamesAnUndescribedCommandByItsSummaryOnceItsIn(t *testing.T) {
	firstLine := backgroundNote("cat > tmp/notes.md <<'EOF' …")
	for _, tc := range []struct {
		name      string
		says      string
		answers   bool
		summarize string // what the strip names the command by once claude is done
	}{
		{"claude answers", recordedSummary(t), true, backgroundNote(summaryRecorded)},
		{"claude fails", "", true, firstLine},
		{"claude never answers", "", false, firstLine},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := statusLedger(t)
			waitsInTheBackground(t, c, undescribed("b1", heredocCommand)+background("b2", "Serve the app")+turnEnd)
			f := fakesOf(c)
			f.claude.StreamSays = tc.says
			held := make(chan struct{})
			answer := sync.OnceFunc(func() { close(held) })
			t.Cleanup(answer)
			f.onRun = func(args []string) {
				if slices.Contains(args, "-p") {
					<-held
				}
			}
			m, msgs := openOnTheWork(t, c)
			strip := len(stripOn(m))
			described := backgroundNote("Serve the app")
			if got := backgroundLines(m, 2); !readsAs(got[0], firstLine) || got[1] != described {
				t.Errorf("before the summary is in, the strip names the work %q, want %q and %q", got, firstLine, described)
			}

			if tc.answers {
				answer()
				until(t, m, msgs, func(msg tea.Msg) bool { _, ok := msg.(summarized); return ok })
			}
			if got := backgroundLines(m, 2); !readsAs(got[0], tc.summarize) || got[1] != described {
				t.Errorf("once claude is done, the strip names the work %q, want %q and %q", got, tc.summarize, described)
			}
			if got := len(stripOn(m)); got != strip {
				t.Errorf("once claude is done, the strip has %d lines, want %d as before", got, strip)
			}
		})
	}
}

// workersOnlyFeed is the live view's feed for c's project, with its reads
// other than the workers' left hanging, so only the report's builds and the
// summaries come in.
func workersOnlyFeed(t *testing.T, c *Crew) statusFeed {
	t.Helper()
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	feed := feedOf(c, "p", othersInFull, false)
	feed.pullLedger = func() { <-hang }
	feed.readBranches = func() branchReads { <-hang; return nil }
	feed.readPRs = func() prReads { <-hang; return nil }
	feed.readTick = func() *tickRead { <-hang; return nil }
	return feed
}

// openOnTheWork opens the live view on c's report, fed only the workers' reads,
// with the cursor on the task whose worker waits on background work.
func openOnTheWork(t *testing.T, c *Crew) (*liveStatus, chan tea.Msg) {
	t.Helper()
	feed := workersOnlyFeed(t, c)
	m := newLiveStatus(feed)
	m.now = func() time.Time { return tenOClock }
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	msgs := make(chan tea.Msg, 16)
	inBackground(m.Init(), msgs)
	until(t, m, msgs, func(tea.Msg) bool {
		i := lineOf(m, "001-in-flight")
		return i >= 0 && len(m.shown[i].background) > 0
	})
	openAll(m)
	goTo(t, m, "001-in-flight")
	return m, msgs
}

// A summary call that never ends doesn't hold back the report: it still
// refreshes.
func TestLiveStatusRefreshesWhileASummaryCallHangs(t *testing.T) {
	c := statusLedger(t)
	waitsInTheBackground(t, c, undescribed("b1", heredocCommand)+turnEnd)
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	fakesOf(c).onRun = func(args []string) {
		if slices.Contains(args, "-p") {
			<-hang
		}
	}
	m, msgs := openOnTheWork(t, c)
	reportTask(t, c, "p", "010-parent", false, "status: needs-input", "base: main", "branch: agent/parent")
	m.now = func() time.Time { return tenOClock.Add(buildEvery) }
	_, cmd := m.Update(beat{})
	inBackground(cmd, msgs)
	until(t, m, msgs, func(msg tea.Msg) bool { _, ok := msg.(reportBuilt); return ok })
	if i := lineOf(m, "010-parent"); i < 0 || m.shown[i].fields[statusField].text != "needs-input" {
		t.Error("the report doesn't show a task's change while a summary call hangs")
	}
}

// Time passing alone brings the live view's report up to date: with every read
// still hanging and no key pressed, it builds the report again.
func TestTheLiveViewBuildsItsReportAgainAsTimePasses(t *testing.T) {
	hang := make(chan struct{})
	t.Cleanup(func() { close(hang) })
	feed := workersOnlyFeed(t, statusLedger(t))
	feed.listWorkers = func() *workerList { <-hang; return nil }
	build, builds := feed.build, make(chan struct{}, 10)
	feed.build = func(reads statusReads) (statusReport, error) {
		builds <- struct{}{}
		return build(reads)
	}
	keys, typed := io.Pipe()
	t.Cleanup(func() { keys.Close(); typed.Close() })
	built := 0
	// It quits the view once it has seen a second build, or waited too long for
	// one. The view returns only after that, so built is safe to read then.
	go func() {
		defer io.WriteString(typed, "q")
		for deadline := time.After(10 * buildEvery); built < 2; {
			select {
			case <-builds:
				built++
			case <-deadline:
				return
			}
		}
	}()
	if err := watchStatus(feed, tea.WithInput(keys), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 40)); err != nil {
		t.Fatal(err)
	}
	if built < 2 {
		t.Errorf("the live view built its report %d times in %s, want it built again", built, 10*buildEvery)
	}
}

// Quitting the view ends a summary call that hangs: crew status returns only
// once the call has ended, so no claude process outlives the view.
func TestQuittingTheLiveViewEndsItsSummaryCalls(t *testing.T) {
	c := statusLedger(t)
	waitsInTheBackground(t, c, undescribed("b1", heredocCommand)+turnEnd)
	feed := workersOnlyFeed(t, c)
	asked := make(chan struct{})
	ended := false
	feed.summarize = func(ctx context.Context, command string) string {
		close(asked)
		<-ctx.Done()
		ended = true
		return ""
	}
	keys, typed := io.Pipe()
	t.Cleanup(func() { keys.Close(); typed.Close() })
	go func() {
		<-asked
		io.WriteString(typed, "q")
	}()
	if err := watchStatus(feed, tea.WithInput(keys), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 40)); err != nil {
		t.Fatal(err)
	}
	if !ended {
		t.Error("the live view returned with its summary call still running")
	}
}

// A git call the live view runs that times out writes nothing over the view:
// here the ledger pull, from an origin that never answers.
func TestLiveStatusKeepsATimedOutGitCallOffTheScreen(t *testing.T) {
	c := statusLedger(t)
	writeFile(t, c, "elsewhere\n", "host") // so the view pulls the ledger
	runIn(t, c.Home, "git", "init", "-q", "-b", "main")
	runIn(t, c.Home, "git", "remote", "add", "origin", "http://"+silentServer(t)+"/ledger.git")
	runIn(t, c.Home, "git", "config", "branch.main.remote", "origin")
	runIn(t, c.Home, "git", "config", "branch.main.merge", "refs/heads/main")
	// The view's pull is a pull, which may run hooks: it has the hook limit, so
	// a fetch's limit, shorter here, would stop it too soon.
	shorten(t, &gitHookLimit, 300*time.Millisecond)
	shorten(t, &gitFetchLimit, 50*time.Millisecond)
	feed := workersOnlyFeed(t, c)
	pull := feedOf(c, "p", othersInFull, false).pullLedger // the view's own
	pulled := make(chan time.Duration)
	feed.pullLedger = func() {
		started := time.Now()
		pull()
		pulled <- time.Since(started)
	}
	keys, typed := io.Pipe()
	t.Cleanup(func() { keys.Close(); typed.Close() })
	var took time.Duration
	go func() {
		took = <-pulled
		io.WriteString(typed, "q")
	}()
	terminal := watchTerminal(t)
	err := watchStatus(feed, tea.WithInput(keys), tea.WithOutput(io.Discard), tea.WithWindowSize(160, 40))
	said := terminal()
	if err != nil {
		t.Fatal(err)
	}
	if took < 300*time.Millisecond {
		t.Fatalf("the pull took %s, want it stopped at its 300ms limit", took)
	}
	if said != "" {
		t.Errorf("the live view's timed-out pull wrote over it:\n%s", said)
	}
}

// On a machine that doesn't run the crew, the live view's own pull brings in
// a ledger that takes longer to come than plain crew status waits for.
func TestLiveStatusPullsALedgerSlowerThanPlainStatusWaitsFor(t *testing.T) {
	was := statusReadLimit
	statusReadLimit.after = 200 * time.Millisecond
	t.Cleanup(func() { statusReadLimit = was })
	c := statusLedger(t)
	writeFile(t, c, "elsewhere\n", "host")
	home := gitRepo{t, c.Home}
	home.git("init", "-q", "-b", "main")
	home.git("add", "-A")
	home.git("commit", "-qm", "ledger")
	origin := filepath.Join(t.TempDir(), "ledger.git")
	home.git("clone", "-q", "--bare", c.Home, origin)
	home.git("remote", "add", "origin", origin)
	home.git("fetch", "-q", "origin")
	home.git("branch", "-q", "-u", "origin/main")
	// The machine that runs the crew adds a task, and pushes the ledger.
	elsewhere := &Crew{Home: filepath.Join(t.TempDir(), "home")}
	home.git("clone", "-q", origin, elsewhere.Home)
	reportTask(t, elsewhere, "p", "016-pulled", false, "status: ready")
	other := gitRepo{t, elsewhere.Home}
	other.git("add", "-A")
	other.git("commit", "-qm", "016-pulled")
	other.git("push", "-q", "origin", "main")
	fetchStarted, release := holdEachFetch(t, c.Home)

	feed := workersOnlyFeed(t, c)
	feed.pullLedger = feedOf(c, "p", othersInFull, false).pullLedger // the view's own
	m := newLiveStatus(feed)
	m.now = func() time.Time { return tenOClock }
	m.Update(tea.WindowSizeMsg{Width: 160, Height: 40})
	msgs := make(chan tea.Msg, 16)
	started := time.Now()
	inBackground(m.Init(), msgs)
	// Origin answers only once plain status would have given up on it.
	fetchStarted(1, nil)
	time.Sleep(2 * statusReadLimit.after)
	if lineOf(m, "016-pulled") >= 0 {
		t.Fatal("the view showed the pulled task before the pull ended")
	}
	release(1)
	until(t, m, msgs, func(msg tea.Msg) bool { _, ok := msg.(ledgerPulled); return ok })
	if took := time.Since(started); took <= statusReadLimit.after {
		t.Fatalf("the pull took %s, want it longer than plain status's %s", took, statusReadLimit)
	}
	// A build that read the ledger before the pull may end after it: the view
	// then starts another.
	until(t, m, msgs, func(msg tea.Msg) bool { _, ok := msg.(reportBuilt); return ok && !m.building.running })
	if lineOf(m, "016-pulled") < 0 {
		t.Error("once the pull is in, the view doesn't show the task it brought")
	}
}

// The view asks for each undescribed command's summary once, however many
// reports have it, even when none comes, and never for a described one.
func TestLiveStatusAsksForEachUndescribedCommandsSummaryOnce(t *testing.T) {
	c := statusLedger(t)
	waitsInTheBackground(t, c, undescribed("b1", heredocCommand)+background("b2", "Serve the app")+turnEnd)
	feed := feedOf(c, "p", othersInFull, false)
	var asked []string
	feed.summarize = func(_ context.Context, command string) string {
		asked = append(asked, command)
		return ""
	}
	r := newLiveRun(feed)
	for r.open() < 5*buildEvery {
		r.second()
	}
	if !slices.Equal(asked, []string{heredocCommand}) {
		t.Errorf("over 6 reports, the view asked for summaries of %.40q, want one, of the undescribed command", asked)
	}
}

// With the cursor on it, every line shows its whole head and every field: on
// its line, in its column or as "heading: value" on a card, or, where its line
// cuts one short, in the strip.
func TestLiveStatusShowsEveryFieldAtAnyWidth(t *testing.T) {
	m := liveOn(variedReport(t))
	openAll(m)
	for _, width := range []int{60, 100, 120, 160, 200} {
		m.Update(tea.WindowSizeMsg{Width: width, Height: 200})
		for i, l := range m.shown {
			m.moveTo(i)
			for _, line := range screen(m) {
				if w := lipgloss.Width(line); w > width {
					t.Errorf("at width %d, a line is %d wide: %q", width, w, line)
				}
			}
			drawn := squeezed(strings.Join(uncoloredLines(l.drawn), ""))
			strip := squeezed(stripSays(m))
			if !strings.Contains(drawn, squeezed(l.head)) && !strings.Contains(strip, squeezed(l.head)) {
				t.Errorf("at width %d, %q isn't all shown: %q, strip %q", width, l.head, l.drawn, stripSays(m))
			}
			if !l.hasFields() {
				continue
			}
			for i, f := range l.fields[:notesField] {
				full := squeezed(columns[i].heading + ": " + uncolored(f.live))
				switch {
				case m.inColumns:
					if got := cellsOf(m.table, l.drawn)[i+1]; squeezed(got) != squeezed(uncolored(f.live)) && !strings.Contains(strip, full) {
						t.Errorf("at width %d, %s shows %q, and the strip %q, want %q", width, l.head, got, stripSays(m), f.live)
					}
				case f.live != "" && !strings.Contains(drawn, full):
					t.Errorf("at width %d, %s doesn't show %s %q: %q", width, l.head, columns[i].heading, f.live, l.drawn)
				}
			}
		}
	}
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 200})
	if m.inColumns {
		t.Error("at width 60, the rows are in columns")
	}
	if got := m.shown[lineOf(m, "001-in-flight")].drawn; !slices.Equal(got, []string{
		"        001-in-flight",
		"          status: working",
		"          worker: idle, 1 bg task",
	}) {
		t.Errorf("at width 60, 001-in-flight's card is %q", got)
	}

	// On a screen narrower than an ID with its indent and mark, the indent
	// gives way, and only an ID wider than the room beside the mark is cut.
	m.Update(tea.WindowSizeMsg{Width: 14, Height: 200})
	for id, want := range map[string]string{"010-parent": "▾ 010-parent", "goal 001-launch": "▾ goal 001-…"} {
		if got := uncolored(m.shown[lineOf(m, id)].drawn[0]); got != want {
			t.Errorf("at width 14, %s's card starts %q, want %q", id, got, want)
		}
	}
}

// A card wraps a field whose words are styled, as the user's are, showing each
// word once.
func TestACardWrapsStyledWordsOnce(t *testing.T) {
	l := statusLine{head: "101-merge-now", fields: make([]wording, len(columns))}
	l.fields[notesField] = joinNotes([]wording{
		forUser("can merge", "can merge"),
		forUser("2 finding(s) left for you", "2 findings"),
		forUser("no risk tier: read the diff", "no risk tier"),
	})
	want := "notes: can merge 2 findings no risk tier"
	for width := 12; width <= len(want)+2; width++ {
		got := card("", l, width)
		if under := uncolored(strings.Join(got[1:], " ")); squeezed(under) != squeezed(want) {
			t.Errorf("at width %d, the card says %q, want %q", width, under, want)
		}
		for _, line := range got {
			if w := lipgloss.Width(line); w > width {
				t.Errorf("at width %d, a line of the card is %d wide: %q", width, w, line)
			}
		}
	}
}

func TestLiveStatusPinsTheHeadingsOverRowsUnderAFold(t *testing.T) {
	c := statusLedger(t)
	writeFile(t, c, "", "projects", "s", "project.env")
	reportTask(t, c, "s", "001-idea", false, "status: draft")
	m := liveOn(readReport(c, "s"))
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 20})
	if lineOf(m, "001-idea") < 0 || !m.inColumns {
		t.Fatalf("001-idea isn't shown in columns:\n%s", strings.Join(screen(m), "\n"))
	}
	if len(m.headings) == 0 {
		t.Errorf("no headings over the drafts' rows:\n%s", strings.Join(screen(m), "\n"))
	}
}

func TestLiveStatusKeepsTheHeadingsOnScreen(t *testing.T) {
	m := liveOn(variedReport(t))
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 8})
	want := words(strings.Join(append([]string{idHeading}, texts(headings().fields)...), " "))
	scrolled := false
	for range m.shown {
		if m.shown[m.cursor].hasFields() {
			if got := words(screen(m)[0]); got != want {
				t.Errorf("with the cursor on %s, the screen starts %q, want the headings", m.shown[m.cursor].head, got)
			}
		}
		scrolled = scrolled || m.top > 0
		press(m, "j")
	}
	if !scrolled {
		t.Error("the report fits on the screen, so nothing scrolled")
	}
}

// unseen is the lines of the report never on screen while keys are pressed,
// over and over until the screen stops changing. A line counts as seen only
// at its own place in the report, so a line with the same text as another,
// such as a card's "status: ready", doesn't stand in for it.
func unseen(m *liveStatus, keys ...string) []string {
	var report []string // every shown line's drawn lines, top to bottom
	for _, l := range m.shown {
		report = append(report, uncoloredLines(l.drawn)...)
	}
	seen := make([]bool, len(report))
	for last := ""; ; {
		lines := screen(m)
		for i, l := range body(m) {
			if n := m.top + i; n < len(report) && strings.TrimRight(unmarked(l), " ") == report[n] {
				seen[n] = true
			}
		}
		if now := strings.Join(lines, "\n"); now == last {
			break
		} else {
			last = now
		}
		press(m, keys...)
	}
	var missed []string
	for n, line := range report {
		if !seen[n] {
			missed = append(missed, line)
		}
	}
	return missed
}

// reversedCells counts a screen line's cells, and how many of them show
// reversed, following the styles its escapes turn on and off.
func reversedCells(line string) (reversed, cells int) {
	on, at := false, 0
	count := func(text string) {
		w := lipgloss.Width(text)
		cells += w
		if on {
			reversed += w
		}
	}
	for _, code := range ansiCodes.FindAllStringIndex(line, -1) {
		count(line[at:code[0]])
		params := strings.Split(line[code[0]+2:code[1]-1], ";")
		switch {
		case slices.Equal(params, []string{""}) || slices.Contains(params, "0") || slices.Contains(params, "27"):
			on = false
		case slices.Contains(params, "7"):
			on = true
		}
		at = code[1]
	}
	count(line[at:])
	return reversed, cells
}

// The cursor's row shows reversed across the screen, on every line it takes:
// its colored marks, and what comes after them.
func TestLiveStatusHighlightsTheCursorsRowAcrossTheScreen(t *testing.T) {
	m := liveOn(variedReport(t))
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 60})
	m.moveTo(lineOf(m, "013-risky"))
	drawn := m.shown[m.cursor].drawn
	if !ansiCodes.MatchString(strings.Join(drawn, "")) {
		t.Fatalf("013-risky's row has nothing colored: %q", drawn)
	}
	highlighted := 0
	for _, line := range screen(m) {
		if !strings.Contains(line, "\x1b[7m") {
			continue
		}
		highlighted++
		if reversed, cells := reversedCells(line); reversed != m.width || cells != m.width {
			t.Errorf("%d of the line's %d cells are reversed, want all %d: %q", reversed, cells, m.width, line)
		}
	}
	if highlighted != len(drawn) {
		t.Errorf("%d lines are highlighted, want 013-risky's %d", highlighted, len(drawn))
	}
}

// stripSays is what the strip says, its lines joined.
func stripSays(m *liveStatus) string { return words(strings.Join(stripOn(m), " ")) }

// notesOf is what the cursor's line's notes say in the plain text, its
// background work included, or nothing for a line without notes.
func notesOf(m *liveStatus) string {
	if l := m.shown[m.cursor]; l.hasFields() {
		return words(asPrinted([]statusLine{l.statusLine})[0].fields[notesField].text)
	}
	return ""
}

// The strip words in full what the cursor's line cut short, then its notes as
// the plain text does, wrapped to the screen: on every line, in columns and on
// cards.
func TestLiveStatusStripWordsTheCursorsNotesAsTheTextDoes(t *testing.T) {
	r := variedReport(t)
	text := strings.Split(plainText(r), "\n")
	for _, width := range []int{120, 60} {
		m := liveOn(r)
		openAll(m)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 60})
		wrapped := false
		for i := range m.shown {
			m.moveTo(i)
			got := stripOn(m)
			want := words(strings.Join(append(m.cuts(m.shown[i]), notesOf(m)), " "))
			// The strip may break a line after a hyphen, so compare without spaces.
			if strip := stripSays(m); squeezed(strip) != squeezed(want) {
				t.Errorf("at width %d, on %s the strip says %q, want %q", width, m.shown[i].head, strip, want)
			}
			// A row the text prints ends with the same notes.
			at := slices.IndexFunc(text, func(l string) bool { return strings.HasPrefix(words(l), words(m.shown[i].head)+" ") })
			if m.shown[i].hasFields() && at >= 0 && !strings.HasSuffix(words(text[at]), notesOf(m)) {
				t.Errorf("at width %d, the text's line %q doesn't end with the strip's %q", width, text[at], notesOf(m))
			}
			for _, line := range got {
				if lipgloss.Width(line) > width {
					t.Errorf("at width %d, a line of the strip is %d wide: %q", width, lipgloss.Width(line), line)
				}
			}
			wrapped = wrapped || len(got) > 1
		}
		if !wrapped && width == 60 {
			t.Errorf("at width %d, no line's notes wrap in the strip", width)
		}
		if inColumns := width == 120; m.inColumns != inColumns {
			t.Errorf("at width %d, rows in columns: %v, want %v", width, m.inColumns, inColumns)
		}
	}
}

// The strip follows the cursor as it moves, and words the notes of the next
// report once it's built.
func TestLiveStatusStripFollowsTheCursorAndTheReport(t *testing.T) {
	c := statusLedger(t)
	m := liveOn(readReport(c, "p"))
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	goTo(t, m, "014-later")
	if got, want := stripSays(m), notesOf(m); got != want || want == "" {
		t.Fatalf("on 014-later, the strip says %q, want %q", got, want)
	}
	for _, key := range []string{"j", "k"} {
		press(m, key)
		if got := stripSays(m); got != notesOf(m) {
			t.Errorf("after %s onto %s, the strip says %q, want %q", key, m.shown[m.cursor].head, got, notesOf(m))
		}
	}
	reportTask(t, c, "p", "014-later", true, "status: working", "base: main")
	m.Update(reportBuilt{report: readReport(c, "p")})
	if got := stripSays(m); got != "1 open question(s)" {
		t.Errorf("once 014-later asks, the strip says %q, want its question", got)
	}
}

// However tall the strip grows on a short screen, the cursor's line stays on
// screen, as much of it as fits, and every line is reachable, a line at a time
// or a page at a time.
func TestLiveStatusReachesEveryLineAsTheStripGrows(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 5}, {Width: 120, Height: 7}, {Width: 60, Height: 5}, {Width: 60, Height: 9}} {
		m := liveOn(variedReport(t))
		openAll(m)
		m.Update(size)
		grew := false
		for _, keys := range [][]string{{"j"}, {"k"}, {"pgdown"}, {"pgup"}} {
			if missed := unseen(m, keys...); len(missed) > 0 {
				t.Errorf("at %dx%d, %s never shows %q", size.Width, size.Height, keys[0], missed)
			}
		}
		for i := range m.shown {
			m.moveTo(i)
			grew = grew || len(m.strip()) > 1
			if len(m.shown[i].drawn) <= m.bodyHeight() && !onScreen(m) {
				t.Errorf("at %dx%d, %s isn't all on screen:\n%s", size.Width, size.Height, m.shown[i].head, strings.Join(screen(m), "\n"))
			}
			if got := len(screen(m)); got != size.Height {
				t.Errorf("at %dx%d, the screen is %d lines", size.Width, size.Height, got)
			}
		}
		if !grew && size.Width == 60 {
			t.Errorf("at %dx%d, the strip never takes more than a line", size.Width, size.Height)
		}
	}
}

// On a screen too short for a line's notes, ↓ scrolls through them in the
// strip before it moves on, and ↑ scrolls back, so every word can be read.
func TestLiveStatusScrollsThroughNotesTooLongForTheStrip(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 60, Height: 3}, {Width: 40, Height: 4}} {
		m := liveOn(variedReport(t))
		openAll(m)
		m.Update(size)
		overflowed := false
		for i := range m.shown {
			m.moveTo(i)
			want := m.stripWords()
			overflowed = overflowed || len(want) > len(m.strip())
			// readAll presses key until the cursor leaves line i, and says
			// whether the strip showed every line of its notes on the way.
			readAll := func(key string) bool {
				seen := map[string]bool{}
				for m.cursor == i {
					for _, l := range stripOn(m) {
						seen[strings.TrimRight(strings.TrimSuffix(strings.TrimRight(uncolored(l), " "), "…"), " ")] = true
					}
					press(m, key)
				}
				for _, l := range want {
					if !seen[strings.TrimRight(l, " ")] {
						return false
					}
				}
				return true
			}
			if i+1 < len(m.shown) && !readAll("j") {
				t.Errorf("at %dx%d, j leaves %s before the strip shows all of %q", size.Width, size.Height, m.shown[i].head, want)
			}
			if i > 0 {
				m.moveTo(i)
				m.stripTop = len(want) // as if scrolled down to the notes' end
				if !readAll("k") {
					t.Errorf("at %dx%d, k leaves %s before the strip shows all of %q", size.Width, size.Height, m.shown[i].head, want)
				}
			}
		}
		if !overflowed {
			t.Errorf("at %dx%d, no line's notes are too long for the strip", size.Width, size.Height)
		}
	}
}

func TestLiveStatusScrollsThroughARowTallerThanTheScreen(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 3}, {Width: 60, Height: 4}} {
		m := liveOn(variedReport(t))
		openAll(m)
		m.Update(size)
		if missed := unseen(m, "j"); len(missed) > 0 {
			t.Errorf("at %dx%d, j never shows %q", size.Width, size.Height, missed)
		}
		if missed := unseen(m, "k"); len(missed) > 0 {
			t.Errorf("at %dx%d, k never shows %q", size.Width, size.Height, missed)
		}
	}
}

func TestLiveStatusPagesThroughEveryLine(t *testing.T) {
	for _, width := range []int{60, 120} {
		m := liveOn(variedReport(t))
		openAll(m)
		m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
		if missed := unseen(m, "pgdown"); len(missed) > 0 {
			t.Errorf("at width %d, pgdown never shows %q", width, missed)
		}
		if m.cursor != len(m.shown)-1 {
			t.Errorf("at width %d, pgdown stops on %q, not the last line", width, m.shown[m.cursor].head)
		}
		if missed := unseen(m, "pgup"); len(missed) > 0 {
			t.Errorf("at width %d, pgup never shows %q", width, missed)
		}
		if m.cursor != 0 {
			t.Errorf("at width %d, pgup stops on %q, not the first line", width, m.shown[m.cursor].head)
		}
	}
}

func TestLiveStatusMovesACardAsOne(t *testing.T) {
	m := liveOn(variedReport(t))
	openAll(m)
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 9})
	if got := len(m.shown[lineOf(m, "016-feedback")].drawn); got < 2 {
		t.Fatalf("016-feedback takes %d line(s), want a card of several", got)
	}
	for _, key := range []string{"j", "k"} {
		step := map[string]int{"j": 1, "k": -1}[key]
		for {
			from := m.cursor
			press(m, key)
			if m.cursor == from {
				break
			}
			if m.cursor != from+step {
				t.Fatalf("%s from %q went %d lines", key, m.shown[from].head, m.cursor-from)
			}
			if !onScreen(m) {
				t.Errorf("after %s onto %q, its row isn't all on screen:\n%s", key, m.shown[m.cursor].head, strings.Join(screen(m), "\n"))
			}
		}
	}
}

// mouseLayouts are the sizes the mouse tests run at: the table, and the cards a
// narrower screen shows instead, whose lines are taller.
var mouseLayouts = map[string]tea.WindowSizeMsg{"table": {Width: 120, Height: 14}, "cards": {Width: 60, Height: 14}}

// mouseOn is the live view at size, showing the varied report with every line
// open.
func mouseOn(t *testing.T, size tea.WindowSizeMsg) *liveStatus {
	m := liveOn(variedReport(t))
	openAll(m)
	m.Update(size)
	return m
}

// wheeled turns the mouse wheel n times, down or up.
func wheeled(m *liveStatus, button tea.MouseButton, n int) {
	for range n {
		m.Update(tea.MouseWheelMsg{Button: button})
	}
}

// clicked clicks the left button at column x of screen line y.
func clicked(m *liveStatus, x, y int) {
	m.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
}

// startOf is the first screen line the shown line i is drawn on, counted from
// the first shown line.
func startOf(m *liveStatus, i int) int { return m.drawnHeight(0, i) }

func TestLiveStatusAsksTheTerminalForTheMouse(t *testing.T) {
	if got := liveOn(variedReport(t)).View().MouseMode; got != tea.MouseModeCellMotion {
		t.Errorf("the view asks for mouse mode %v, want clicks and the wheel", got)
	}
}

func TestLiveStatusWheelStopsAtTheEnds(t *testing.T) {
	for name, size := range mouseLayouts {
		m := mouseOn(t, size)
		wheeled(m, tea.MouseWheelUp, 3)
		if m.top != 0 {
			t.Errorf("%s: wheeling up at the top moves to top %d", name, m.top)
		}
		wheeled(m, tea.MouseWheelDown, 100)
		if want := m.drawnHeight(0, len(m.shown)) - m.bodyHeight(); m.top != want {
			t.Errorf("%s: wheeling down stops at top %d, want %d: the last line at the bottom", name, m.top, want)
		}
		wheeled(m, tea.MouseWheelDown, 3)
		if want := m.drawnHeight(0, len(m.shown)) - m.bodyHeight(); m.top != want {
			t.Errorf("%s: wheeling down at the bottom moves to top %d, want %d", name, m.top, want)
		}
	}
}

func TestLiveStatusWheelReachesTheEndsWhateverTheScreensHeight(t *testing.T) {
	for height := 5; height <= 16; height++ {
		for _, button := range []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelUp} {
			m := mouseOn(t, tea.WindowSizeMsg{Width: 60, Height: height})
			want := 0
			if button == tea.MouseWheelDown {
				want = m.drawnHeight(0, len(m.shown)) - m.bodyHeight()
			} else {
				press(m, "end")
			}
			wheeled(m, button, 200)
			if m.top != want {
				t.Errorf("at height %d, the wheel (%v) stops at top %d, not the end at %d", height, button, m.top, want)
			}
		}
	}
}

func TestLiveStatusWheelShowsEveryRowOnTheWay(t *testing.T) {
	for height := 8; height <= 16; height++ {
		for _, button := range []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelUp} {
			m := mouseOn(t, tea.WindowSizeMsg{Width: 40, Height: height})
			if button == tea.MouseWheelUp {
				press(m, "end")
			}
			seen := map[int]bool{}
			for range 200 {
				for n := m.top; n < m.top+m.bodyHeight(); n++ {
					seen[n] = true
				}
				wheeled(m, button, 1)
			}
			for n := range m.drawnHeight(0, len(m.shown)) {
				if !seen[n] {
					t.Errorf("at height %d, wheeling (%v) never shows screen line %d", height, button, n)
				}
			}
		}
	}
}

func TestLiveStatusWheelNeverMovesTheScreenAgainstItsTurn(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 24, Height: 5}, {Width: 24, Height: 7}, {Width: 40, Height: 6}, {Width: 60, Height: 5}} {
		for turns := 0; turns < 10; turns++ {
			for y := 0; y < size.Height-1; y++ {
				for _, button := range []tea.MouseButton{tea.MouseWheelUp, tea.MouseWheelDown} {
					m := mouseOn(t, size)
					wheeled(m, tea.MouseWheelDown, turns)
					clicked(m, m.width-1, y)
					top := m.top
					wheeled(m, button, 1)
					if moved := m.top - top; (button == tea.MouseWheelUp && moved > 0) || (button == tea.MouseWheelDown && moved < 0) {
						t.Fatalf("at %dx%d after %d turns and a click at screen line %d, the wheel (%v) moves the screen from top %d to %d", size.Width, size.Height, turns, y, button, top, m.top)
					}
				}
			}
		}
	}
}

func TestLiveStatusWheelShowsEveryRowOfATallLine(t *testing.T) {
	for _, size := range []tea.WindowSizeMsg{{Width: 24, Height: 6}, {Width: 24, Height: 7}} {
		for _, button := range []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelUp} {
			m := mouseOn(t, size)
			m.showLines(append(slices.Clone(m.lines), tallLine()), time.Now())
			tall := slices.IndexFunc(m.shown, func(l shownLine) bool { return len(l.drawn) > m.bodyHeight()+1 })
			if tall < 0 {
				t.Fatalf("at %dx%d no line is taller than the screen", size.Width, size.Height)
			}
			if button == tea.MouseWheelUp {
				m.top = m.lastTop()
			}
			seen := map[int]bool{}
			for {
				for n := m.top; n < m.top+m.bodyHeight(); n++ {
					seen[n] = true
				}
				before := m.top
				wheeled(m, button, 1)
				if m.top == before {
					break
				}
			}
			for n := startOf(m, tall); n < startOf(m, tall)+len(m.shown[tall].drawn); n++ {
				if !seen[n] {
					t.Errorf("at %dx%d, wheeling (%v) through line %d never shows its screen line %d", size.Width, size.Height, button, tall, n)
				}
			}
		}
	}
}

// withVariedNotes gives every third line with fields notes of a different
// length, some too long for a short strip, so a line's strip is taller or
// shorter than the next one's.
func withVariedNotes(m *liveStatus) {
	n := 0
	for i := range m.shown {
		if m.shown[i].hasFields() {
			n++
			m.shown[i].fields[notesField].text = strings.Repeat("a note of some length ", n%4*n%7)
		}
	}
	m.layOut()
	m.scroll()
}

// stripped is how the strip and the body look: their height, and what the strip
// says.
func stripped(m *liveStatus) string {
	return fmt.Sprintf("%d %q", m.bodyHeight(), m.strip())
}

func TestLiveStatusWheelMovesOnlyTheScreen(t *testing.T) {
	for name, size := range mouseLayouts {
		m := mouseOn(t, size)
		withVariedNotes(m)
		wentOff := map[string]bool{}
		for cursor := range m.shown {
			m.moveTo(cursor)
			want := stripped(m)
			for _, button := range []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelUp} {
				if button == tea.MouseWheelDown {
					m.top = 0
				}
				for {
					top := m.top
					wheeled(m, button, 1)
					if m.cursor != cursor || stripped(m) != want {
						t.Fatalf("%s: the wheel (%v) moves the highlight to line %d, or changes the strip, from line %d", name, button, m.cursor, cursor)
					}
					if start, end := m.cursorSpan(); !m.shows(start, end) {
						wentOff[fmt.Sprint(button, start < m.top)] = true
					}
					turn := min(wheelStep, m.bodyHeight())
					atEnd := m.top == 0 || m.top == m.drawnHeight(0, len(m.shown))-m.bodyHeight()
					if moved := max(m.top-top, top-m.top); moved != turn && !atEnd {
						t.Fatalf("%s: the wheel (%v) from top %d moves the screen to top %d, not by a turn of %d", name, button, top, m.top, turn)
					}
					if m.top == top {
						break
					}
				}
			}
		}
		if len(wentOff) != 4 {
			t.Errorf("%s: the wheel took the highlight off the screen only as %v, want down and up, above and below", name, wentOff)
		}
	}
}

func TestLiveStatusClickNeverMovesTheScreen(t *testing.T) {
	for name, size := range mouseLayouts {
		m := mouseOn(t, size)
		withVariedNotes(m)
		taller, shorter, filled := 0, 0, 0
		for from := range m.shown {
			for turns := -1; turns < 20; turns += 3 { // -1 is the end of the report
				for y := len(m.headings); y < len(m.headings)+m.bodyHeight(); y++ {
					m.setCursor(from)
					m.top = min(turns*wheelStep, m.lastTop())
					if turns < 0 {
						m.top = m.lastTop()
					}
					top, body := m.top, m.bodyHeight()
					if y >= len(m.headings)+body {
						continue // the strip of the line the cursor starts on covers this row
					}
					want := m.lineAt(top + y - len(m.headings))
					clicked(m, m.width-1, y)
					// The screen stays, unless it would leave room empty under the last line.
					wantTop := min(top, m.lastTop())
					if m.cursor != want || m.top != wantTop {
						t.Fatalf("%s: from line %d at top %d, a click at screen line %d goes to line %d (want %d) and top %d, want top %d", name, from, top, y, m.cursor, want, m.top, wantTop)
					}
					taller, shorter, filled = taller+b2i(m.bodyHeight() < body), shorter+b2i(m.bodyHeight() > body), filled+b2i(m.top < top)
				}
			}
		}
		if taller == 0 || shorter == 0 || filled == 0 {
			t.Errorf("%s: clicks met %d taller and %d shorter strips, and %d moved the screen up to fill the room, want all three", name, taller, shorter, filled)
		}
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func TestLiveStatusClickOnTheMarkerKeepsTheLineWhereItWas(t *testing.T) {
	for name, size := range mouseLayouts {
		m := mouseOn(t, size)
		var folds []int // the lines a click can fold
		for i, l := range m.shown {
			if l.hasFields() && len(l.kids) > 0 {
				// Notes so long that the strip, once the line is highlighted, covers it.
				l.fields[notesField].text = strings.Repeat("a long note ", 30)
				folds = append(folds, i)
			}
		}
		m.layOut()
		if len(folds) == 0 {
			t.Fatalf("%s: no line with fields has others under it", name)
		}
		for _, i := range folds {
			for want := 0; want < m.bodyHeight(); want++ {
				m.setCursor(i)
				x := m.markerColumn()
				m.setCursor(0)
				m.top = max(0, startOf(m, i)-want)
				row, open := startOf(m, i)-m.top, m.shown[i].open
				clicked(m, x, len(m.headings)+row)
				last := m.drawnHeight(0, len(m.shown)) - m.bodyHeight()
				if m.shown[i].open == open || (startOf(m, i)-m.top != row && m.top != max(0, last)) {
					t.Fatalf("%s: a click on line %d's marker, on screen line %d, leaves it open=%v at screen line %d, top %d", name, i, row, m.shown[i].open, startOf(m, i)-m.top, m.top)
				}
				m.fold(open) // put it back
			}
		}
	}
}

// tallLine is a line whose card is taller than any screen the tests use, with
// values too wide for the table at the cards' width: only cards take more than
// one screen line.
func tallLine() statusLine {
	fields := make([]wording, len(columns))
	for i := range fields {
		fields[i] = same(strings.Repeat("a long line ", 40))
	}
	return statusLine{key: "tall", head: "tall", fields: fields}
}

// replacing is a report with the changes made to the lines the view shows now.
type replacing func(lines *[]statusLine)

// inserting puts a line in front of the line with this key.
func inserting(before string) replacing {
	return func(lines *[]statusLine) {
		for i := range *lines {
			if (*lines)[i].key == before {
				*lines = slices.Insert(*lines, i, statusLine{key: "new", head: "new line", fields: slices.Clone((*lines)[i].fields)})
				return
			}
			inserting(before)(&(*lines)[i].kids)
		}
	}
}

// removing takes out the line with this key.
func removing(key string) replacing {
	return func(lines *[]statusLine) {
		*lines = slices.DeleteFunc(*lines, func(l statusLine) bool { return l.key == key })
		for i := range *lines {
			removing(key)(&(*lines)[i].kids)
		}
	}
}

// growingNotes gives the line with this key notes too long for the strip.
func growingNotes(key string) replacing {
	return func(lines *[]statusLine) {
		for i := range *lines {
			if l := &(*lines)[i]; l.key == key && l.hasFields() {
				l.fields = slices.Clone(l.fields)
				l.fields[notesField].text = strings.Repeat("a long note ", 40)
			}
			growingNotes(key)(&(*lines)[i].kids)
		}
	}
}

func TestLiveStatusReportNeverMovesTheScreen(t *testing.T) {
	for name, size := range mouseLayouts {
		for _, place := range []string{"above", "on", "below"} {
			for _, change := range []string{"nothing", "adds a line above the screen", "adds a line between the highlight and the screen", "grows the highlight's notes", "removes the highlight", "removes a line on the screen"} {
				m := mouseOn(t, size)
				wheeled(m, tea.MouseWheelDown, 4)
				var cursor int
				switch place {
				case "above":
					cursor = m.lineAt(m.top) - 2
				case "on":
					cursor = m.lineAt(m.top+m.bodyHeight()/2) + 1
				case "below":
					cursor = m.lineAt(m.top+m.bodyHeight()) + 2
				}
				m.setCursor(cursor)
				at := fmt.Sprintf("%s, highlight %s, a report that %s", name, place, change)
				first, last := m.lineAt(m.top), m.lineAt(m.top+m.bodyHeight()-1)
				var edit replacing
				switch change {
				case "adds a line above the screen":
					edit = inserting(m.shown[max(first-3, 0)].key)
				case "adds a line between the highlight and the screen":
					edit = inserting(m.shown[max(first-1, 0)].key)
				case "grows the highlight's notes":
					edit = growingNotes(m.shown[cursor].key)
				case "removes the highlight":
					edit = removing(m.shown[cursor].key)
				case "removes a line on the screen":
					edit = removing(m.shown[last].key)
				default:
					edit = func(*[]statusLine) {}
				}
				before := map[string]int{} // each shown line on the screen: its screen line
				for _, row := range m.rows() {
					before[row.key] = row.at
				}
				key, top := m.shown[cursor].key, m.top
				// A line that's removed takes its room with it: the lines after it move up.
				removedAt := 1 << 30
				if strings.HasPrefix(change, "removes") {
					removed := key
					if change == "removes a line on the screen" {
						removed = m.shown[last].key
					}
					if was, ok := before[removed]; ok {
						removedAt = was
					}
				}
				edit(&m.lines)
				m.showLines(m.lines, time.Now())
				for _, row := range m.rows() {
					if was, ok := before[row.key]; ok && was != row.at && was < removedAt {
						t.Errorf("%s: line %q moves from screen line %d to %d", at, row.key, was, row.at)
					}
				}
				if change != "removes the highlight" && m.shown[m.cursor].key != key {
					t.Errorf("%s: the highlight goes from %q to %q", at, key, m.shown[m.cursor].key)
				}
				if m.top != top && change == "nothing" {
					t.Errorf("%s: the screen moves from top %d to %d", at, top, m.top)
				}
			}
		}
	}
}

// A report with none of the lines that were on screen, and shorter than the
// screen was tall, shows all of its lines.
func TestLiveStatusShowsAShrunkReportWhole(t *testing.T) {
	for _, n := range []int{1, 3} {
		m := mouseOn(t, mouseLayouts["table"])
		m.top = m.lastTop()
		var lines []statusLine
		for i := range n {
			lines = append(lines, statusLine{key: fmt.Sprint("new", i), head: "a new line"})
		}
		m.showLines(lines, time.Now())
		if m.top != 0 {
			t.Errorf("a report of %d lines shows from top %d, want 0", n, m.top)
		}
	}
}

// A line partly above the screen that comes back shorter, as the last line of
// a report, stays in view.
func TestLiveStatusShowsALineThatShrinksUnderTheScreen(t *testing.T) {
	m := mouseOn(t, mouseLayouts["cards"])
	tall := tallLine()
	m.showLines([]statusLine{{key: "a", head: "a"}, {key: "b", head: "b"}, tall}, time.Now())
	m.top = m.drawnHeight(0, 2) + 2
	if m.top > m.lastTop() {
		t.Fatalf("setup: the screen at top %d starts past the last screenful at %d", m.top, m.lastTop())
	}
	m.showLines([]statusLine{{key: "a", head: "a"}, {key: "b", head: "b"}, {key: "tall", head: "short"}}, time.Now())
	if end := m.drawnHeight(0, len(m.shown)); m.top >= end {
		t.Errorf("the screen starts at line %d, past the report's %d lines", m.top, end)
	}
}

func TestLiveStatusUpAndDownShowALineWithNoRowOnScreen(t *testing.T) {
	for name, size := range mouseLayouts {
		for _, by := range []int{1, -1} {
			for cursor := range 12 {
				m := mouseOn(t, size)
				withVariedNotes(m)
				m.moveTo(cursor + 1)
				// Wheeled off the screen, or under its strip after a click.
				for _, setUp := range []func(){
					func() { m.top = startOf(m, m.cursor) + len(m.shown[m.cursor].drawn) },
					func() { m.top = max(0, startOf(m, m.cursor)-m.bodyHeight()-1) },
				} {
					m.moveTo(cursor + 1)
					setUp()
					if start, end := m.cursorSpan(); m.shows(start, end) {
						continue
					}
					from := m.cursor
					press(m, map[int]string{1: "down", -1: "up"}[by])
					if m.cursor != from+by {
						t.Errorf("%s: from line %d off the screen, a press (%d) goes to line %d", name, from, by, m.cursor)
					}
					if start, end := m.cursorSpan(); !m.shows(start, end) {
						t.Errorf("%s: from line %d off the screen, a press (%d) leaves line %d off it", name, from, by, m.cursor)
					}
				}
			}
		}
	}
}

// From a line that fits the screen but is partly below it, ↓ first shows the
// rest of the line, and only the next press goes to the next line.
func TestLiveStatusDownFromALinePartlyBelowTheScreenShowsItWholeFirst(t *testing.T) {
	for _, name := range []string{"cards"} {
		m := mouseOn(t, mouseLayouts[name])
		tried := 0
		for i := range m.shown {
			m.moveTo(i)
			start, end := m.cursorSpan()
			if end-start < 2 || end-start > m.bodyHeight() {
				continue
			}
			m.top = max(0, start-m.bodyHeight()+1) // only its first row is on the screen
			if m.top > m.lastTop() || end <= m.top+m.bodyHeight() {
				continue // the screen can't be there, or shows all of the line
			}
			tried++
			press(m, "down")
			if m.cursor != i {
				t.Errorf("%s: ↓ from line %d, partly below the screen, goes to line %d", name, i, m.cursor)
			}
			if start < m.top || end > m.top+m.bodyHeight() {
				t.Errorf("%s: ↓ from line %d, partly below the screen, leaves its rows %d to %d off the screen at top %d", name, i, start, end, m.top)
			}
		}
		if tried == 0 {
			t.Errorf("%s: no line of two rows or more fits the screen", name)
		}
	}
}

// A click on a line taller than the screen, partly on it, leaves ↓ scrolling
// through the rest of the line before it goes to the next.
func TestLiveStatusDownAfterAClickOnATallLineShowsEachOfItsRows(t *testing.T) {
	for _, name := range []string{"cards"} {
		m := mouseOn(t, mouseLayouts[name])
		tall := tallLine()
		m.showLines([]statusLine{{key: "a", head: "a"}, tall, {key: "b", head: "b"}}, time.Now())
		start, end := startOf(m, 1), startOf(m, 2)
		m.top = start - 2 // the line's first rows are on the screen, and the rest below it
		clicked(m, m.width-1, len(m.headings)+2)
		if m.cursor != 1 || end-start <= m.bodyHeight() {
			t.Fatalf("%s: setup: the click goes to line %d, whose %d rows are not taller than the screen's %d", name, m.cursor, end-start, m.bodyHeight())
		}
		seen := map[int]bool{}
		for m.cursor == 1 {
			for n := m.top; n < m.top+m.bodyHeight(); n++ {
				seen[n] = true
			}
			press(m, "down")
		}
		for n := start; n < end; n++ {
			if !seen[n] {
				t.Errorf("%s: after a click on the tall line, ↓ never shows its screen line %d (of %d to %d)", name, n, start, end)
			}
		}
	}
}

func TestLiveStatusClickHighlightsAnyLineOfAShownLineAndKeepsTheScreen(t *testing.T) {
	for name, size := range mouseLayouts {
		m := mouseOn(t, size)
		wheeled(m, tea.MouseWheelDown, 1)
		top := m.top
		for i := range m.shown {
			for row := range m.shown[i].drawn {
				y := len(m.headings) + startOf(m, i) + row - m.top
				if y < len(m.headings) || y >= len(m.headings)+m.bodyHeight() {
					continue
				}
				clicked(m, m.width-1, y)
				if m.cursor != i || m.top != top {
					t.Errorf("%s: a click on line %d, row %d, puts the highlight on line %d at top %d, want top %d", name, i, row, m.cursor, m.top, top)
				}
			}
		}
	}
}

func TestLiveStatusClickOnAnythingButALineChangesNothing(t *testing.T) {
	for name, size := range mouseLayouts {
		size.Height = 100 // room below the last line
		m := mouseOn(t, size)
		m.moveTo(3)
		before := screen(m)
		rows := []int{len(m.headings) + m.drawnHeight(0, len(m.shown)), size.Height - 2, size.Height - 1}
		if len(m.headings) > 0 {
			rows = append(rows, 0)
		}
		for _, y := range rows {
			clicked(m, 1, y)
			if m.cursor != 3 || !slices.Equal(screen(m), before) {
				t.Errorf("%s: a click on screen line %d changes the view", name, y)
			}
		}
	}
	clicked(newLiveStatus(statusFeed{}), 0, 0) // before the first report, there's no line
}

func TestLiveStatusClickOnTheMarkerFoldsAndOnlyThere(t *testing.T) {
	for name, size := range mouseLayouts {
		m := mouseOn(t, size)
		// a line with others under it, below the first line
		goal := slices.IndexFunc(m.shown, func(l shownLine) bool { return len(l.kids) > 0 && l.depth > 0 })
		row := len(m.headings) + startOf(m, goal)
		marker := strings.Index(uncolored(m.shown[goal].drawn[0]), "▾")
		x := markWidth + lipgloss.Width(uncolored(m.shown[goal].drawn[0])[:marker])
		count := len(m.shown)

		clicked(m, x+2, row)
		if m.cursor != goal || len(m.shown) != count {
			t.Errorf("%s: a click beside the marker folds the line or misses it", name)
		}
		m.moveTo(0)
		clicked(m, x, row)
		if m.cursor != goal || m.shown[goal].open || len(m.shown) >= count {
			t.Errorf("%s: a click on the marker doesn't highlight and close the line", name)
		}
		clicked(m, x, row)
		if !m.shown[goal].open || len(m.shown) != count {
			t.Errorf("%s: a second click on the marker doesn't open the line again", name)
		}

		leaf := slices.IndexFunc(m.shown, func(l shownLine) bool { return len(l.kids) == 0 && l.depth > 0 })
		leafRow := len(m.headings) + startOf(m, leaf) - m.top
		if leafRow < len(m.headings) || leafRow >= len(m.headings)+m.bodyHeight() {
			m.moveTo(leaf)
			leafRow = len(m.headings) + startOf(m, leaf) - m.top
		}
		m.moveTo(0)
		clicked(m, markWidth+indentWidth(m.shown[leaf].depth)-2, leafRow)
		if m.cursor != leaf || len(m.shown) != count {
			t.Errorf("%s: a click where a line with nothing under it has no marker does more than highlight it", name)
		}
	}
}

// TestLiveStatusReadsGitHubAndPullsTheLedgerWhenDue leaves the view open for two
// minutes on a machine that doesn't run the crew, with a refresh asked for
// along the way, and GitHub failing from 3 seconds on.
func TestLiveStatusReadsGitHubAndPullsTheLedgerWhenDue(t *testing.T) {
	c := statusLedger(t)
	writeFile(t, c, "laptop\n", "host") // another machine runs the crew
	writeFile(t, c, "REPO="+t.TempDir()+"\n", "projects", "p", "project.env")
	openPRs(c)
	fakes := fakesOf(c)
	calls := logCalls(t, fakes)
	g := gitRepo{t, c.Home}
	g.git("init", "-q")
	g.git("add", "-A")
	g.git("commit", "-qm", "home")
	before := homeState(t, c)

	clock := tenOClock
	start := clock
	m := newLiveStatus(feedOf(c, "p", othersInFull, false))
	m.now = func() time.Time { return clock }
	var reads, pulls []time.Duration
	var lastSync []bool // for each second, whether 013-risky's merge check went by the last sync
	calls.skip(t)
	settle(m, m.Init())
	for {
		since := clock.Sub(start)
		for _, l := range calls.next(t) {
			switch {
			case strings.HasPrefix(l, "gh pr view https://github.com/o/r/pull/9 "):
				reads = append(reads, since)
			case strings.HasPrefix(l, "git ") && strings.Contains(l, " pull "):
				pulls = append(pulls, since)
			}
		}
		i := lineOf(m, "013-risky")
		lastSync = append(lastSync, i >= 0 && strings.Contains(says(m.shown[i].statusLine), "as of the last sync"))

		if since == 2*time.Minute {
			break
		}
		clock = clock.Add(time.Second)
		switch clock.Sub(start) {
		case 3 * time.Second: // GitHub stops answering, from here on
			fakes.change(func() { fakes.gh.Down = true })
		case 99 * time.Second:
			settle(m, press(m, "r"))
		}
		_, cmd := m.Update(beat{})
		settle(m, cmd)
	}
	s := time.Second
	if want := []time.Duration{0, 30 * s, 60 * s, 90 * s, 99 * s}; !slices.Equal(reads, want) {
		t.Errorf("GitHub was read at %v, want %v", reads, want)
	}
	if want := []time.Duration{0, 60 * s, 99 * s}; !slices.Equal(pulls, want) {
		t.Errorf("the ledger was pulled at %v, want %v", pulls, want)
	}
	for second, went := range lastSync {
		if failed := second >= 30; went != failed {
			t.Errorf("at %ds, 013-risky's merge check went by the last sync: %v, want %v (GitHub's latest read failed: %v)", second, went, failed, failed)
		}
	}
	if after := homeState(t, c); after != before {
		t.Errorf("the view changed the home:\nbefore %s\nafter  %s", before, after)
	}
}

// homeState is what git says of the home: what's changed in it, and its HEAD.
func homeState(t *testing.T, c *Crew) string {
	t.Helper()
	return gitOut(t, c.Home, "status", "--porcelain") + " " + gitOut(t, c.Home, "rev-parse", "HEAD")
}

// liveCrew is statusLedger with p's clone a real repo: a stack in flight whose
// parent tips are pushed, an open PR stacked on it, a PR that targets a branch
// other than its task's base, and a PR that can merge now. GitHub has every PR
// open, and calls logs what the fakes and git are asked.
type liveCrew struct {
	*Crew
	repo  string
	fakes *fakes
	calls *callLog
}

func newLiveCrew(t *testing.T) liveCrew {
	t.Helper()
	c := statusLedger(t)
	l := liveCrew{Crew: c, repo: stackRepo(t, "agent/lower", "agent/upper", "agent/top", "agent/moved", "agent/old", "agent/ready"), fakes: fakesOf(c)}
	l.calls = logCalls(t, l.fakes)
	writeFile(t, c, "REPO="+l.repo+"\n", "projects", "p", "project.env")
	l.listWorkers("idle")
	reportTask(t, c, "p", "020-lower", false, "status: working", "base: main", "branch: agent/lower", "worker_job: w20")
	reportTask(t, c, "p", "021-upper", false, "status: working", "base: agent/lower", "branch: agent/upper")
	reportTask(t, c, "p", "022-top", false, "status: pr-open", "base: agent/upper", "branch: agent/top",
		"pr: https://github.com/o/r/pull/22", "pr_state: open", "pr_base: agent/upper")
	reportTask(t, c, "p", "023-moved", false, "status: working", "base: main", "branch: agent/moved",
		"pr: https://github.com/o/r/pull/23", "pr_state: open", "pr_base: agent/old")
	reportTask(t, c, "p", "024-ready", false, "status: pr-open", "risk: low", "base: main", "branch: agent/ready",
		"pr: https://github.com/o/r/pull/24", "pr_state: open", "pr_base: main", "worker_job: w24")
	openPRs(c)
	return l
}

// openPRs has GitHub up, and answering for the PR of every task in c's ledger
// as it is now: open, on main, and able to merge.
func openPRs(c *Crew) {
	f := fakesOf(c)
	f.change(func() {
		f.gh.Down = false
		for _, p := range c.projects("") {
			for _, t := range c.tasks(p) {
				if t.PR() != "" {
					f.gh.PRs = append(f.gh.PRs, fakePR{URL: t.PR(), State: "OPEN", Base: "main", Mergeable: "MERGEABLE"})
				}
			}
		}
	})
}

// listWorkers has claude agents list the workers w1 and w20 as working, and
// w24, 024-ready's worker, in the state given.
func (l liveCrew) listWorkers(w24 string) {
	l.fakes.change(func() {
		l.fakes.claude.Jobs = []fakeJob{{ID: "w1", State: "working", Open: true}, {ID: "w20", State: "working", Open: true}, {ID: "w24", State: w24, Open: true}}
	})
}

// listingFails has claude agents fail, or answer again.
func (l liveCrew) listingFails(fails bool) {
	l.fakes.change(func() { l.fakes.claude.ListingFails = fails })
}

// moveOn puts a new commit on a branch's tip on origin, as its worker would by
// pushing, and returns the tip it had.
func (l liveCrew) moveOn(t *testing.T, branch string) string {
	t.Helper()
	g := gitRepo{t, l.repo}
	was := g.git("rev-parse", "refs/remotes/origin/"+branch)
	g.git("update-ref", "refs/remotes/origin/"+branch, g.git("commit-tree", was+"^{tree}", "-p", was, "-m", "moved on"))
	return was
}

// The calls a second of the live view made, counted by what they read.
type liveCalls struct{ builds, listings, branchCalls, ghCalls, pulls int }

// countCalls sorts calls by what they read: the workers, p's branches, GitHub,
// or the ledger.
func (l liveCrew) countCalls(calls []string) liveCalls {
	var n liveCalls
	for _, call := range calls {
		switch {
		case strings.HasPrefix(call, "claude agents "):
			n.listings++
		case strings.HasPrefix(call, "git -C "+l.repo+" "):
			n.branchCalls++
		case strings.HasPrefix(call, "gh "):
			n.ghCalls++
		case strings.HasPrefix(call, "git ") && strings.Contains(call, " pull "):
			n.pulls++
		}
	}
	return n
}

// secondsWhen is the seconds, from the start, in which a holds.
func secondsWhen(seconds []liveCalls, holds func(liveCalls) bool) []time.Duration {
	var at []time.Duration
	for i, n := range seconds {
		if holds(n) {
			at = append(at, time.Duration(i)*time.Second)
		}
	}
	return at
}

// For a minute, with a task file changing every few seconds, the live view
// lists the workers and reads the tasks' branches every 15 seconds, however
// often it builds. GitHub is read every 30 seconds and the ledger pulled every
// minute.
func TestLiveStatusListsWorkersAndReadsBranchesWhenDue(t *testing.T) {
	l := newLiveCrew(t)
	writeFile(t, l.Crew, "laptop\n", "host") // another machine runs the crew, so the ledger is pulled
	g := gitRepo{t, l.Home}
	g.git("init", "-q")
	g.git("add", "-A")
	g.git("commit", "-qm", "home")
	l.calls.skip(t)
	l.readBranches([]string{"p"})
	oneRead := l.countCalls(l.calls.next(t)).branchCalls

	feed := feedOf(l.Crew, "p", othersInFull, false)
	var builds atomic.Int32
	build := feed.build
	feed.build = func(r statusReads) (statusReport, error) { builds.Add(1); return build(r) }
	l.calls.skip(t)
	var seconds []liveCalls
	run := newLiveRun(feed)
	for s := 0; ; s++ {
		n := l.countCalls(l.calls.next(t))
		n.builds = int(builds.Swap(0))
		seconds = append(seconds, n)
		if s == 60 {
			break
		}
		if s%4 == 3 { // the ledger changes under the view
			reportTask(t, l.Crew, "p", "012-idea", s%8 == 3, "status: draft", "base: main")
		}
		run.second()
	}

	built := secondsWhen(seconds, func(n liveCalls) bool { return n.builds > 0 })
	listed := secondsWhen(seconds, func(n liveCalls) bool { return n.listings > 0 })
	branchesRead := secondsWhen(seconds, func(n liveCalls) bool { return n.branchCalls > 0 })
	gitHubRead := secondsWhen(seconds, func(n liveCalls) bool { return n.ghCalls > 0 })
	pulled := secondsWhen(seconds, func(n liveCalls) bool { return n.pulls > 0 })
	t.Logf("built in %d seconds; listed the workers at %v; read the branches at %v, %d git calls a read; read GitHub at %v; pulled at %v",
		len(built), listed, branchesRead, oneRead, gitHubRead, pulled)

	s := time.Second
	every15s := []time.Duration{0, 15 * s, 30 * s, 45 * s, 60 * s}
	if len(built) < 20 {
		t.Errorf("the view built its report in %d seconds of 61, want every 3s at least", len(built))
	}
	for i, n := range seconds {
		if n.listings > 1 || n.branchCalls > oneRead {
			t.Errorf("at %ds, the view listed the workers %d times and ran git %d times in the clone, want once and one read's %d at most", i, n.listings, n.branchCalls, oneRead)
		}
	}
	if !slices.Equal(listed, every15s) {
		t.Errorf("the workers were listed at %v, want every 15s", listed)
	}
	if !slices.Equal(branchesRead, every15s) {
		t.Errorf("the branches were read at %v, want every 15s", branchesRead)
	}
	if !slices.Equal(gitHubRead, []time.Duration{0, 30 * s, 60 * s}) {
		t.Errorf("GitHub was read at %v, want every 30s", gitHubRead)
	}
	if !slices.Equal(pulled, []time.Duration{0, 60 * s}) {
		t.Errorf("the ledger was pulled at %v, want every minute", pulled)
	}
}

// liveRun is a live view run second by second, as its beat runs it, with each
// command it gives run to the end before the next second.
type liveRun struct {
	m     *liveStatus
	clock time.Time
}

// newLiveRun opens a view on feed at tenOClock.
func newLiveRun(feed statusFeed) *liveRun {
	r := &liveRun{m: newLiveStatus(feed), clock: tenOClock}
	r.m.now = func() time.Time { return r.clock }
	settle(r.m, r.m.Init())
	return r
}

// second moves the clock on a second and lets the view do what's due.
func (r *liveRun) second() {
	r.clock = r.clock.Add(time.Second)
	_, cmd := r.m.Update(beat{})
	settle(r.m, cmd)
}

// open is how long the view has been open.
func (r *liveRun) open() time.Duration { return r.clock.Sub(tenOClock) }

// fields are what the view has of a task after its ID, as the plain text
// words them: its status, worker, PR, model, effort and notes; none when it
// isn't on show.
func (r *liveRun) fields(id string) []string {
	if i := lineOf(r.m, id); i >= 0 {
		return texts(r.m.shown[i].fields)
	}
	return make([]string, len(columns))
}

// says is what the view shows of a task after its ID, its fields joined.
func (r *liveRun) says(id string) string { return strings.Join(r.fields(id), "  ") }

// A change to a task file shows with the next build, within 3 seconds, and
// the view lists no workers and reads no branches to show it.
func TestLiveStatusShowsALedgerChangeWithoutReadingAgain(t *testing.T) {
	l := newLiveCrew(t)
	run := newLiveRun(feedOf(l.Crew, "p", othersInFull, false))
	for range 5 {
		run.second()
	}
	l.calls.skip(t)
	reportTask(t, l.Crew, "p", "020-lower", false, "status: needs-input", "base: main", "branch: agent/lower", "worker_job: w20")
	reportTask(t, l.Crew, "p", "024-ready", true, "status: pr-open", "risk: low", "base: main", "branch: agent/ready",
		"pr: https://github.com/o/r/pull/24", "pr_state: open", "pr_base: main", "worker_job: w24")
	changed := run.open()
	for run.fields("020-lower")[statusField] != "needs-input" || !strings.Contains(run.says("024-ready"), "1 open question(s)") {
		if run.open()-changed == 3*time.Second {
			t.Fatalf("3s after the ledger changed, the view shows 020-lower %q and 024-ready %q", run.says("020-lower"), run.says("024-ready"))
		}
		run.second()
	}
	if calls := l.calls.next(t); len(calls) > 0 {
		t.Errorf("to show the change, the view ran:\n%s", strings.Join(calls, "\n"))
	}
}

// A worker's change of state, and a restack becoming needed, show within 15
// seconds. After r, they show as soon as the reads it starts come back.
func TestLiveStatusShowsWorkersAndRestacksWithin15Seconds(t *testing.T) {
	l := newLiveCrew(t)
	run := newLiveRun(feedOf(l.Crew, "p", othersInFull, false))
	for range 5 {
		run.second()
	}
	// 024-ready's worker starts on a round, and 020-lower's branch moves on
	// under 021-upper.
	l.listWorkers("working")
	lowerWas := l.moveOn(t, "agent/lower")
	for range 15 {
		run.second()
	}
	if got := run.fields("024-ready"); got[workerField] != "working" || !strings.HasPrefix(got[notesField], "not yet: worker busy") {
		t.Errorf("15s after its worker started, 024-ready shows %q", got)
	}
	if got := run.says("021-upper"); !strings.Contains(got, "needs restack: 020-lower moved") {
		t.Errorf("15s after 020-lower moved on, 021-upper shows %q", got)
	}

	// Both go back; r shows it at once.
	l.listWorkers("idle")
	gitRepo{t, l.repo}.git("update-ref", "refs/remotes/origin/agent/lower", lowerWas)
	settle(run.m, press(run.m, "r"))
	if got := run.fields("024-ready"); got[workerField] != "idle" || !strings.HasPrefix(got[notesField], "can merge") {
		t.Errorf("after r, with its worker idle, 024-ready shows %q", got)
	}
	if got := run.says("021-upper"); strings.Contains(got, "needs restack") {
		t.Errorf("after r, with 020-lower back where it was, 021-upper shows %q", got)
	}
}

// Until the workers are first listed and the branches first read, the view
// claims nothing they could contradict.
func TestLiveStatusClaimsNothingBeforeTheFirstReads(t *testing.T) {
	l := newLiveCrew(t)
	hold := make(chan struct{})
	feed := feedOf(l.Crew, "p", othersInFull, false)
	listWorkers, readBranches := feed.listWorkers, feed.readBranches
	feed.listWorkers = func() *workerList { <-hold; return listWorkers() }
	feed.readBranches = func() branchReads { <-hold; return readBranches() }
	m := newLiveStatus(feed)
	m.now = func() time.Time { return tenOClock }
	msgs := make(chan tea.Msg, 8)
	inBackground(m.Init(), msgs)
	handle := func() {
		_, cmd := m.Update(next(t, msgs))
		inBackground(cmd, msgs)
	}
	// Until a report built from GitHub's answer is on show.
	for m.reads.prs == nil || m.building.running || m.building.asked || len(m.shown) == 0 {
		handle()
	}

	openAll(m)
	for _, line := range m.shown {
		if strings.Contains(says(line.statusLine), "can merge") {
			t.Errorf("before the first listing, %s says %q", line.head, says(line.statusLine))
		}
	}
	if got := m.shown[0].head; got != "workers running: not listed yet" {
		t.Errorf("before the first listing, the workers line is %q", got)
	}
	for _, id := range []string{"001-in-flight", "020-lower", "024-ready"} {
		if got := lineOf(m, id); got < 0 || m.shown[got].fields[workerField].text != "not listed yet" {
			t.Errorf("before the first listing, %s's worker isn't said to be not listed yet", id)
		}
	}
	for _, id := range []string{"021-upper", "023-moved"} {
		if got := lineOf(m, id); got < 0 || !strings.Contains(says(m.shown[got].statusLine), "branches not read yet") {
			t.Errorf("before the first branch read, %s doesn't say its branches aren't read yet", id)
		}
	}
	// git is never asked about 020-lower: it isn't stacked, and has no PR.
	if got := lineOf(m, "020-lower"); got < 0 || strings.Contains(says(m.shown[got].statusLine), "branches not read yet") {
		t.Errorf("before the first branch read, 020-lower is shown as %q", says(m.shown[got].statusLine))
	}

	close(hold) // the reads come back, and with them what they say
	shows := func(id string) string { return says(m.shown[lineOf(m, id)].statusLine) }
	for !strings.Contains(shows("024-ready"), "can merge") || !strings.Contains(shows("023-moved"), "PR targets agent/old, not main") {
		handle()
	}
}

// When listing the workers starts failing, the build after says so, and no
// row says can merge until a listing succeeds again.
func TestLiveStatusSaysWhenTheWorkersCouldntBeListed(t *testing.T) {
	l := newLiveCrew(t)
	run := newLiveRun(feedOf(l.Crew, "p", othersInFull, false))
	for run.open() < 60*time.Second {
		run.second()
		switch run.open() {
		case 20 * time.Second: // claude agents fails from here, until 40s
			l.listingFails(true)
		case 40 * time.Second:
			l.listingFails(false)
		}
		// The listings at 30s fails; the one at 45s succeeds.
		failed := run.open() >= 30*time.Second && run.open() < 45*time.Second
		got := run.says("024-ready")
		if failed && (!strings.Contains(got, "workers couldn't be listed") || strings.Contains(got, "can merge")) {
			t.Errorf("at %v, after a listing failed, 024-ready shows %q", run.open(), got)
		}
		if !failed && !strings.Contains(got, "can merge") {
			t.Errorf("at %v, after a listing succeeded, 024-ready shows %q", run.open(), got)
		}
	}
}

// tickFeed is a feed whose builds give r and whose reads bring in nothing but
// what the tick's service says, which readTick reads.
func tickFeed(r statusReport, readTick func() (tickService, error)) statusFeed {
	return statusFeed{
		pullLedger:   func() {},
		listWorkers:  func() *workerList { return nil },
		readBranches: func() branchReads { return nil },
		readPRs:      func() prReads { return nil },
		readTick: func() *tickRead {
			s, err := readTick()
			return &tickRead{s, err}
		},
		build: func(statusReads) (statusReport, error) { return r, nil },
	}
}

// TestLiveStatusCountsDownToTheTickSystemdReports replays what this machine's
// systemd said of the tick's timer around one of its runs, a beat a second.
func TestLiveStatusCountsDownToTheTickSystemdReports(t *testing.T) {
	reports := tickTimerReports(t)
	clock := reports[0].at
	reads := 0
	m := newLiveStatus(tickFeed(statusReport{}, func() (tickService, error) {
		reads++
		latest := reports[0]
		for _, r := range reports {
			if !r.at.After(clock) {
				latest = r
			}
		}
		// systemd lists no next run while one is under way.
		next, err := nextTickOf(latest.listTimers)
		return tickService{next: next, ticking: next.IsZero()}, err
	}))
	m.now = func() time.Time { return clock }
	settle(m, m.Init())
	var said []string
	for range 15 {
		said = append(said, m.tickWords())
		clock = clock.Add(time.Second)
		_, cmd := m.Update(beat{})
		settle(m, cmd)
	}
	// The first beat is at 1796244474.62. systemd gave 1796244478.89 for the
	// run, said it was running from 1796244479.65 and, once it had ended,
	// gave 1796244659.66 for the next. From the run's time, the view read it
	// again every 2s.
	running := slices.Repeat([]string{"tick running"}, 6)
	want := slices.Concat([]string{"tick in 0:05", "tick in 0:04", "tick in 0:03", "tick in 0:02", "tick in 0:01", "tick due", "tick due"},
		running, []string{"tick in 2:53", "tick in 2:52"})
	if !slices.Equal(said, want) {
		t.Errorf("a beat a second, the bar said\n%q\nwant\n%q", said, want)
	}
	if reads != 6 {
		t.Errorf("the view read the timer %d times, want 6: once to start, then every 2s from the run's time until systemd said when the next is", reads)
	}
	if got := m.bar(); !strings.Contains(got, ", tick in 2:51") {
		t.Errorf("the bar says %q, want the countdown in it", got)
	}
}

func TestLiveStatusSaysWhenTickWontRun(t *testing.T) {
	inNinety := tickService{next: tenOClock.Add(90 * time.Second)}
	off := tickService{off: "crew-tick.timer isn't active"}
	p, q := projectReport{Name: "p", InScope: true}, projectReport{Name: "q", Folded: true}
	pausedP, pausedQ := p, q
	pausedP.Paused, pausedQ.Paused = true, true
	cases := []struct {
		name     string
		service  tickService
		projects []projectReport
		want     string
	}{
		{"a loaded launchd job, which gives no time", tickService{}, []projectReport{p, q}, "tick on"},
		{"the timer off", off, []projectReport{p, q}, "tick disabled"},
		{"the timer off, and every project paused", off, []projectReport{pausedP, pausedQ}, "tick disabled"},
		{"every project paused", inNinety, []projectReport{pausedP, pausedQ}, "tick paused"},
	}
	for _, tc := range cases {
		m := newLiveStatus(tickFeed(statusReport{Projects: tc.projects}, func() (tickService, error) { return tc.service, nil }))
		m.now = func() time.Time { return tenOClock }
		settle(m, m.Init())
		if got := m.tickWords(); got != tc.want {
			t.Errorf("with %s, the bar says %q, want %q", tc.name, got, tc.want)
		}
	}
}

// TestLiveStatusSeesTheTickTimerTurnOff turns the timer off, as crew host down
// does, and sees the bar say so at the view's next read of it; then turns it on
// and sees it at once with r.
func TestLiveStatusSeesTheTickTimerTurnOff(t *testing.T) {
	timer := tickService{next: tenOClock.Add(time.Hour)}
	clock := tenOClock
	m := newLiveStatus(tickFeed(statusReport{}, func() (tickService, error) { return timer, nil }))
	m.now = func() time.Time { return clock }
	settle(m, m.Init())
	timer = tickService{off: "crew-tick.timer isn't active"}
	for clock.Sub(tenOClock) < readTickEvery {
		if got := m.tickWords(); got == "tick disabled" {
			t.Fatalf("%v after the timer turned off, before the view read it again, the bar says %q", clock.Sub(tenOClock), got)
		}
		clock = clock.Add(time.Second)
		_, cmd := m.Update(beat{})
		settle(m, cmd)
	}
	if got := m.tickWords(); got != "tick disabled" {
		t.Errorf("%v after the timer turned off, the bar says %q, want tick disabled", readTickEvery, got)
	}
	// r reads it at once, as after crew host up.
	timer = tickService{next: clock.Add(time.Minute)}
	settle(m, press(m, "r"))
	if got := m.tickWords(); got != "tick in 1:00" {
		t.Errorf("after the timer turned on and r, the bar says %q, want tick in 1:00", got)
	}
}

func TestLiveStatusLeavesTheTickOutWhenItCantReadTheTimer(t *testing.T) {
	var readErr error
	clock := tenOClock
	m := newLiveStatus(tickFeed(statusReport{}, func() (tickService, error) {
		return tickService{next: clock.Add(time.Minute)}, readErr
	}))
	m.now = func() time.Time { return clock }
	readErr = errors.New("systemctl --user list-timers: exit status 1")
	settle(m, m.Init())
	if got := m.bar(); strings.Contains(got, "tick") || !strings.HasPrefix(got, "updated 10:00:00") {
		t.Errorf("when its first read of the timer fails, the bar says %q, want the report's time and no tick", got)
	}
	readErr = nil
	clock = clock.Add(readTickEvery)
	_, cmd := m.Update(beat{})
	settle(m, cmd)
	if got := m.bar(); !strings.Contains(got, "tick in 1:00") {
		t.Fatalf("once the timer's read works, the bar says %q, want a countdown", got)
	}
	readErr = errors.New("systemctl --user list-timers: exit status 1")
	clock = clock.Add(readTickEvery)
	_, cmd = m.Update(beat{})
	settle(m, cmd)
	if got := m.bar(); strings.Contains(got, "tick") || !strings.HasPrefix(got, "updated 10:00:30") {
		t.Errorf("when a later read of the timer fails, the bar says %q, want the latest report's time and no tick", got)
	}
}

func TestJobIsOverdueOnceItRunsPastItsNextStart(t *testing.T) {
	started := tenOClock
	cases := []struct {
		name    string
		running bool
		at      time.Time
		want    bool
	}{
		{"running, before its next start", true, started.Add(14 * time.Second), false},
		{"running, at its next start", true, started.Add(15 * time.Second), true},
		{"done, long after", false, started.Add(time.Hour), false},
	}
	for _, tc := range cases {
		j := job{every: 15 * time.Second, running: tc.running, last: started}
		if got := j.overdue(tc.at); got != tc.want {
			t.Errorf("%s, overdue is %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestLiveStatusLeavesTheTickOutWhileAReadOfTheTimerHangs(t *testing.T) {
	hang := make(chan struct{})
	defer close(hang)
	var reads atomic.Int32
	clock := tenOClock
	m := newLiveStatus(tickFeed(statusReport{}, func() (tickService, error) {
		if reads.Add(1) > 1 {
			<-hang
		}
		return tickService{next: tenOClock.Add(time.Minute)}, nil
	}))
	m.now = func() time.Time { return clock }
	settle(m, m.Init())
	clock = clock.Add(readTickEvery)
	_, cmd := m.Update(beat{})
	inBackground(cmd, make(chan tea.Msg, 8))
	if got := m.bar(); !strings.Contains(got, "tick in 0:45") {
		t.Fatalf("as the view reads the timer again, the bar says %q, want what it read last", got)
	}
	clock = clock.Add(readTickEvery)
	m.Update(beat{})
	if got := m.bar(); strings.Contains(got, "tick") || !strings.HasPrefix(got, "updated 10:00:00") {
		t.Errorf("once that read has hung until the next was due, the bar says %q, want the report's time and no tick", got)
	}
}

// handedOver is what the view handed the terminal to, and what it does once
// that ends.
type handedOver struct {
	pager *exec.Cmd
	ended tea.ExecCallback
}

// handingOver has m hand the terminal to the test instead: each program it
// would run goes on the list.
func handingOver(m *liveStatus) *[]handedOver {
	var got []handedOver
	m.handOver = func(c *exec.Cmd, ended tea.ExecCallback) tea.Cmd {
		got = append(got, handedOver{c, ended})
		return nil
	}
	return &got
}

// pagerView is a live view of fullStatusLedger's report, with the cursor on
// 010-parent's line, which handingOver records the pager of. The pager runs
// through sh, and the tests' pager is cat.
func pagerView(t *testing.T) (m *liveStatus, handed *[]handedOver, taskFile string) {
	t.Helper()
	c := fullStatusLedger(t)
	onlyOnPath(t, "git", "sh", "cat")
	m = liveOn(readReport(c, "p"))
	goTo(t, m, "010-parent")
	return m, handingOver(m), c.path("projects", "p", "tasks", "010-parent.md")
}

// On a task's line, s hands the terminal to the user's pager, run through sh
// so PAGER may hold arguments, on what crew show prints for that task.
func TestLiveStatusShowsTheCursorsTaskInThePager(t *testing.T) {
	m, handed, taskFile := pagerView(t)
	out := filepath.Join(t.TempDir(), "shown")
	t.Setenv("PAGER", "cat > '"+out+"'")
	press(m, "s")
	if len(*handed) != 1 {
		t.Fatalf("s handed the terminal over %d times, want once", len(*handed))
	}
	pager := (*handed)[0].pager
	if want := []string{"sh", "-c", "cat > '" + out + "'"}; !slices.Equal(pager.Args, want) {
		t.Errorf("s runs %q, want %q", pager.Args, want)
	}
	// Left unset, they're the terminal: some pagers (more, vim -) read the
	// user's keys from stderr.
	if pager.Stdout != nil || pager.Stderr != nil {
		t.Errorf("the pager's stdout is %v and its stderr %v, want both left to the terminal", pager.Stdout, pager.Stderr)
	}
	if err := pager.Run(); err != nil {
		t.Fatal(err)
	}
	want, err := shownTask(taskFile)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Errorf("the pager was given\n%s\nwant what crew show prints:\n%s", got, want)
	}
}

// Quitting the pager isn't a failure: the view says nothing of it.
func TestLiveStatusSaysNothingAfterThePagerEndsNormally(t *testing.T) {
	m, handed, _ := pagerView(t)
	press(m, "s")
	m.Update((*handed)[0].ended(nil))
	if m.said != "" {
		t.Errorf("after the user quit the pager, the view says %q, want nothing", m.said)
	}
}

func TestLiveStatusShowsATaskInLessWithoutAPager(t *testing.T) {
	m, handed, _ := pagerView(t)
	t.Setenv("PAGER", "")
	press(m, "s")
	if got := (*handed)[0].pager.Args; !slices.Equal(got, []string{"sh", "-c", "less"}) {
		t.Errorf("with PAGER empty, s runs %q, want less", got)
	}
}

// When s can't show a task, or the pager fails, a line above the bar says
// why, without pushing the cursor's line or the bar off the screen; the next
// key takes it away.
func TestLiveStatusSaysWhyItShowedNoTaskAboveTheBar(t *testing.T) {
	missing := "no-such-pager-" + strconv.Itoa(os.Getpid())
	for _, height := range []int{4, 12} {
		for _, c := range []struct {
			name, line, pager, says string
		}{
			{"on a line that isn't a task", "--status draft)", "", "s shows a task, and this line isn't one"},
			{"with a pager that doesn't exist", "010-parent", missing, "couldn't show 010-parent: " + missing + ": command not found"},
			{"with a pager that exits with an error", "010-parent", "exit 3", "couldn't show 010-parent: exit 3: exit status 3"},
		} {
			t.Run(fmt.Sprintf("%s at %d rows", c.name, height), func(t *testing.T) {
				m, handed, _ := pagerView(t)
				t.Setenv("PAGER", c.pager)
				m.Update(tea.WindowSizeMsg{Width: 80, Height: height})
				// From the top, the cursor's line is the last the body shows.
				press(m, "home")
				goTo(t, m, c.line)
				m.scroll()
				before := m.shown[m.cursor].key
				press(m, "s")
				if c.pager != "" {
					if len(*handed) != 1 {
						t.Fatalf("s handed the terminal over %d times, want once", len(*handed))
					}
					h := (*handed)[0]
					m.Update(h.ended(h.pager.Run()))
				} else if len(*handed) != 0 {
					t.Fatalf("s on %q ran %q", c.line, (*handed)[0].pager.Args)
				}
				lines := uncoloredLines(screen(m))
				if len(lines) != height || !onScreen(m) || m.shown[m.cursor].key != before {
					t.Fatalf("the view is %d lines, want %d, with %q all on it:\n%s", len(lines), height, before, strings.Join(lines, "\n"))
				}
				if said := lines[height-2]; !strings.Contains(said, c.says) {
					t.Errorf("above the bar, the view says %q, want %q in it", said, c.says)
				}
				if bar := lines[height-1]; !strings.HasPrefix(bar, "updated") {
					t.Errorf("the last line is %q, want the bar", bar)
				}
				press(m, "x")
				if m.said != "" || !onScreen(m) {
					t.Errorf("after another key, the view still says %q", m.said)
				}
			})
		}
	}
}

// What the view says leaves the screen where the wheel put it when that took
// the cursor's line off the screen.
func TestLiveStatusSaysWithoutMovingTheScreenTheWheelMoved(t *testing.T) {
	m := mouseOn(t, tea.WindowSizeMsg{Width: 80, Height: 12})
	wheeled(m, tea.MouseWheelDown, 10)
	if onScreen(m) {
		t.Fatal("ten turns of the wheel left the cursor's line on the screen")
	}
	top := m.top
	m.say("something happened")
	if m.top != top || onScreen(m) {
		t.Errorf("saying something moved the screen from line %d to %d", top, m.top)
	}
}

// What the view says of an action, however long, leaves the cursor's line and
// the bar on the screen, and at 4 rows its first line still shows; on a taller
// screen it shows as much as there's room for above the bar.
func TestLiveStatusSaysWhatAnActionDidAboveTheBar(t *testing.T) {
	long := errors.New("GraphQL: Could not resolve to a PullRequest with the number of 9. (repository.pullRequest)\n" +
		strings.Repeat("and a great deal more that it had to say about it ", 20))
	for _, height := range []int{4, 12} {
		m := liveOn(readReport(statusLedger(t), "p"))
		m.Update(tea.WindowSizeMsg{Width: 80, Height: height})
		goTo(t, m, "013-risky")
		m.Update(pagerEnded{"013-risky", "less", long})
		lines := uncoloredLines(screen(m))
		cursorShows := slices.ContainsFunc(body(m), func(l string) bool {
			return strings.Contains(l, "\x1b[7m") && strings.Contains(l, "013-risky")
		})
		if len(lines) != height || !cursorShows {
			t.Fatalf("at %d rows, the view is %d lines, want them with the cursor on 013-risky:\n%s", height, len(lines), strings.Join(lines, "\n"))
		}
		said := m.saying()
		if want := height - len(m.headings) - 2; len(said) != want {
			t.Errorf("at %d rows, the view says %d lines, want %d", height, len(said), want)
		}
		if first := lines[height-1-len(said)]; !strings.HasPrefix(first, "couldn't show 013-risky: less: GraphQL") {
			t.Errorf("at %d rows, the first line of what the view says is %q", height, first)
		}
		if last := said[len(said)-1]; !strings.HasSuffix(last, "…") {
			t.Errorf("at %d rows, the last line of what the view says is %q, want … for what it leaves out", height, last)
		}
		if bar := lines[height-1]; !strings.HasPrefix(bar, "updated") {
			t.Errorf("at %d rows, the last line is %q, want the bar", height, bar)
		}
	}
}

// actionsLedger is fullStatusLedger with a task that has a PR in each place a
// task's line can be: straight under a project (013-risky), in a goal's group
// (001-in-flight), under a group's "… (2 more)" (007-next), stacked under
// another (011-child), stacked in a folded draft stack (017-on-draft), and in
// another project (q's 002-pr). It has a project with no tasks, s, too. GitHub
// is up, with every PR open.
func actionsLedger(t *testing.T) *Crew {
	t.Helper()
	c := fullStatusLedger(t)
	goal := []string{"goal: 001-launch", "base: main"}
	reportTask(t, c, "p", "001-in-flight", false, slices.Concat(goal, []string{"status: working", "worker_job: w1", "pr: https://github.com/o/r/pull/31"})...)
	reportTask(t, c, "p", "007-next", false, slices.Concat(goal, []string{"status: ready", "pr: https://github.com/o/r/pull/37"})...)
	reportTask(t, c, "p", "011-child", true, "status: draft", "base: agent/parent", "branch: agent/child", "pr: https://github.com/o/r/pull/41")
	reportTask(t, c, "p", "016-draft", false, "status: draft", "base: main", "branch: agent/draft")
	reportTask(t, c, "p", "017-on-draft", false, "status: draft", "base: agent/draft", "branch: agent/on-draft", "pr: https://github.com/o/r/pull/47")
	writeFile(t, c, "", "projects", "s", "project.env")
	openPRs(c)
	return c
}

// actionsView is the live view of actionsLedger's p, with every other project
// folded and every line opened, opening PRs as o does at a desk: through gh.
func actionsView(t *testing.T) (*liveStatus, *Crew) {
	t.Helper()
	atDesk(t)
	c := actionsLedger(t)
	m := liveOn(liveReport(c, "p"))
	m.feed.openPR = c.openPR
	openAll(m)
	return m, c
}

// On a task's line in each place one can be, o opens the task's PR in the
// browser and says which it opened.
func TestLiveStatusOpensTheCursorsTaskPR(t *testing.T) {
	m, c := actionsView(t)
	for _, place := range []struct{ task, under string }{
		{"013-risky", "p"},
		{"001-in-flight", "in flight"},
		{"007-next", "… (2 more)"},
		{"011-child", "010-parent"},
		{"017-on-draft", "016-draft"},
		{"002-pr", "q: "},
	} {
		goTo(t, m, place.task)
		if under := m.shown[m.above(m.cursor)].head; !strings.Contains(under, place.under) {
			t.Fatalf("%s is under %q, want it under %q", place.task, under, place.under)
		}
		task := *m.shown[m.cursor].task
		settle(m, press(m, "o"))
		if opened := fakesOf(c).gh.Opened; !slices.Equal(opened, []string{task.PR()}) {
			t.Errorf("o on %s opened %v, want its PR, %s", place.task, opened, task.PR())
		}
		if want := "opened " + place.task + "'s PR in your browser: " + task.PR(); m.said != want {
			t.Errorf("after opening %s's PR, the view says %q, want %q", place.task, m.said, want)
		}
		fakesOf(c).gh.Opened = nil
	}
}

// When gh can't open the PR, the view says why in gh's own words.
func TestLiveStatusSaysWhyGhCouldntOpenThePR(t *testing.T) {
	m, c := actionsView(t)
	fakesOf(c).gh.Down = true
	goTo(t, m, "013-risky")
	settle(m, press(m, "o"))
	if want := "couldn't open 013-risky's PR: error connecting to api.github.com"; m.said != want {
		t.Errorf("when gh fails, the view says %q, want %q", m.said, want)
	}
}

// gh pr view --web is stopped alone, so the browser it may start lives on.
// Stopped at its limit, gh may have opened the PR all the same, so the view
// doesn't say it couldn't.
func TestLiveStatusLeavesTheBrowserToAGhThatNeverAnswers(t *testing.T) {
	m, c := actionsView(t)
	shorten(t, &browseLimit, 50*time.Millisecond)
	fakesOf(c).hang("gh", "pr", "view")
	goTo(t, m, "013-risky")
	pr := m.shown[m.cursor].task.PR()
	settle(m, press(m, "o"))
	t.Logf("the view says: %s", m.said)
	if want := "gh timed out after 50ms opening 013-risky's PR, which your browser may show: " + pr; m.said != want {
		t.Errorf("when gh never answers, the view says %q, want %q", m.said, want)
	}
	fakesOf(c).leftWhatTheyStarted(t)
}

// runOffScreen keeps what a program writes off the terminal, and doesn't wait
// for a process it leaves behind holding its output, as a browser gh starts
// may. When the program fails, what it wrote on stderr is the error, whole.
func TestRunOffScreenKeepsAProgramOffTheScreen(t *testing.T) {
	said := watchTerminal(t)
	start := time.Now()
	err := runOffScreen(tools{}, exec.Command("sh", "-c", "echo Opening the PR; echo in your browser >&2; sleep 5 &"), limit{after: time.Minute})
	took := time.Since(start)
	if out := said(); out != "" {
		t.Errorf("the program wrote over the view:\n%s", out)
	}
	if err != nil {
		t.Errorf("a program that succeeded gave %v", err)
	}
	if took > 3*time.Second {
		t.Errorf("runOffScreen waited %v for what the program left behind", took)
	}

	err = runOffScreen(tools{}, exec.Command("sh", "-c", "echo Opening the PR; echo no pull requests found >&2; echo for that URL >&2; exit 1"), limit{after: time.Minute})
	if want := "no pull requests found\nfor that URL"; err == nil || err.Error() != want {
		t.Errorf("a program that failed gave %v, want %q", err, want)
	}
	err = runOffScreen(tools{}, exec.Command("sh", "-c", "exit 3"), limit{after: time.Minute})
	if want := "exit status 3"; err == nil || err.Error() != want {
		t.Errorf("a program that failed silently gave %v, want %q", err, want)
	}
}
