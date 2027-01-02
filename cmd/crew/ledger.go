package main

// The ledger's files: tasks, goals and proposals. Each is Markdown with flat
// `key: value` front matter between the first two `---` lines (there's no YAML
// parser), then `## ` sections, the last of which is `## Log`.
//
// A Doc reads its file afresh for every value and writes it back at once, under
// crew's ledger lock: agents edit these files too, so nothing is held in memory.
// The exception is a Doc with a snapshot, which crew status shows the ledger from
// and nothing writes through (snapshot.go).

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A Doc is a ledger file. Code that crew status may run makes one with Crew.doc, or with
// Doc.other from a Doc it has, so that it reads through the same snapshot. Elsewhere there
// is none to pass on, and Doc{Path: path} does.
type Doc struct {
	Path     string
	snapshot *ledgerSnapshot // what it reads through, if anything
}

// doc is the ledger file at path, read as c reads the ledger.
func (c *Crew) doc(path string) Doc { return Doc{Path: path, snapshot: c.snapshot} }

// other is the ledger file at path, read as d is.
func (d Doc) other(path string) Doc { return Doc{Path: path, snapshot: d.snapshot} }

// ID is the file's name without .md: 007-saved-filters, say.
func (d Doc) ID() string { return strings.TrimSuffix(filepath.Base(d.Path), ".md") }

// Get is the value of a front-matter key, or nothing.
func (d Doc) Get(key string) string {
	v, _ := d.Lookup(key)
	return v
}

// Lookup is the value of a front-matter key, and whether the key is there. A
// value in double quotes is unquoted.
func (d Doc) Lookup(key string) (string, bool) {
	v, ok := d.frontMatter()[key]
	return v, ok
}

// frontMatter is the file's front matter, or none when it can't be read.
func (d Doc) frontMatter() map[string]string {
	read := func() (map[string]string, error) {
		ls, err := d.read()
		return frontMatterIn(ls), err
	}
	if d.snapshot != nil {
		values, _ := d.snapshot.frontMatter.of(d.Path, read)
		return values
	}
	values, _ := read()
	return values
}

// lookupKey is Lookup on a file's lines.
func lookupKey(ls []string, key string) (string, bool) {
	v, ok := frontMatterIn(ls)[key]
	return v, ok
}

// frontMatterIn is the front matter in a file's lines: each key's value, the first
// when a key is there twice. It holds copies, so that keeping it doesn't keep the
// whole file's text.
func frontMatterIn(ls []string) map[string]string {
	if len(ls) == 0 || ls[0] != "---" {
		return nil
	}
	values := map[string]string{}
	for _, l := range ls[1:] {
		if l == "---" {
			break
		}
		key, v, ok := strings.Cut(l, ":")
		if _, taken := values[key]; !ok || taken {
			continue
		}
		v = strings.Trim(v, " \t")
		if len(v) >= 2 && v[0] == '"' && v[len(v)-1] == '"' {
			v = strings.ReplaceAll(v[1:len(v)-1], `\"`, `"`)
		}
		values[strings.Clone(key)] = strings.Clone(v)
	}
	return values
}

// Set writes a front-matter key, adding it before the closing --- when it's
// missing. A value goes on one line, and in double quotes when it has ": ", " #"
// or a quote in it.
func (d Doc) Set(key, value string) error {
	ls, err := d.read()
	if err != nil {
		return err
	}
	return d.writeLines(setKey(ls, key, value))
}

// Drop removes front-matter keys, in one write. A file with none of them is left
// as it is.
func (d Doc) Drop(keys ...string) error {
	ls, err := d.read()
	if err != nil || len(ls) == 0 || ls[0] != "---" {
		return err
	}
	end := 1 + slices.Index(ls[1:], "---")
	if end == 0 {
		return nil
	}
	kept := slices.DeleteFunc(slices.Clone(ls[:end]), func(l string) bool {
		key, _, _ := strings.Cut(l, ":")
		return slices.Contains(keys, key)
	})
	if len(kept) == end {
		return nil
	}
	return d.writeLines(append(kept, ls[end:]...))
}

