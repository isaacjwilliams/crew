package main

// News: what crew did, for a lead to hear with the user's next message, without
// running crew tick or being asked. It lives in the home's news/, which is this
// machine's own, like logs/:
//
//	news/<day>.log      a line for each thing crew tick did, for each status a
//	                    worker or goal lead set, and for each round of the
//	                    user's review written past MAX_REVIEW_ROUNDS,
//	                    and for each move of a task's driver that's news
//	                    (driver_news.go)
//	news/held-back      what the last tick held back, and why
//	news/sessions/<id>  what a lead's session has been told
//	news/owed/<id>      the news of a move a task's driver is putting on
//	                    record, until it's told (oweNews)
//	news/held-up/<p>    what keeps project p's work from origin or GitHub, as
//	                    the last tick found it (holdUp), as JSON
//
// Each other file has a line per item, its fields separated by tabs: the day files
// start with the time, then the project, then the text; the others start with
// the project. A session's file has on its first line the time it last read the
// news and the fingerprint of the instructions it runs on. An owed
// file is named for the move's record, and its one line has the task between the
// project and the text.
//
// The lead's hooks (crew lead --hook) tell each session what's new since its
// previous prompt: the lines written since, and what's held back that it hasn't
// been told yet.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// newsKept is how long news stays: crew tick removes the day files older than
// that, and the files of sessions that haven't been prompted since.
const newsKept = 30 * 24 * time.Hour

const newsDay = "2006-01-02"

// newsItem is one line of news. Its text starts with the task or goal it's
// about, and project is "" when it's about every project.
type newsItem struct {
	at      time.Time
	project string
	text    string
}

// lockNews holds back other writers and readers of the day files until the lock
// is closed. A line is timed and written under it, and a session reads and moves
// its since under it, so no line can turn up behind a since that's passed it.
func (c *Crew) lockNews() (*os.File, error) {
	return flock(c.path(".crew-news.lock"), 10*time.Second, time.Sleep)
}

// recordNews adds a line to today's news, and says whether it did. News is never
// worth failing a command for, so a line that can't be written is only warned of.
func (c *Crew) recordNews(project, text string) (recorded bool) {
	err := c.addNews(project, text)
	if err != nil {
		c.warn("couldn't record news: %v", err)
	}
	return err == nil
}

// addNews is recordNews for a caller that does something about a line it
// couldn't write.
func (c *Crew) addNews(project, text string) error {
	lock, err := c.lockNews()
	if err != nil {
		return err
	}
	defer lock.Close()
	now := time.Now()
	f, err := openLog(c.path("news", now.Format(newsDay)+".log"))
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "%s\t%s\t%s\n", now.Format(time.RFC3339Nano), project, oneLine(text))
	return err
}

// oweNews keeps text, the news of a move of t, before record puts the move on
// record. Once the move is recorded, or couldn't be, tellOwedNews settles it. A
// driver stopped between the two leaves it for crew tick (tellAllOwedNews), so
// the news of a move on record isn't lost. Call it with the ledger lock held
// until the news is settled, so no tick takes the move for one never made.
func (c *Crew) oweNews(t Task, record, text string) {
	line := taskProjectDir(t) + "\t" + t.ID() + "\t" + oneLine(text) + "\n"
	if err := replaceNewsFile(c.path("news", "owed", record), line); err != nil {
		warn("couldn't keep the news of %s: %v", t.ID(), err)
	}
}

// tellOwedNews tells the news kept for record if the record is on its task, and
// drops it if not: that move was never made. While crew can't read the task's
// records, or write the news, it keeps it for the next tick. Stopped before it
// removes the file, it tells the news a second time. Call it with the ledger
// lock held.
func (c *Crew) tellOwedNews(record string) {
	path := c.path("news", "owed", record)
	b, err := os.ReadFile(path)
	if err != nil {
		return // oweNews said it couldn't keep it
	}
	project, rest, _ := strings.Cut(strings.TrimSpace(string(b)), "\t")
	id, text, _ := strings.Cut(rest, "\t")
	// The path of the task oweNews was given: project is its project's directory.
	records, err := Doc{Path: c.path("projects", project, "tasks", id+".md")}.Records()
	if err != nil {
		warn("the news of %s waits: %v", id, err)
		return
	}
	if slices.ContainsFunc(records, func(r Record) bool { return r.ID == record }) {
		if err := c.addNews(project, text); err != nil {
			warn("the news of %s waits: %v", id, err)
			return
		}
	}
	os.Remove(path)
}

// tellAllOwedNews settles the news that drivers stopped on their way left.
func (c *Crew) tellAllOwedNews() {
	owed, _ := filepath.Glob(c.path("news", "owed", "*"))
	if len(owed) == 0 {
		return
	}
	defer c.unlock()
	if err := c.lock(); err != nil {
		warn("the news drivers left waits: %v", err)
		return
	}
	for _, path := range owed {
		c.tellOwedNews(filepath.Base(path))
	}
}

