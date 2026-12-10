package main

// What crew posts goes up under the user's own account, so each comment and PR
// body ends with a line that tells their collaborators an agent wrote it.

import (
	"regexp"
	"strings"
)

// logoURL is the logo in crew's public repo. GitHub shows an image in a comment
// only from an absolute URL.
const logoURL = "https://raw.githubusercontent.com/isaacjwilliams/crew/main/assets/crew-logo.png"

const attribution = `<img src="` + logoURL + `" height="16" alt=""> Written by Claude through [crew](https://github.com/isaacjwilliams/crew)`

// claudeCodeLine is the line Claude Code asks a session to end a PR body with.
// crew's line replaces it.
var claudeCodeLine = regexp.MustCompile(`(?m)^🤖 Generated with \[Claude Code\]\([^)\n]*\)[ \t\r]*$`)

// withoutClaudeCodeLine is a PR body without Claude Code's line.
func withoutClaudeCodeLine(body string) string {
	return claudeCodeLine.ReplaceAllString(body, "")
}

// attributed is text ending with the attribution line, once.
func attributed(text string) string {
	return unattributed(text) + "\n\n" + attribution + "\n"
}

// unattributed is text with its trailing whitespace trimmed, and without the
// attribution line if it ended with one.
func unattributed(text string) string {
	text = strings.TrimRight(text, " \t\r\n")
	return strings.TrimRight(strings.TrimSuffix(text, attribution), "\r\n")
}