// setKey is Set on a file's lines.
func setKey(ls []string, key, value string) []string {
	value = strings.ReplaceAll(value, "\n", " ")
	if strings.Contains(value, ": ") || strings.Contains(value, " #") || strings.Contains(value, `"`) {
		value = `"` + strings.ReplaceAll(value, `"`, `\"`) + `"`
	}
	line := key + ": " + value
	var out []string
	inFM, done := false, false
	for i, l := range ls {
		switch {
		case i == 0 && l == "---":
			inFM = true
		case inFM && l == "---":
			if !done {
				out = append(out, line)
			}
			inFM = false
		case inFM && strings.HasPrefix(l, key+":"):
			if !done {
				out = append(out, line)
				done = true
			}
			continue
		}
		out = append(out, l)
	}
	return out
}

// Touch sets updated: to now.
func (d Doc) Touch() error { return d.Set("updated", now()) }

// logTime is how the ledger gives a time, to the minute: in a Log line, and
// in the heading of a review round or an automated review.
const logTime = "2006-01-02 15:04"

// Log appends a dated line to the end of the file, which is the Log section's.
func (d Doc) Log(msg string) error { return d.appendRaw(logLine(msg) + "\n") }

// logLine is msg as a line of the Log, dated now.
func logLine(msg string) string { return "- " + time.Now().Format(logTime) + " — " + msg }

// A line of a file's Log: when it was written, and its message.
type logEntry struct {
	at  time.Time
	msg string
}

// LogEntries is the file's Log, oldest first: the lines Log wrote, read back.
// A line that isn't one, such as one that continues a message, is skipped. It
// reads the lines as written, not the Log's Section: a message may quote a
// comment's "<!--", which would hide every line after it.
func (d Doc) LogEntries() []logEntry { return logEntries(d.lines()) }

// logEntries reads the Log of a file whose lines are ls.
func logEntries(ls []string) []logEntry {
	var entries []logEntry
	for _, l := range sectionLines(ls, "## Log") {
		item, ok := strings.CutPrefix(l, "- ")
		if !ok {
			continue
		}
		stamp, msg, ok := strings.Cut(item, " — ")
		if at, err := time.ParseInLocation(logTime, stamp, time.Local); ok && err == nil {
			entries = append(entries, logEntry{at: at, msg: msg})
		}
	}
	return entries
}

// asLogged is the time t as a Log line written then reads: the clock time
// where t was taken, to the minute. A record keeps its time zone, but a Log
// line has none, so crew reads it in this machine's.
func asLogged(t time.Time) time.Time {
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), 0, 0, time.Local)
}

// Section is a section's text, without HTML comments and blank lines.
func (d Doc) Section(heading string) string { return section(d.lines(), heading) }

// sectionLines is the section of lines under heading, as written.
func sectionLines(lines []string, heading string) []string {
	var out []string
	on := false
	for _, l := range lines {
		if !on {
			on = l == heading
			continue
		}
		if l == heading {
			continue
		}
		if strings.HasPrefix(l, "## ") {
			break
		}
		out = append(out, l)
	}
	return out
}

