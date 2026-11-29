package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// crew review-summary posts the summary as a PR comment tagged with the
// review's marker, and a second call for the same review edits that comment
// rather than posting another.
func TestReviewSummaryPostsThenEditsItsComment(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.gh.Login = "me"
	task := f.task(t, "pr: https://github.com/o/r/pull/7")
	body, err := os.ReadFile(task.Path)
	if err != nil {
		t.Fatal(err)
	}
	review := "## Automated reviews\n### Automated review 1 — 2026-11-06 10:00\nNo findings.\n\n## Log"
	if err := os.WriteFile(task.Path, []byte(strings.Replace(string(body), "## Log", review, 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	summary := filepath.Join(t.TempDir(), "summary.md")

	post := func(text string) {
		t.Helper()
		if err := os.WriteFile(summary, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := cmdReviewSummary(f.Crew, []string{testTask, summary}); err != nil {
			t.Fatal(err)
		}
	}
	post("First summary.\n")
	comments := f.fakes.gh.Comments
	if len(comments) != 1 || comments[0].Login != "me" ||
		!strings.Contains(comments[0].Body, "First summary.") || !strings.Contains(comments[0].Body, summaryMarker(1)) || !strings.Contains(comments[0].Body, replyMarker) {
		t.Fatalf("after the first call, comments are %+v; want one from me with the text and both markers", comments)
	}
	post("Second summary.\n")
	comments = f.fakes.gh.Comments
	if len(comments) != 1 || !strings.Contains(comments[0].Body, "Second summary.") || strings.Contains(comments[0].Body, "First summary.") {
		t.Errorf("after the second call, comments are %+v; want the one comment edited to the new text", comments)
	}
}
