package main

// What crew posts goes up under the user's own account, so each comment and PR
// body begins with a line that tells their collaborators an agent posted it.

import (
	"regexp"
	"strings"
)

// logoURL is the logo in crew's public repo. GitHub shows an image in a comment
// only from an absolute URL.
const logoURL = "https://raw.githubusercontent.com/isaacjwilliams/crew/main/assets/crew-logo.png"

const attribution = `<img src="` + logoURL + `" height="16" align="absmiddle" alt=""> Posted by Claude through [crew](https://github.com/isaacjwilliams/crew)`

// claudeCodeLine is the line Claude Code asks a session to end a PR body with.
// crew's line replaces it.
var claudeCodeLine = regexp.MustCompile(`^🤖 Generated with \[Claude Code\]\([^)\n]*\)[ \t\r]*$`)

// withoutClaudeCodeLine is a PR body without Claude Code's line.
func withoutClaudeCodeLine(body string) string {
	return emptied(body, claudeCodeLine)
}

// attributionLine matches the attribution line wherever it is on its own.
var attributionLine = regexp.MustCompile(`^` + regexp.QuoteMeta(attribution) + `[ \t\r]*$`)

// attributed is text beginning with the attribution line, once.
func attributed(text string) string {
	return attribution + "\n\n" + unattributed(text) + "\n"
}

// unattributed is text without the attribution line, and without the blank
// lines around what's left.
func unattributed(text string) string {
	text = emptied(text, attributionLine)
	return strings.TrimRight(strings.TrimLeft(text, "\r\n"), " \t\r\n")
}

// emptied is markdown text with each line that re matches left empty. A line in
// a fenced block stays: it quotes the line, as an example.
func emptied(text string, re *regexp.Regexp) string {
	var lines []string
	for l, fenced := range markdownLines(text) {
		if !fenced && re.MatchString(l) {
			l = ""
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}
