package main

import (
	"maps"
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
	numbered := Task{docWith(t, "## Acceptance criteria\n1. one\n2. two\n\n## Log\n")}
	if got := numbered.AcceptanceCriteria(); got != nil {
		t.Errorf("criteria as a numbered list: AcceptanceCriteria = %q, want none", got)
	}
}

func TestPREvidence(t *testing.T) {
	body := "Adds saved filters.\r\n\r\n## Risk\r\n\r\n1. not evidence (on 1111111)\r\n\r\n## Evidence\r\n\r\n" +
		"1. one (on 0a1b2c3): `go test`\r\n   <details><summary>Output</summary>\r\n\r\n   ```\r\n   2. output (on 2222222)\r\n   ```\r\n\r\n   </details>\r\n\r\n" +
		"```\r\n3. output too (on 3333333)\r\n```\r\n" +
		"<!-- 3. in a comment (on 4444444) -->\r\n" +
		"2. two, which names no commit: a look at the page\r\n\r\n## Notes for reviewers\r\n\r\n3. not evidence (on 5555555)\r\n"
	want := map[int]string{1: "0a1b2c3", 2: ""}
	if got := commits(PREvidence(body)); !maps.Equal(got, want) {
		t.Errorf("PREvidence = %v, want %v: only top-level items under ## Evidence, outside fences and comments, count", got, want)
	}
	if got := PREvidence(body).Gaps(3); !slices.Equal(got, []int{3}) {
		t.Errorf("Gaps = %v, want [3]", got)
	}
	if got := PREvidence("No evidence section.").Gaps(2); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("Gaps without ## Evidence = %v, want [1 2]", got)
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

func TestPREvidenceItemText(t *testing.T) {
	body := "## Evidence\n\n1. one (on 0a1b2c3): `go test`\n   ```\n   4. output\n   ```\n   Not done.\n" +
		"2. two (on 4d5e6f7): seen\n\n## Notes\n\nNot evidence.\n"
	e := PREvidence(body)
	if want := ": `go test`\n   ```\n   4. output\n   ```\n   Not done."; e[1].Text != want {
		t.Errorf("item 1's text = %q, want %q: an item runs up to the next one, past its fenced output", e[1].Text, want)
	}
	if want := ": seen\n"; e[2].Text != want {
		t.Errorf("item 2's text = %q, want %q: it ends with the section", e[2].Text, want)
	}
}
