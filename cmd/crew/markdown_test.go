package main

import (
	"slices"
	"testing"
)

func TestUncommentedLeavesCodeAsWritten(t *testing.T) {
	for name, text := range map[string]string{
		"a code span":                      "run `sed '/<!--/,/-->/d'` on it",
		"a double backtick span":           "``a ` <!-- b -->``",
		"a code span over two lines":       "`a\n<!x> <!-- b --> c`",
		"a backtick fence":                 "```sh\n<!-- a -->\n```",
		"a tilde fence":                    "~~~\n<!-- a -->\n```\n<!-- b -->\n~~~",
		"an indented, longer fence":        "  ````\n  ```\n  <!-- a -->\n  ````",
		"a quoted fence":                   "> ```\n> <!-- a -->\n> ```",
		"a fence in a list item":           "- ```\n  <!-- a -->\n  ```",
		"a quoted fence's line in one":     "```md\n> ```\n<!-- a -->\n```",
		"a fence holding a heading":        "```\n## Log\n<!-- a -->\n```",
		"an indented code block":           "a\n\n    <!-- b -->\n\t<!-- c -->",
		"one right under a heading":        "## A\n    <!-- b -->",
		"one right under a fence":          "a\n```\n```\n    <!-- b -->",
		"one under a heading after a list": "- a\n## B\n    <!-- c -->",
		"one after a fence ends a list":    "- a\n\n```\nx\n```\n\n    <!-- c -->",
		"one inside a list item":           "- a\n\n      <!-- b -->",
		"one after a list has ended":       "- a\n\nb\n\n    <!-- c -->",
		"a fence that never closes":        "```\n<!-- a -->",
		"a comment that never closes":      "a <!-- b\n## Log\nc -->",
		"one that starts its line":         "<!-- a\n## Log\nb -->",
		"a stray opener in a line":         "a <!-- b\n\n```\nc --> d\n```",
	} {
		lines := splitLines(text)
		if got := uncommented(lines); !slices.Equal(got, lines) {
			t.Errorf("%s: uncommented = %q, want it as written", name, got)
		}
	}
}

func TestUncommentedStripsComments(t *testing.T) {
	for name, c := range map[string]struct{ text, want string }{
		"in a list item, after a blank":       {"- a\n\n    <!-- b -->c", "- a\n\n    c"},
		"after a list item's second part":     {"- a\n\n  b\n\n    <!-- c -->d", "- a\n\n  b\n\n    d"},
		"after a numbered item's second part": {"1. a\n\n   b\n\n    <!-- c -->d", "1. a\n\n   b\n\n    d"},
		"under a comment's own line":          {"<!-- a -->\n    <!-- b -->", "\n    <!-- b -->"},
		"indented under a line of text":       {"- a\n    <!-- b -->c", "- a\n    c"},
		"inside a line and across lines":      {"a <!-- one --> b\n<!-- opens\n\ncloses --> c", "a  b\n\n\n c"},
		"after a code span":                   {"`a` <!-- b -->c", "`a` c"},
		"after a backtick that's alone":       {"a ` <!-- b -->c", "a ` c"},
		"between list items' backticks":       {"- a `\n- <!-- b -->`", "- a `\n- `"},
		"holding a backtick":                  {"<!-- ` -->a `<!-- b -->`", "a `<!-- b -->`"},
		"holding a fence":                     {"<!--\n```\n-->\n<!-- a -->b", "\n\n\nb"},
		"after a fence closes":                {"```\n```\n<!-- a -->b", "```\n```\nb"},
		"in the section after an open fence":  {"```\n## Log\n<!-- a -->b", "```\n## Log\nb"},
		"three backticks closed in a line":    {"```a``` <!-- b -->c", "```a``` c"},
	} {
		if got := uncommented(splitLines(c.text)); !slices.Equal(got, splitLines(c.want)) {
			t.Errorf("%s: uncommented = %q, want %q", name, got, c.want)
		}
	}
}