// newsSince is the news written after since, oldest first.
func (c *Crew) newsSince(since time.Time) []newsItem {
	var items []newsItem
	// A day file is named for the local day its lines were written on. The day
	// before since's is read too, in case the clock's time zone has moved since.
	first := since.AddDate(0, 0, -1).Format(newsDay)
	files, _ := filepath.Glob(c.path("news", "*.log"))
	for _, f := range files {
		if strings.TrimSuffix(filepath.Base(f), ".log") < first {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, line := range splitLines(string(b)) {
			at, rest, _ := strings.Cut(line, "\t")
			project, text, _ := strings.Cut(rest, "\t")
			if t, err := time.Parse(time.RFC3339Nano, at); err == nil && t.After(since) {
				items = append(items, newsItem{t, project, text})
			}
		}
	}
	return items
}

// tickNews is what one crew tick did and held back. It prints each line, as
// tick always has, and keeps it for the leads: what it did at once, what it
// held back when the tick is over (save). A tick scoped to one project ("" is
// every project) held back nothing for the others, so save leaves what they
// held back as it was.
type tickNews struct {
	c     *Crew
	scope string
	held  []newsItem
}

// did tells of what the tick did, and says whether the leads will hear of it.
func (n *tickNews) did(project, format string, a ...any) (recorded bool) {
	line := fmt.Sprintf(format, a...)
	fmt.Println(line)
	return n.c.recordNews(project, line)
}

func (n *tickNews) heldBack(project, format string, a ...any) {
	line := fmt.Sprintf(format, a...)
	fmt.Println(line)
	n.held = append(n.held, newsItem{project: project, text: line})
}

// save replaces news/held-back with what this tick held back, and what the last
// tick held back for projects outside the tick's scope.
func (n *tickNews) save() {
	held := append(slices.Clone(n.held), n.keptHeldBack()...)
	var b strings.Builder
	for _, h := range held {
		fmt.Fprintf(&b, "%s\t%s\n", h.project, h.text)
	}
	if err := replaceNewsFile(n.c.path("news", "held-back"), b.String()); err != nil {
		warn("couldn't record what this tick held back: %v", err)
	}
}

// keptHeldBack is what the last tick held back for the projects outside this
// tick's scope: none for a tick of every project.
func (n *tickNews) keptHeldBack() []newsItem {
	var kept []newsItem
	if n.scope == "" {
		return kept
	}
	for _, h := range n.c.heldBack() {
		if h.project != n.scope {
			kept = append(kept, h)
		}
	}
	return kept
}

// replaceNewsFile writes a news file in one step, so a hook reading it
// meanwhile reads the old one or the new one, never half of one.
func replaceNewsFile(path, text string) error {
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		err = os.WriteFile(path+".new", []byte(text), 0o644)
	}
	if err == nil {
		err = os.Rename(path+".new", path)
	}
	return err
}

// pruneNews removes the day files older than newsKept, the files of the
// sessions that haven't been prompted since, and news owed since before then.
func (c *Crew) pruneNews() {
	old := time.Now().Add(-newsKept)
	days, _ := filepath.Glob(c.path("news", "*.log"))
	for _, d := range days {
		if strings.TrimSuffix(filepath.Base(d), ".log") < old.Format(newsDay) {
			os.Remove(d)
		}
	}
	sessions, _ := filepath.Glob(c.path("news", "sessions", "*"))
	owed, _ := filepath.Glob(c.path("news", "owed", "*"))
	for _, f := range append(sessions, owed...) {
		if fi, err := os.Stat(f); err == nil && fi.ModTime().Before(old) {
			os.Remove(f)
		}
	}
}

// heldBack is what the last tick held back.
func (c *Crew) heldBack() []newsItem {
	var items []newsItem
	b, _ := os.ReadFile(c.path("news", "held-back"))
	for _, line := range splitLines(string(b)) {
		if project, text, ok := strings.Cut(line, "\t"); ok {
			items = append(items, newsItem{project: project, text: text})
		}
	}
	return items
}

// sessionNews is what a lead's session has been told: the time it last read
// the news, and the held-back lines it has been told, which it
// isn't told again while they're held back for the same reason. It also keeps
// the fingerprint of the instructions the conversation runs on: those it started
// with until it's compacted, even when the user continues it (lead -c). It's
// empty when crew can't tell which they are, which counts as changed. The
// record's file has the time and the fingerprint on its first line, then one
// held-back line per line.
type sessionNews struct {
	path         string
	since        time.Time
	instructions string
	told         map[string]bool // project, a tab, then the line
}

