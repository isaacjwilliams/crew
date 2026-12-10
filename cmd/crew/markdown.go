package main

// Reading a ledger file's Markdown: which of it is HTML comment, which crew and
// a reader skip, and which is code, where "<!--" is only what the code says.

import (
	"regexp"
	"slices"
	"strings"
)

// An mdLine is a line as readMarkdown reads it.
type mdLine struct {
	text      string // the line without its HTML comments
	commented bool   // whether any of it was in a comment
	fenced    bool   // whether it belongs to a fenced code block, fences included
}

// readMarkdown reads each of lines for comments, which may run across lines,
// leaving alone what's in a fenced code block or a code span.
//
// A comment counts only when it closes before the next ## heading, so a stray
// "<!--" hides nothing. A fence that never closes runs to that heading too.
func readMarkdown(lines []string) []mdLine {
	out := make([]mdLine, 0, len(lines))
	var (
		inComment bool
		span      int // the length of the backtick run that ends the open code span
		fenceEnd  int // the line after the open fenced block
	)
	for i, rest := range lines {
		if i < fenceEnd {
			out = append(out, mdLine{text: rest, fenced: true})
			continue
		}
		if !inComment && span == 0 {
			if fence := fenceOpener(rest); fence != "" {
				fenceEnd = endOfFence(lines, i, fence)
				out = append(out, mdLine{text: rest, fenced: true})
				continue
			}
		}
		var kept strings.Builder
		commented := inComment
		for rest != "" {
			switch {
			case inComment:
				_, after, closed := strings.Cut(rest, "-->")
				rest, inComment = after, !closed
			case span > 0:
				end := afterBackticks(rest, span)
				if end < 0 {
					end = len(rest)
				} else {
					span = 0
				}
				kept.WriteString(rest[:end])
				rest = rest[end:]
			case strings.HasPrefix(rest, "<!--") && closesComment(rest[4:], lines[i+1:]):
				rest, inComment, commented = rest[4:], true, true
			case rest[0] == '`':
				n := len(rest) - len(strings.TrimLeft(rest, "`"))
				if closesSpan(rest[n:], lines[i+1:], n) {
					span = n
				}
				kept.WriteString(rest[:n])
				rest = rest[n:]
			default:
				kept.WriteByte(rest[0])
				rest = rest[1:]
			}
		}
		out = append(out, mdLine{text: kept.String(), commented: commented})
	}
	return out
}

// uncommented is each of lines without the HTML comments in it, as readMarkdown
// finds them.
func uncommented(lines []string) []string {
	var out []string
	for _, l := range readMarkdown(lines) {
		out = append(out, l.text)
	}
	return out
}

// isHeading says whether the line starts a ## section.
func isHeading(line string) bool { return strings.HasPrefix(line, "## ") }

// closesComment says whether a comment opened just before rest closes there, or
// on one of the following lines before the next heading.
func closesComment(rest string, following []string) bool {
	if end := slices.IndexFunc(following, isHeading); end >= 0 {
		following = following[:end]
	}
	return strings.Contains(rest, "-->") ||
		slices.ContainsFunc(following, func(l string) bool { return strings.Contains(l, "-->") })
}

// closesSpan says whether a run of n backticks just before rest opens a code
// span: whether another such run follows in the same paragraph.
func closesSpan(rest string, following []string, n int) bool {
	if afterBackticks(rest, n) >= 0 {
		return true
	}
	for _, l := range following {
		if endsParagraph(l) {
			return false
		}
		if afterBackticks(l, n) >= 0 {
			return true
		}
	}
	return false
}

var backtickRun = regexp.MustCompile("`+")

// afterBackticks is where the first run of exactly n backticks in s ends, or -1.
func afterBackticks(s string, n int) int {
	for _, run := range backtickRun.FindAllStringIndex(s, -1) {
		if run[1]-run[0] == n {
			return run[1]
		}
	}
	return -1
}

var listItem = regexp.MustCompile(`^\s*([-*+]|\d+[.)]) `)

// endsParagraph says whether the line can't carry on the one before it.
func endsParagraph(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "<!--") ||
		listItem.MatchString(line) || fenceOpener(line) != ""
}

// A fence may be indented, quoted or start a list item. A backtick fence's info
// string holds no backtick: "```a``` b" is a code span.
var fenceLine = regexp.MustCompile("^(?:[ \t>]|[-*+] |\\d+[.)] )*(?:(```+)[^`]*|(~~~+).*)$")

// fenceOpener is the run of backticks or tildes that opens a fenced code block
// on the line, or "".
func fenceOpener(line string) string {
	m := fenceLine.FindStringSubmatch(line)
	if m == nil {
		return ""
	}
	return m[1] + m[2]
}

// endOfFence is the index of the line after the fenced block that fence opened
// on lines[open].
func endOfFence(lines []string, open int, fence string) int {
	for i := open + 1; i < len(lines); i++ {
		l := strings.TrimRight(strings.TrimLeft(lines[i], " \t>"), " \t\r")
		if strings.HasPrefix(l, fence) && strings.Trim(l, fence[:1]) == "" {
			return i + 1
		}
	}
	if i := slices.IndexFunc(lines[open+1:], isHeading); i >= 0 {
		return open + 1 + i
	}
	return len(lines)
}
