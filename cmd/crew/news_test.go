package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A session's since keeps the time zone it was written in. Once the clock's
// zone moves back (a daylight saving change, say), since can fall on a later
// day than the file holding the lines written after it.
func TestNewsSinceReadsTheDayBeforeSinceToo(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	os.MkdirAll(c.path("news"), 0o755)
	line := "2026-10-24T23:45:00Z\tp\t001: status → draft\n"
	if err := os.WriteFile(filepath.Join(c.path("news"), "2026-10-24.log"), []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	since, _ := time.Parse(time.RFC3339Nano, "2026-10-25T00:30:00+01:00") // 23:30 UTC on the 24th
	items := c.newsSince(since)
	if len(items) != 1 || items[0].text != "001: status → draft" {
		t.Fatalf("newsSince(%s) = %v, want the line written at 23:45 UTC", since, items)
	}
}

// A line is timed once its writer holds the news lock, so a lead's session that
// read the news meanwhile, and moved its since past then, still hears it.
func TestRecordNewsTimesALineOnceItHoldsTheLock(t *testing.T) {
	t.Parallel()
	c := &Crew{Home: t.TempDir()}
	lock, err := c.lockNews()
	if err != nil {
		t.Fatal(err)
	}
	written := make(chan bool)
	go func() {
		c.recordNews("p", "001: status → pr-open")
		close(written)
	}()
	time.Sleep(200 * time.Millisecond) // the writer is waiting for the lock
	since := time.Now()
	lock.Close()
	<-written
	if items := c.newsSince(since); len(items) != 1 {
		t.Fatalf("newsSince(the lock's release) = %v, want the line written after it", items)
	}
}

// A tick scoped to one project held back nothing for the others, so what the
// last tick held back for them stays held back, and no lead is told it again.
func TestScopedTickKeepsWhatOtherProjectsHeldBack(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	full := &tickNews{c: c}
	full.heldBack("a", "001: round 1 waits")
	full.heldBack("b", "002: round 2 waits")
	full.save()
	leadForB, leadForAll := "lead-b", "lead-all"
	c.leadNews(leadForB, "b", "", false, 10000)
	c.leadNews(leadForAll, "", "", false, 10000)

	scoped := &tickNews{c: c, scope: "a"}
	scoped.heldBack("a", "001: round 3 waits")
	scoped.save()

	var got []string
	for _, h := range c.heldBack() {
		got = append(got, h.project+" "+h.text)
	}
	want := []string{"a 001: round 3 waits", "b 002: round 2 waits"}
	if !slices.Equal(got, want) {
		t.Errorf("held back after a tick scoped to a = %q, want %q", got, want)
	}
	if msg := c.leadNews(leadForB, "b", "", false, 10000); msg != "" {
		t.Errorf("a lead for b was told %q because of a's tick", msg)
	}
	msg := c.leadNews(leadForAll, "", "", false, 10000)
	if strings.Contains(msg, "002") {
		t.Errorf("a lead for every project was told about b again: %q", msg)
	}
	if !strings.Contains(msg, "001: round 3 waits") {
		t.Errorf("a lead for every project wasn't told what a's tick held back: %q", msg)
	}
}

// A continued lead's process has loaded today's instructions, but its
// conversation still runs on those it started with.
func TestSessionNewsKeepsTheInstructionsTheSessionStartedWith(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	c.leadNews("s1", "p", "first", true, 10000)
	c.leadNews("s1", "p", "today's", true, 10000)
	c.leadNews("s1", "p", "today's", false, 10000)
	if s, ok := c.readSessionNews("s1"); !ok || s.instructions != "first" {
		t.Errorf("the record holds the instructions %q (%v), want %q", s.instructions, ok, "first")
	}
}

// Crew's older records hold only the time on their first line. One still says
// what the session has heard.
func TestSessionNewsReadsARecordWithoutInstructions(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	writeFile(t, c, "2026-12-01T10:00:00Z\np\t001: round 1 waits\n", "news/sessions/s1")
	s, ok := c.readSessionNews("s1")
	if want := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC); !ok || !s.since.Equal(want) || s.instructions != "" || !s.told["p\t001: round 1 waits"] {
		t.Errorf("the record reads as %+v (%v), want since %s, no instructions and the held-back line", s, ok, want)
	}
}

// A compaction can come between a prompt and the news after it, so it changes
// only which instructions the session runs on.
func TestTookUpInstructionsKeepsWhatTheSessionHasHeard(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	tick := &tickNews{c: c}
	tick.heldBack("p", "001: round 1 waits")
	tick.save()
	c.leadNews("s1", "p", "first", true, 10000)
	c.recordNews("p", "002: status → pr-open")

	c.tookUpInstructions("s1", "today's")

	if s, _ := c.readSessionNews("s1"); s.instructions != "today's" {
		t.Errorf("the record holds the instructions %q, want %q", s.instructions, "today's")
	}
	msg := c.leadNews("s1", "p", "today's", false, 10000)
	if !strings.Contains(msg, "002: status → pr-open") || strings.Contains(msg, "001: round 1 waits") {
		t.Errorf("the next prompt hears %q, want the status, and not the held-back line it had heard", msg)
	}
}