// readSessionNews is the session's record, and whether it has one yet.
func (c *Crew) readSessionNews(id string) (s sessionNews, ok bool) {
	s = sessionNews{path: c.path("news", "sessions", id), told: map[string]bool{}}
	b, _ := os.ReadFile(s.path)
	lines := splitLines(string(b))
	if len(lines) == 0 {
		return s, false
	}
	since, instructions, _ := strings.Cut(lines[0], "\t")
	s.instructions = instructions
	var err error
	if s.since, err = time.Parse(time.RFC3339Nano, since); err != nil {
		return s, false
	}
	for _, l := range lines[1:] {
		s.told[l] = true
	}
	return s, true
}

func (s sessionNews) save() {
	b := s.since.Format(time.RFC3339Nano) + "\t" + s.instructions + "\n"
	for l := range s.told {
		b += l + "\n"
	}
	replaceNewsFile(s.path, b)
}

// tookUpInstructions records that a compaction moved the session onto loaded,
// the fingerprint of the instructions its process gives it.
func (c *Crew) tookUpInstructions(id, loaded string) {
	lock, err := c.lockNews()
	if err != nil {
		return // at worst, the session is told of a change it already has
	}
	defer lock.Close()
	if s, ok := c.readSessionNews(id); ok {
		s.instructions = loaded
		s.save()
	}
}

// leadNews is what a lead's session is told with a prompt: the news since its
// previous prompt, and what's held back that it hasn't been told, for the
// projects in scope ("" for every project). A session's first prompt, or its
// start (starting), only begins its record, with the fingerprint of the
// instructions it loaded: it hears nothing from before. What
// doesn't fit in room characters is left out, oldest first, and the message
// says how much and where to read it.
func (c *Crew) leadNews(id, scope, loaded string, starting bool, room int) string {
	if id == "" || id != filepath.Base(id) || strings.HasPrefix(id, ".") {
		return "" // not a session ID that could name its record
	}
	lock, err := c.lockNews()
	if err != nil {
		return "" // the record stays as it was, so this is heard with the next prompt
	}
	defer lock.Close()
	now := time.Now() // no line timed before now is written once the lock is let go
	s, ok := c.readSessionNews(id)
	if starting && ok {
		return ""
	}
	inScope := func(i newsItem) bool { return scope == "" || i.project == "" || i.project == scope }
	held := map[string]bool{}
	var newlyHeld []newsItem
	for _, h := range c.heldBack() {
		if key := h.project + "\t" + h.text; inScope(h) {
			held[key] = true
			if !s.told[key] {
				newlyHeld = append(newlyHeld, h)
			}
		}
	}
	if !ok {
		s.since, s.instructions, s.told = now, loaded, held
		s.save()
		return ""
	}
	var did []newsItem
	for _, i := range c.newsSince(s.since) {
		if inScope(i) {
			did = append(did, i)
		}
	}
	s.since, s.told = now, held
	s.save()
	return c.newsMessage(did, newlyHeld, scope, room)
}

// newsMessage lists what crew did, then what it's holding back. A lead for
// every project (scope "") hears each line's project first, since two projects
// can have tasks of the same name. When that's more than room characters, the
// oldest lines are left out, and a note at the top says how many and where to
// read them.
func (c *Crew) newsMessage(did, held []newsItem, scope string, room int) string {
	const didHeader, heldHeader = "What crew did since the user's previous message:\n", "What crew tick is holding back, and why:\n"
	text := func(i newsItem) string {
		if scope == "" && i.project != "" {
			return i.project + ": " + i.text
		}
		return i.text
	}
	var lines []string
	for _, i := range did {
		lines = append(lines, "- "+i.at.Format(logTime)+" "+text(i)+"\n")
	}
	for _, h := range held {
		lines = append(lines, "- "+text(h)+"\n")
	}
	if len(lines) == 0 {
		return ""
	}
	note := func(n int) string {
		return fmt.Sprintf("%d earlier lines left out: this machine's news is in %s, a file a day, and what crew tick holds back is in %s.\n",
			n, c.path("news"), c.path("news", "held-back"))
	}
	// Leave out lines from the front until the rest, the headers and the note
	// fit. lines has did's lines first, so left cuts into did before held.
	size, left := len(didHeader)+len(heldHeader), 0
	for _, l := range lines {
		size += utf8.RuneCountInString(l)
	}
	if size > room {
		size += utf8.RuneCountInString(note(len(lines)))
		for size > room && left < len(lines) {
			size -= utf8.RuneCountInString(lines[left])
			left++
		}
	}
	var b strings.Builder
	if left > 0 {
		b.WriteString(note(left))
	}
	if left < len(did) {
		b.WriteString(didHeader + strings.Join(lines[left:len(did)], ""))
	}
	if rest := lines[max(left, len(did)):]; len(rest) > 0 {
		b.WriteString(heldHeader + strings.Join(rest, ""))
	}
	return b.String()
}
