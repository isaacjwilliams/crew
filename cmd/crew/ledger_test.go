package main

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// The expected outputs below are what the bash crew's fm_set, section_body,
// append_to_section and insert_before_heading produced for the same input.

const sampleTask = "---\nid: 1\ntitle: \"A\"\nstatus: draft\npr:\n---\n# A\n\n## Goal\nx\n\n## Log\n- one\n"

func docWith(t *testing.T, content string) Doc {
	t.Helper()
	p := filepath.Join(t.TempDir(), "001-a.md")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return Doc{Path: p}
}

func contents(t *testing.T, d Doc) string {
	t.Helper()
	b, err := os.ReadFile(d.Path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFrontMatterQuoting(t *testing.T) {
	for _, c := range []struct{ value, line, get string }{
		{"plain", "status: plain", "plain"},
		{"has: colon", `status: "has: colon"`, "has: colon"},
		{"has #hash", `status: "has #hash"`, "has #hash"},
		{`"starts quoted`, `status: "\"starts quoted"`, `"starts quoted`},
		{`mid "quote" here`, `status: "mid \"quote\" here"`, `mid "quote" here`},
		{"two\nlines", "status: two lines", "two lines"},
		{"", "status: ", ""},
		{"a#b", "status: a#b", "a#b"},
		{"colon:nospace", "status: colon:nospace", "colon:nospace"},
	} {
		d := docWith(t, sampleTask)
		if err := d.Set("status", c.value); err != nil {
			t.Fatal(err)
		}
		if line := strings.Split(contents(t, d), "\n")[3]; line != c.line {
			t.Errorf("Set(%q) wrote %q, want %q", c.value, line, c.line)
		}
		if got := d.Get("status"); got != c.get {
			t.Errorf("Get after Set(%q) = %q, want %q", c.value, got, c.get)
		}
	}
}

func TestFrontMatterKeys(t *testing.T) {
	d := docWith(t, sampleTask)
	d.Set("newkey", "val")
	if want := "---\nid: 1\ntitle: \"A\"\nstatus: draft\npr:\nnewkey: val\n---\n# A\n\n## Goal\nx\n\n## Log\n- one\n"; contents(t, d) != want {
		t.Errorf("a new key:\n%s", contents(t, d))
	}
	if _, ok := d.Lookup("missing"); ok {
		t.Error("Lookup found a missing key")
	}
	if v, ok := d.Lookup("pr"); !ok || v != "" {
		t.Errorf("an empty key: %q, %v", v, ok)
	}
	if d.Get("title") != "A" {
		t.Errorf("a quoted value: %q", d.Get("title"))
	}

	dup := docWith(t, "---\nid: 1\npr: x\npr: y\n---\nbody\n")
	if dup.Get("pr") != "x" {
		t.Errorf("a duplicated key reads as %q, want the first, x", dup.Get("pr"))
	}
	dup.Set("pr", "z")
	if contents(t, dup) != "---\nid: 1\npr: z\n---\nbody\n" {
		t.Errorf("a duplicated key:\n%s", contents(t, dup))
	}
	plain := docWith(t, "no front matter\nstatus: x\n")
	plain.Set("status", "y")
	if contents(t, plain) != "no front matter\nstatus: x\n" || plain.Get("status") != "" {
		t.Errorf("a file without front matter:\n%s", contents(t, plain))
	}
	// A key is matched with its colon: pr isn't pr_state.
	ps := docWith(t, "---\npr_state: open\n---\n")
	if ps.Get("pr") != "" {
		t.Error("pr matched pr_state")
	}
}

const sampleSections = "---\nid: 1\n---\n## Open questions\n<!-- comment\n still -->\n- [ ] q1 <!-- inline --> tail\n\n  \n- [x] done\n## Decisions\n"

// Drop takes keys out of the front matter alone. It doesn't write a file that has
// none of them.
func TestDrop(t *testing.T) {
	d := docWith(t, "---\nid: 1\nold: a\nolder: b\nkept: c\n---\n# Title\nold: text\n")
	if err := d.Drop("old", "older", "never"); err != nil {
		t.Fatal(err)
	}
	const want = "---\nid: 1\nkept: c\n---\n# Title\nold: text\n"
	if got := contents(t, d); got != want {
		t.Errorf("the file is\n%s\nwant\n%s", got, want)
	}
	rename = func(string, string) error { return errors.New("written") }
	defer func() { rename = os.Rename }()
	if err := d.Drop("old"); err != nil {
		t.Errorf("Drop wrote a file with nothing to drop: %v", err)
	}
}

func TestSections(t *testing.T) {
	d := docWith(t, sampleSections)
	if got := d.Section("## Open questions"); got != "- [ ] q1  tail\n- [x] done" {
		t.Errorf("Section = %q", got)
	}
	if d.Section("## Decisions") != "" || d.Section("## Missing") != "" {
		t.Error("an empty or missing section has text")
	}

	last := docWith(t, sampleSections)
	last.AppendToSection("## Decisions", "line1\nline2\n")
	if want := sampleSections + "\nline1\nline2\n\n"; contents(t, last) != want {
		t.Errorf("append to the last section:\n%s", contents(t, last))
	}
	mid := docWith(t, sampleSections)
	mid.AppendToSection("## Open questions", "line1\nline2\n")
	if want := strings.Replace(sampleSections, "## Decisions", "line1\nline2\n\n## Decisions", 1); contents(t, mid) != want {
		t.Errorf("append to a section in the middle:\n%s", contents(t, mid))
	}
	missing := docWith(t, sampleTask)
	missing.AppendToSection("## Decisions", "line1\nline2\n")
	if want := strings.Replace(sampleTask, "## Log", "## Decisions\n\nline1\nline2\n\n## Log", 1); contents(t, missing) != want {
		t.Errorf("append to a missing section:\n%s", contents(t, missing))
	}

	ins := docWith(t, sampleTask)
	ins.InsertBefore("## Log", "line1\nline2\n")
	if want := strings.Replace(sampleTask, "## Log", "line1\nline2\n\n## Log", 1); contents(t, ins) != want {
		t.Errorf("insert before a heading:\n%s", contents(t, ins))
	}
	nohead := docWith(t, "no newline")
	nohead.InsertBefore("## Log", "line1\nline2\n")
	if contents(t, nohead) != "no newline\nline1\nline2\n" {
		t.Errorf("insert without the heading:\n%q", contents(t, nohead))
	}

	rep := docWith(t, "# T\n\n## Context\nold\nmore\n\n## Plan\np\n")
	rep.ReplaceSection("## Context", "new\n")
	if contents(t, rep) != "# T\n\n## Context\nnew\n\n## Plan\np\n" {
		t.Errorf("replace a section:\n%s", contents(t, rep))
	}
}

func TestLog(t *testing.T) {
	d := docWith(t, "---\nid: 1\n---\n## Log")
	d.Log("did a thing")
	if !regexp.MustCompile(`\n## Log\n- \d{4}-\d\d-\d\d \d\d:\d\d — did a thing\n$`).MatchString(contents(t, d)) {
		t.Errorf("Log:\n%q", contents(t, d))
	}
}

func TestLogEntries(t *testing.T) {
	d := docWith(t, "---\nid: 1\n---\n## Log\n<!-- - 2026-11-01 08:00 — a comment -->\n"+
		"- 2026-11-01 09:00 — created\n- 2026-11-01 09:05 — a message\n  that goes on\n- not dated — skipped\n"+
		"- 2026-11-02 10:30 — status → pr-open\n- 2026-11-02 10:31 — status → nonsense\n")
	var got []string
	for _, e := range d.LogEntries() {
		got = append(got, e.at.Format(logTime)+" "+e.msg)
	}
	want := []string{"2026-11-01 09:00 created", "2026-11-01 09:05 a message", "2026-11-02 10:30 status → pr-open", "2026-11-02 10:31 status → nonsense"}
	if !slices.Equal(got, want) {
		t.Errorf("LogEntries = %q\nwant %q", got, want)
	}
	// Log writes what LogEntries reads.
	d.Log("did a thing")
	if es := d.LogEntries(); es[len(es)-1].msg != "did a thing" || time.Since(es[len(es)-1].at) > 2*time.Minute {
		t.Errorf("the entry Log wrote reads back as %+v", es[len(es)-1])
	}
}

// A message that quotes a comment's opener doesn't hide the lines after it,
// such as the status line that says when a task merged.
func TestLogEntriesReadPastAQuotedCommentOpener(t *testing.T) {
	d := docWith(t, "---\nid: 1\n---\n## Log\n- 2026-11-01 09:00 — a '<!--' in grep's output hid entry 4\n"+
		"- 2026-11-01 10:00 — status → merged\n")
	var got []string
	for _, e := range d.LogEntries() {
		got = append(got, e.msg)
	}
	if want := []string{"a '<!--' in grep's output hid entry 4", "status → merged"}; !slices.Equal(got, want) {
		t.Errorf("LogEntries = %q\nwant %q", got, want)
	}
}
