package main

// A task, goal or proposal as crew show prints it: what it says and what crew
// recorded of it. The file keeps the rest for whoever edits it: crew path names
// it.

import (
	"slices"
	"strings"
)

// shownKeys are the front-matter keys a reader acts on, of a task, goal or
// proposal: what it is, what it waits on, how it's to be run, and what it came
// from or led to. The rest are crew's own bookkeeping (sessions, SHAs, counters
// and the PR's synced state), which crew get reads. A key not listed here isn't
// shown.
var shownKeys = []string{
	"id", "project", "status", "kind", "risk", "priority",
	"branch", "base", "pr", "depends_on", "go_ahead", "goal",
	"informs", "fixes", "missed_by",
	"model", "effort", "auto_review", "pre_pr_review", "pr_mode",
	"max_in_flight",
	"source", "revisit_when", "size", "task", "duplicate_of", "nits",
}

// shownTask is a task as crew show prints it: a short header, then its body with
// what crew recorded of it (withRecords), without comments and empty sections.
func shownTask(path string) (string, error) {
	t := Task{Doc{Path: path}}
	s := t.stepStatus()
	// The records' lines go in first, so a <!-- in one of them counts as a comment
	// too. That's kept as it was until a driver runs every task.
	if !s.driven {
		text, err := taskWithRecords(path)
		if err != nil {
			return "", err
		}
		return focusedText(splitLines(text)), nil
	}
	ls, err := t.read()
	if err != nil {
		return "", err
	}
	// The file still has the status it was left with.
	header, body := shortHeader(setKey(ls, "status", string(s.status)))
	// The file's comments come out first, so a <!-- in what crew recorded, such as
	// an answer to one of the user's comments, shows and hides nothing.
	return joinShown(header, splitLines(t.withRecords(withoutComments(body)))), nil
}

// shownDoc is a goal or proposal as crew show prints it.
func shownDoc(path string) (string, error) {
	ls, err := Doc{Path: path}.read()
	if err != nil {
		return "", err
	}
	return focusedText(ls), nil
}

// focusedText is a file's lines as crew show prints them: a short header of its
// front matter, then its body without comments and empty sections.
func focusedText(ls []string) string {
	header, body := shortHeader(ls)
	return joinShown(header, withoutComments(body))
}

// joinShown is the text of a header and the body under it, less the body's empty
// sections.
func joinShown(header, body []string) string {
	return strings.Join(trimBlankEnd(append(header, withoutEmptySections(body)...)), "\n") + "\n"
}

// shortHeader is the front matter cut to the shownKeys that have a value, and
// the lines after it.
func shortHeader(ls []string) (header, body []string) {
	if len(ls) == 0 || ls[0] != "---" {
		return nil, ls
	}
	end := slices.Index(ls[1:], "---")
	if end < 0 {
		return nil, ls
	}
	header = []string{"---"}
	values := frontMatterIn(ls)
	for _, l := range ls[1 : end+1] {
		key, _, _ := strings.Cut(l, ":")
		// Its value is unquoted, so "" counts as none.
		if values[key] != "" && slices.Contains(shownKeys, key) {
			header = append(header, l)
		}
	}
	return append(header, "---"), ls[end+2:]
}

// withoutComments is the lines with their HTML comments taken out, as
// uncommented finds them, and with them any line that held nothing else, though
// a blank line inside a comment stays. As in the rest of
// crew's reads, a <!-- inside code is a comment too, and one that's
// never closed hides all that follows. The file keeps it all.
func withoutComments(ls []string) []string {
	var out []string
	for i, l := range uncommented(ls) {
		if l != ls[i] {
			l = strings.TrimRight(l, " \t")
			if l == "" {
				continue
			}
		}
		out = append(out, l)
	}
	return out
}

// withoutEmptySections is the lines, less every ## heading with nothing but
// blank lines under it. A ## line in a fenced block is code, not a heading.
func withoutEmptySections(ls []string) []string {
	var out []string
	var held []string // a heading, and the blank lines under it so far
	for l, fenced := range markdownLines(strings.Join(ls, "\n")) {
		switch {
		case !fenced && strings.HasPrefix(l, "## "):
			held = []string{l}
		case held != nil && strings.TrimSpace(l) == "":
			held = append(held, l)
		default:
			out = append(append(out, held...), l)
			held = nil
		}
	}
	return out
}
