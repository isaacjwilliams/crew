package main

import (
	"errors"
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
	recordReviews(t, task, testReview{"2026-11-06 10:00", nil, nil})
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

// A review round and its count land together: when a write to the task file
// fails, or the run stops before one, the file holds both the round and
// review_rounds' new value, or neither, and add says which.
func TestReviewRoundLandsWithItsCount(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	for _, c := range []struct {
		name  string
		lands func(write int) bool
	}{
		{"the first write fails", func(write int) bool { return write != 1 }},
		{"the second write fails", func(write int) bool { return write != 2 }},
		{"the run stops after the first write", func(write int) bool { return write < 2 }},
	} {
		task := Task{docWith(t, sampleTask)}
		writes := 0
		rename = func(old, new string) error {
			if writes++; !c.lands(writes) {
				return errors.New("the write didn't land")
			}
			return os.Rename(old, new)
		}
		_, _, err := reviewRound{reviewRequests: []string{"crew review"}}.add(task, "7")
		rename = os.Rename

		written := strings.Contains(contents(t, task.Doc), "### Round 1 ")
		counted := task.Get("review_rounds") == "1"
		if written != counted {
			t.Errorf("when %s, the round is written: %v, and counted: %v; want both or neither", c.name, written, counted)
		}
		if written == (err != nil) {
			t.Errorf("when %s, the round is written: %v, and add returned %v", c.name, written, err)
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
	if len(rs) != 1 || *rs[0].Question() != fresh {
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

// When claude agents can't list the sessions, crew review records the round
// but can't tell whether the worker is free, so it leaves the round for crew
// tick, saying why.
func TestReviewLeavesItsRoundForTheTickWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.workers("done", false)
			task := f.task(t, "status: pr-open", "pr: https://github.com/o/r/pull/7")
			b.breaks(f.fakes)

			said := watchTerminal(t)
			err := cmdReview(f.Crew, []string{testTask})
			out := said()
			if err != nil {
				t.Fatalf("review: %v", err)
			}
			if want := "crew: round 1 asks for another automated review; crew can't tell whether worker w1 is free, so crew tick sends it once it can: " + b.says + "\n"; out != want {
				t.Errorf("review said %q, want %q", out, want)
			}
			f.sessionsLeftAlone(t)
			if st, rounds, sent := task.Status(), task.Get("review_rounds"), task.Get("last_round_sent"); st != PROpen || rounds != "1" || sent != "" {
				t.Errorf("status %s, review_rounds %q, last_round_sent %q; want pr-open, 1 and none", st, rounds, sent)
			}
		})
	}
}