// section is the text of the section of lines under heading, without HTML
// comments and blank lines.
func section(lines []string, heading string) string {
	var out []string
	for _, l := range uncommented(sectionLines(lines, heading)) {
		if strings.Trim(l, " \t") != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// uncommented is each of lines without the HTML comments in it, which may run
// across lines.
func uncommented(lines []string) []string {
	var out []string
	inComment := false
	for _, l := range lines {
		var b strings.Builder
		for l != "" {
			if inComment {
				i := strings.Index(l, "-->")
				if i < 0 {
					l = ""
					break
				}
				l, inComment = l[i+3:], false
			} else {
				i := strings.Index(l, "<!--")
				if i < 0 {
					b.WriteString(l)
					l = ""
				} else {
					b.WriteString(l[:i])
					l, inComment = l[i+4:], true
				}
			}
		}
		out = append(out, b.String())
	}
	return out
}

// trimBlankEnd is lines without the blank lines at their end.
func trimBlankEnd(lines []string) []string {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// InsertBefore puts text, and a blank line, before the first line that is
// heading, or at the end of a file without one.
func (d Doc) InsertBefore(heading, text string) error {
	ls, err := d.read()
	if err != nil {
		return err
	}
	return d.writeLines(insertBefore(ls, heading, text))
}

// insertBefore is InsertBefore on a file's lines.
func insertBefore(ls []string, heading, text string) []string {
	for i, l := range ls {
		if l == heading {
			out := append(append(append([]string{}, ls[:i]...), splitLines(text)...), "")
			return append(out, ls[i:]...)
		}
	}
	return append(ls, splitLines(text)...)
}

// AppendToSection adds text at the end of a section, just before the next
// heading. A file without the section gets it, before ## Log.
func (d Doc) AppendToSection(heading, text string) error {
	ls, err := d.read()
	if err != nil {
		return err
	}
	var out []string
	on, done := false, false
	put := func() {
		out = append(append(out, splitLines(text)...), "")
		done = true
	}
	for _, l := range ls {
		if on && !done && strings.HasPrefix(l, "## ") {
			put()
		}
		out = append(out, l)
		if l == heading {
			on = true
		}
	}
	if !on {
		return d.InsertBefore("## Log", heading+"\n\n"+text)
	}
	if !done {
		out = append(out, "")
		put()
	}
	return d.writeLines(out)
}

// ReplaceSection replaces a section's body with text, keeping a blank line
// before the next heading.
func (d Doc) ReplaceSection(heading, text string) error {
	ls, err := d.read()
	if err != nil {
		return err
	}
	var out []string
	skip := false
	for _, l := range ls {
		switch {
		case l == heading:
			out = append(append(out, l), splitLines(text)...)
			skip = true
			continue
		case skip && strings.HasPrefix(l, "## "):
			out = append(out, "")
			skip = false
		}
		if !skip {
			out = append(out, l)
		}
	}
	return d.writeLines(out)
}

// lines is the file's lines, or none when it can't be read.
func (d Doc) lines() []string {
	ls, _ := d.read()
	return ls
}

func (d Doc) read() ([]string, error) {
	b, err := os.ReadFile(d.Path)
	return splitLines(string(b)), err
}

// splitLines splits text into lines the way awk reads them: a final newline ends
// the last line rather than starting another.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}

// writeLines rewrites the file, each line ending in a newline.
func (d Doc) writeLines(ls []string) error {
	var b strings.Builder
	for _, l := range ls {
		b.WriteString(l + "\n")
	}
	return replaceFile(d.Path, []byte(b.String()))
}

// replaceFile writes a ledger file in one step, so a write that fails partway
// leaves the old file rather than part of the new one. It writes a temporary
// file beside it (createReplacement) and renames it over the file.
func replaceFile(path string, data []byte) error {
	f, err := createReplacement(path)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// rename lands a ledger write (replaceFile), or an mcp file's (writeMCPFile). It's
// os.Rename, in a variable so a test can make a write fail to land.
var rename = os.Rename

// createReplacement makes the temporary file replaceFile writes:
// <file>.new-<random>, which .gitignore covers. It has the mode os.WriteFile
// would give the file before anything is written to it, so no more people can
// read the data than can read the file: the old file's mode, or for a new file
// 0644 under the umask.
func createReplacement(path string) (*os.File, error) {
	tmp := path + ".new-" + rand.Text()
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	old, err := os.Stat(path)
	if err != nil {
		return os.OpenFile(tmp, flags, 0o644)
	}
	// The umask can only narrow the old mode here, and Chmod then sets it exactly.
	f, err := os.OpenFile(tmp, flags, old.Mode().Perm())
	if err != nil {
		return nil, err
	}
	if err := f.Chmod(old.Mode().Perm()); err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	return f, nil
}

// appendRaw adds text at the end of the file, after a newline if the file
// doesn't end with one.
func (d Doc) appendRaw(text string) error {
	b, err := os.ReadFile(d.Path)
	if err != nil {
		return err
	}
	if len(b) > 0 && b[len(b)-1] != '\n' {
		text = "\n" + text
	}
	f, err := os.OpenFile(d.Path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteString(text)
	return err
}

func now() string { return time.Now().Format("2006-01-02T15:04:05-07:00") }
