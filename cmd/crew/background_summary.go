package main

// A few words from Haiku on what a background command does, for the strip in
// crew status's live view, when the session that started it gave none.

import (
	"os"
	"strings"
)

// summaryCommandLimit is how many characters of a command the summary call
// is given: its start says what it does, and the rest only costs time.
const summaryCommandLimit = 4000

// commandSummary is a few words on what command does, from Haiku, or "" when none can
// be had: claude isn't installed, or the call fails or answers nothing. The
// call can't act on the command: it has no tools, built-in or MCP, saves no
// session, and runs away from any repo, so no project's CLAUDE.md, settings or
// MCP servers reach it.
func (c *Crew) commandSummary(command string) string {
	// --tools and --disallowedTools take lists, so each is followed by
	// another flag, never by the prompt.
	cmd := c.claude("-p", "--model", "haiku", "--tools", "", "--disallowedTools", "mcp__*", "--strict-mcp-config",
		"--no-session-persistence", summaryPrompt(command))
	cmd.Dir = os.TempDir()
	out, err := c.tools.output(cmd)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// summaryPrompt asks for a few words on what command does.
func summaryPrompt(command string) string {
	if r := []rune(command); len(r) > summaryCommandLimit {
		command = string(r[:summaryCommandLimit]) + "…"
	}
	return `In at most eight words, say what this shell command does, as a plain phrase with no full stop, ` +
		`such as "runs the Rails test suite" or "writes the release notes to a file". ` +
		"Answer with the phrase alone, on one line.\n\n<command>\n" + command + "\n</command>\n"
}
