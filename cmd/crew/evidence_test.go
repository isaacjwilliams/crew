package main

import (
	"slices"
	"testing"
)

// Three acceptance criteria, the second with nested bullets and a bullet in a
// comment, neither of which is a criterion.
const criteria = "## Acceptance criteria\n<!-- Checkable statements:\n- not a criterion -->\n" +
	"- one\n- two, with details:\n  - nested\n  - nested\n  continued\n- three <!-- - inline -->\n\n"

func TestAcceptanceCriteria(t *testing.T) {
	task := Task{docWith(t, criteria+"## Log\n")}
	if got := task.AcceptanceCriteria(); !slices.Equal(got, []string{"one", "two, with details:", "three "}) {
		t.Errorf("AcceptanceCriteria = %q", got)
	}
	if got := task.CriteriaInFull(); !slices.Equal(got, []string{"one", "two, with details:\n  - nested\n  - nested\n  continued", "three "}) {
		t.Errorf("CriteriaInFull = %q", got)
	}
	numbered := Task{docWith(t, "## Acceptance criteria\n1. one\n2. two\n\n## Log\n")}
	if got := numbered.AcceptanceCriteria(); got != nil {
		t.Errorf("criteria as a numbered list: AcceptanceCriteria = %q, want none", got)
	}
}

// commits is the commit each item of e names, by its criterion's number.
func commits(e Evidence) map[int]string {
	c := map[int]string{}
	for n, item := range e {
		c[n] = item.Commit
	}
	return c
}

// A line is fenced after the line that opens a fence, up to and including the
// line that closes it, whether lines end in LF or CRLF, and indented as in a
// list item. A code span in three backticks opens none.
func TestMarkdownLinesMarksFencedLines(t *testing.T) {
	for _, text := range []string{
		"a\n```\n## x\n```\nb",
		"a\r\n~~~\r\n## x\r\n~~~\r\nb",
		"a\n   ```\n   ## x\n   ```\nb",
		"```a``` b\n```\n## x\n```\nb",
	} {
		var fenced []bool
		for _, inFence := range markdownLines(text) {
			fenced = append(fenced, inFence)
		}
		if want := []bool{false, false, true, true, false}; !slices.Equal(fenced, want) {
			t.Errorf("markdownLines(%q) fenced = %v, want %v", text, fenced, want)
		}
	}
}
