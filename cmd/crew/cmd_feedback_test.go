package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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

// A review round's record comes first, then its text, its count and its Log
// line in one write. When a write fails, or the run stops between them, the
// next finishRounds writes what's missing, so the task ends up with the round
// once: one record, one text, one Log line, and review_rounds 1.
func TestReviewRoundLandsWithItsRecord(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	for _, c := range []struct {
		name  string
		lands func(write int) bool
	}{
		{"the record's write fails", func(write int) bool { return write != 1 }},
		{"the text's write fails", func(write int) bool { return write != 2 }},
		{"nothing fails", func(int) bool { return true }},
	} {
		task := learnTask(t, "---\nid: 001-a\n---\n\n## Review rounds\n\n## Log\n")
		writes := 0
		rename = func(old, new string) error {
			if writes++; !c.lands(writes) {
				return errors.New("the write didn't land")
			}
			return os.Rename(old, new)
		}
		_, err := task.addRound("crew review", Round{PR: "7", ReviewRequests: []string{"crew review"}})
		rename = os.Rename
		if _, _, err := task.finishRounds(); err != nil {
			t.Fatalf("when %s, finishRounds: %v", c.name, err)
		}

		records, _ := task.Records()
		text := contents(t, task.Doc)
		got := fmt.Sprintf("%d records, %d texts, %d Log lines, review_rounds %q",
			len(records), strings.Count(text, "### Round 1 "), strings.Count(text, "review round 1 recorded"), task.Get("review_rounds"))
		want := `1 records, 1 texts, 1 Log lines, review_rounds "1"`
		if c.name == "the record's write fails" {
			want = `0 records, 0 texts, 0 Log lines, review_rounds ""`
		}
		if got != want {
			t.Errorf("when %s, the task has %s; want %s", c.name, got, want)
		}
		if (err != nil) != (c.name != "nothing fails") {
			t.Errorf("when %s, addRound returned %v", c.name, err)
		}
	}
}

// crew feedback asks a collaborator's question once, even when it reads the
// comment again: a run that can't write its round stops after asking, and the
// next run reads the same comments.
func TestAskOnceLeavesOutQuestionsAskedAlready(t *testing.T) {
	task := learnTask(t, "## Open questions\n\n## Log\n")
	asked := Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7, comment 160\n> Why not a scan?"}
	fresh := Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7, comment 161\n> And the index?"}
	if _, err := task.ask("crew feedback", asked); err != nil {
		t.Fatal(err)
	}
	rs, err := task.askOnce("crew feedback", []Question{asked, fresh})
	if err != nil {
		t.Fatal(err)
	}
	if len(rs) != 1 || *rs[0].Question != fresh {
		t.Errorf("askOnce asked %+v, want only the question not asked yet, %+v", rs, fresh)
	}
}

// A run that stopped between ask's two writes left a question's record without
// its item under Open questions. The next run writes that record's item, so the
// question is asked, and has one record.
func TestAskOnceFinishesAQuestionWhoseItemWasntWritten(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	task := learnTask(t, "## Open questions\n\n## Log\n")
	q := Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7, comment 160\n> Why not a scan?"}
	writes := 0
	rename = func(old, new string) error {
		if writes++; writes == 2 {
			return errors.New("the write didn't land")
		}
		return os.Rename(old, new)
	}
	if _, err := task.ask("crew feedback", q); err == nil {
		t.Fatal("ask wrote the question's item, want its second write to fail")
	}
	rename = os.Rename

	if _, err := task.askOnce("crew feedback", []Question{q}); err != nil {
		t.Fatal(err)
	}
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	if len(questions) != 1 {
		t.Fatalf("the task has %d question records, want the question's one", len(questions))
	}
	if item := questions[0].questionItem()[0]; !slices.Contains(sectionLines(task.lines(), questionsHeading), item) {
		t.Errorf("Open questions has no %q, want the record's item", item)
	}
}

// Feedback with no collaborator comments has no questions to look up, so it
// takes the user's round even when crew can't read the task's records.
func TestAskOnceReadsNoRecordsForNoQuestions(t *testing.T) {
	task := learnTask(t, "## Open questions\n\n## Log\n")
	if err := os.WriteFile(task.RecordsPath(), []byte("not a record\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := task.askOnce("crew feedback", nil); err != nil {
		t.Errorf("askOnce(nil) = %v, want no error: there's nothing to look up", err)
	}
}
