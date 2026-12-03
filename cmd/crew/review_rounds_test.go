package main

import (
	"fmt"
	"slices"
	"testing"
)

func TestReviewComments(t *testing.T) {
	// Round 2 has one conversation comment, with a CI line quoted in it.
	if n := (Task{docWith(t, reportsTask)}).ReviewComments(); n != 1 {
		t.Errorf("ReviewComments = %d, want 1", n)
	}
	// A review summary, an inline comment and a conversation comment, each
	// with a quote; the CI line and the request for a review aren't comments.
	round := "## Review rounds\n### Round 1 — 2026-11-11 10:00 (PR #12)\n\n- [x] CI failed on aaa1111: test\n\n" +
		"**Review summaries**\n- [x] review 7 (changes_requested)\n  > - [ ] comment 8 — [link](u8)\n\n" +
		"**Inline comments**\n- [ ] `a.go:3` — comment 9 (in thread 4) — [link](u9)\n  > why?\n\n" +
		"**Conversation comments**\n- [x] comment 10 — [link](u10)\n  > ok\n\n" +
		"- [ ] Automated review requested (comment 11)\n\n## Log\n"
	if n := (Task{docWith(t, round)}).ReviewComments(); n != 3 {
		t.Errorf("ReviewComments = %d, want 3", n)
	}
}

func TestReviewRounds(t *testing.T) {
	rounds := commentedTask(t).ReviewRounds()
	var got []string
	for _, r := range rounds {
		line := fmt.Sprintf("%d %s:", r.Number, r.At.Format(logTime))
		for _, cm := range r.Comments {
			line += fmt.Sprintf(" [%s: %q]", cm.Item, cm.Text)
		}
		got = append(got, line)
	}
	want := []string{
		`1 2026-11-10 10:00: [comment 5 — [link](u5): "too early"]`,
		"2 2026-11-10 13:00:",
		`3 2026-11-10 14:00: [review 7 (changes_requested): "Two things.\n- [ ] not an item"] [` + "`a.go:3`" + ` — comment 9 — [link](u9): "why?"]`,
		`4 2026-11-11 10:00: [comment 12 — [link](u12): "ok"]`,
		`5 0001-01-01 00:00: [comment 13 — [link](u13): "when?"]`, // a heading with no time
	}
	if !slices.Equal(got, want) {
		t.Errorf("ReviewRounds =\n%q\nwant\n%q", got, want)
	}
}
