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

// readMarkdown reads each of lines for comments and code. Comments and code
// spans may run across lines, each only so far, so a stray "<!--" or backtick
// hides little:
//   - a comment that starts a line closes before the next ## heading, and one
//     that starts within a line also before a blank line or a fence;
//   - a code span closes within its paragraph;
//   - a fenced block that never closes runs to the next ## heading;
//   - a line indented four past the text around it, a list item's say, is code
//     unless it carries on a paragraph.
//
// crew reads sections through this too (uncommented), not only crew show.
func readMarkdown(lines []string) []mdLine {
	out := make([]mdLine, 0, len(lines))
	var open openMarkdown
	fenceEnd := 0 // the line after the open fenced block
	// margin is the column where the current list item's text starts, or 0.
	margin, inParagraph := 0, false
	for i, line := range lines {
		indent, blank := indentation(line), strings.TrimSpace(line) == ""
		heading := strings.HasPrefix(line, "#")
		if !blank && (heading || !inParagraph) {
			margin = min(margin, indent) // a line to the left of the item ends it
		}
		if i >= fenceEnd && !open.inComment && open.span == 0 {
			if !blank && !inParagraph && indent >= margin+4 {
				out = append(out, mdLine{text: line})
				continue
			}
			if marker := listItem.FindString(line); marker != "" {
				margin = len(marker)
			}
			if fence := fenceOpener(line); fence != "" {
				fenceEnd = endOfFence(lines, i, fence)
			}
		}
		if i < fenceEnd {
			out = append(out, mdLine{text: line, fenced: true})
			inParagraph = false
			continue
		}
		read := open.read(line, lines[i+1:])
		out = append(out, read)
		inParagraph = !heading && strings.TrimSpace(read.text) != ""
	}
	return out
}

// indentation is the column the line's text starts at, a tab counting as four.
func indentation(line string) int {
	margin := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	return len(margin) + 3*strings.Count(margin, "\t")
}

// openMarkdown is what a line leaves open for the next one.
type openMarkdown struct {
	inComment bool
	span      int // the length of the backtick run that ends the open code span
}

// read is a line outside fenced blocks, with the lines following it.
func (o *openMarkdown) read(line string, following []string) mdLine {
	var kept strings.Builder
	commented := o.inComment
	for rest := line; rest != ""; {
		after, opens := strings.CutPrefix(rest, "<!--")
		switch {
		case o.inComment:
			_, after, closed := strings.Cut(rest, "-->")
			rest, o.inComment = after, !closed
		case o.span > 0:
			end := afterBackticks(rest, o.span)
			if end < 0 {
				end = len(rest)
			} else {
				o.span = 0
			}
			kept.WriteString(rest[:end])
			rest = rest[end:]
		case opens && closesComment(after, following, strings.TrimSpace(kept.String()) == ""):
			rest, o.inComment, commented = after, true, true
		case rest[0] == '`':
			n := len(rest) - len(strings.TrimLeft(rest, "`"))
			if closesSpan(rest[n:], following, n) {
				o.span = n
			}
			kept.WriteString(rest[:n])
			rest = rest[n:]
		default:
			kept.WriteByte(rest[0])
			rest = rest[1:]
		}
	}
	return mdLine{text: kept.String(), commented: commented}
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
// on a following line it may run to.
func closesComment(rest string, following []string, startsLine bool) bool {
	ends := endsBlock
	if startsLine {
		ends = isHeading
	}
	if end := slices.IndexFunc(following, ends); end >= 0 {
		following = following[:end]
	}
	return strings.Contains(rest, "-->") ||
		slices.ContainsFunc(following, func(l string) bool { return strings.Contains(l, "-->") })
}

// endsBlock says whether the line is blank, a heading or a fence's opener.
func endsBlock(line string) bool {
	trimmed := strings.TrimSpace(line)
	return trimmed == "" || strings.HasPrefix(trimmed, "#") || fenceOpener(line) != ""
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
	return endsBlock(line) || strings.HasPrefix(strings.TrimSpace(line), "<!--") || listItem.MatchString(line)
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
	// Only a quoted block closes on a quoted line: in any other, ">" is code.
	margin := " \t"
	if before, _, _ := strings.Cut(lines[open], fence); strings.Contains(before, ">") {
		margin += ">"
	}
	for i := open + 1; i < len(lines); i++ {
		l := strings.TrimRight(strings.TrimLeft(lines[i], margin), " \t\r")
		if strings.HasPrefix(l, fence) && strings.Trim(l, fence[:1]) == "" {
			return i + 1
		}
	}
	if i := slices.IndexFunc(lines[open+1:], isHeading); i >= 0 {
		return open + 1 + i
	}
	return len(lines)
}
