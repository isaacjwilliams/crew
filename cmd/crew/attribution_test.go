package main

import (
	"os"
	"strings"
	"testing"
)

func TestAttributedBeginsTextWithTheLineOnce(t *testing.T) {
	want := attribution + "\n\nDone.\n"
	for _, text := range []string{"Done.", "\nDone.\n\n", want, attribution + "\r\n\r\nDone.\r\n"} {
		if got := attributed(text); got != want {
			t.Errorf("attributed(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestWithoutClaudeCodeLineTakesOutOnlyThatLine(t *testing.T) {
	line := "🤖 Generated with [Claude Code](https://claude.com/claude-code)"
	for text, want := range map[string]string{
		"Done.\n\n" + line:                     "Done.\n\n",
		line + "\r\n\nDone.":                   "\n\nDone.",
		"crew takes out `" + line + "` lines.": "crew takes out `" + line + "` lines.",
	} {
		if got := withoutClaudeCodeLine(text); got != want {
			t.Errorf("withoutClaudeCodeLine(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestAttributionLinesQuotedInAFenceStay(t *testing.T) {
	quoted := "```\n🤖 Generated with [Claude Code](https://claude.com/claude-code)\n" + attribution + "\n```"
	if got := withoutClaudeCodeLine(quoted); got != quoted {
		t.Errorf("withoutClaudeCodeLine(%q) = %q, want it as it was", quoted, got)
	}
	if got, want := attributed(quoted), attribution+"\n\n"+quoted+"\n"; got != want {
		t.Errorf("attributed(%q) = %q, want %q", quoted, got, want)
	}
}

// The line's image is a file of this repo, served from its default branch.
func TestAttributionLogoIsInTheRepo(t *testing.T) {
	path, ok := strings.CutPrefix(logoURL, "https://raw.githubusercontent.com/isaacjwilliams/crew/main/")
	if !ok {
		t.Fatalf("logoURL %q isn't on the public repo's main branch", logoURL)
	}
	if _, err := os.Stat("../../" + path); err != nil {
		t.Error(err)
	}
}
