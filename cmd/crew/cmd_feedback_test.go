package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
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
	if want := attribution + "\n\nSecond summary.\n\n" + summaryMarker(1) + "\n" + replyMarker; comments[0].Body != want {
		t.Errorf("edited summary = %q, want %q", comments[0].Body, want)
	}
}

// crew feedback asks a collaborator's question once, even when it reads the
// comment again: a run that can't write its round stops after asking, and the
// next run reads the same comments.
func TestAskOnceLeavesOutQuestionsAskedAlready(t *testing.T) {
	task := learnTask(t, "## Open questions\n\n## Log\n")
	asked := Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7, comment 160\n> Why not a scan?", Comment: "comment 160"}
	fresh := Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7, comment 161\n> And the index?", Comment: "comment 161"}
	if _, err := task.ask("crew feedback", asked); err != nil {
		t.Fatal(err)
	}
	edited := asked
	edited.Text += " Or an index?"
	rs, err := task.askOnce("crew feedback", []Question{edited, fresh})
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
	q := Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7, comment 160\n> Why not a scan?", Comment: "comment 160"}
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

// crew send-back and crew review start the task's driver on the round they write. A
// paused project's waits for the first crew tick after the pause.
func TestSendBackAndReviewStartTheDriverOnTheirRound(t *testing.T) {
	for name, c := range map[string]struct {
		args []string
		what string
	}{
		"send-back": {[]string{"send-back", testTask, "Split the migration out."}, "round 1 passes your words on"},
		"review":    {[]string{"review", testTask}, "round 1 asks for another automated review"},
	} {
		for at, when := range map[string]struct {
			paused bool
			says   string
		}{
			"handed over": {false, "its driver takes it on"},
			"paused":      {true, "p is paused, so it waits until 'crew resume --project p' lets the work go on"},
		} {
			t.Run(name+", "+at, func(t *testing.T) {
				f, task := withUser(t)
				f.fakes.gh.Login = "me"
				if when.paused {
					pause(t, f, "p")
				}
				started := recordSteps(t)

				out, err := runCrew(t, f.Crew, c.args...)
				if want := c.what + "; " + when.says + "\n"; err != nil || !strings.HasSuffix(out, want) {
					t.Errorf("crew %s said %q, %v; want %q", name, out, err, want)
				}
				if when.paused {
					f.wantNoDriverStarted(t, task)
				} else {
					waitUntil(t, "it started the driver", func() bool { return slices.Contains(started(), "drive "+task.Path) })
				}
				f.sessionsLeftAlone(t)
				if oldest, newest := roundsNotTakenUp(recordsAfter(t, task, 0)); oldest != 1 || newest != 1 {
					t.Errorf("rounds %d to %d wait for the driver, want round 1", oldest, newest)
				}
			})
		}
	}
}

// When crew can't have the driver take a round on, the round stays on record, and the
// command warns of what stood in the way.
func TestASendBackWhoseDriverCantStartKeepsItsRound(t *testing.T) {
	f, task := withUser(t)
	f.fakes.gh.Login = "me"
	breakMCPServers(t, f)
	crewPrints(t, f.Crew, "send-back", testTask, "Split the migration out.")
	if warned := strings.Join(f.warnings, "\n"); !strings.Contains(warned, "is on record") || !strings.Contains(warned, "${SECRET_KEY} isn't set") {
		t.Errorf("crew send-back warned %q, want that the round is on record, and why its driver can't start", warned)
	}
	if oldest, newest := roundsNotTakenUp(recordsAfter(t, task, 0)); oldest != 1 || newest != 1 {
		t.Errorf("rounds %d to %d wait for the driver, want round 1", oldest, newest)
	}
}

// A GitHub that can't be reached isn't taken for one that has no PR for the task.
func TestFeedbackSaysWhenItCouldntLookForThePR(t *testing.T) {
	f := newTestCrew(t, "")
	task := reportTask(t, f.Crew, "p", "001-a", false, "project: p", "status: working", "branch: agent/a")
	f.fakes.gh.Down = true
	err := cmdFeedback(f.Crew, []string{task.Path})
	if want := "crew couldn't ask GitHub for 001-a's PR: error connecting to api.github.com"; err == nil || err.Error() != want {
		t.Errorf("crew feedback fails with %v, want %q", err, want)
	}
}

// ghQuiet's error gives what gh said, and still tells a gh that never answered from one that
// refused.
func TestGhQuietSaysHowGhFailed(t *testing.T) {
	for name, c := range map[string]struct {
		breaks     func(t *testing.T, f testCrew)
		want       string
		unanswered bool
	}{
		"gh refuses":       {func(t *testing.T, f testCrew) { f.fakes.gh.Down = true }, "error connecting to api.github.com", false},
		"gh never answers": {func(t *testing.T, f testCrew) { shorten(t, &ghLimit, 100*time.Millisecond); f.fakes.hang("gh") }, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "")
			c.breaks(t, f)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			_, err = p.ghQuiet("pr", "list")
			if err == nil || !strings.Contains(err.Error(), c.want) || unanswered(err) != c.unanswered {
				t.Errorf("ghQuiet = %v, unanswered %v; want it to say %q, unanswered %v", err, unanswered(err), c.want, c.unanswered)
			}
		})
	}
}

func TestReplyTakesProjectOutOfTheReply(t *testing.T) {
	f := sharedNumbers(t)
	// Only q's task has a PR, so crew reply would refuse p's.
	if err := (Doc{Path: f.path("projects", "q", "tasks", "001-there.md")}).Set("pr", "https://github.com/o/r/pull/7"); err != nil {
		t.Fatal(err)
	}
	f.fakes.gh.Comments = []fakeComment{{ID: 5, Body: "Why?", Issue: 7}}
	crewPrints(t, f.Crew, "reply", "1", "5", "--force", "was", "needed", "--project", "q")
	got := f.fakes.gh.Comments[len(f.fakes.gh.Comments)-1].Body
	if want := attribution + "\n\n> [Comment](u5): Why?\n\n--force was needed\n\n" + replyMarker; got != want {
		t.Errorf("reply: %q, want %q", got, want)
	}
}

// A project that turned the summaries off gets none: crew review-summary posts
// nothing, and says so.
func TestReviewSummaryPostsNothingWhenTurnedOff(t *testing.T) {
	f := newTestCrew(t, "git")
	f.fakes.gh.Login = "me"
	f.setting(t, "REVIEW_SUMMARY=no")
	task := f.task(t, "pr: https://github.com/o/r/pull/7")
	recordReviews(t, task, testReview{"2026-11-06 10:00", nil, nil})
	summary := filepath.Join(t.TempDir(), "summary.md")
	if err := os.WriteFile(summary, []byte("A summary.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	said := watchTerminal(t)
	err := cmdReviewSummary(f.Crew, []string{testTask, summary})
	if out := said(); err != nil || out != "posted nothing: p's REVIEW_SUMMARY is no\n" {
		t.Errorf("review-summary with REVIEW_SUMMARY=no = %v, and said %q; want it to say it posted nothing", err, out)
	}
	if comments := f.fakes.gh.Comments; len(comments) > 0 {
		t.Errorf("review-summary with REVIEW_SUMMARY=no posted %+v", comments)
	}
}

// gh gets longer for a read that pages through everything than for one
// request.
func TestGhLimitOfAPagedRead(t *testing.T) {
	if got := ghLimitOf([]string{"api", "--paginate", "repos/o/r/issues/9/comments"}); got != ghPagesLimit {
		t.Errorf("a paged read gets %s, want %s", got, ghPagesLimit)
	}
	if got := ghLimitOf([]string{"api", "repos/o/r/issues/9/comments"}); got != ghLimit {
		t.Errorf("one request gets %s, want %s", got, ghLimit)
	}
}

// GitHub's list may lag: a read returns one comment and leaves out another posted
// before it, which the next read still finds. Neither is recorded twice.
func TestFeedbackRecordsACommentTheReadBeforeLeftOut(t *testing.T) {
	h := newRoundsHistory(t)
	posted := time.Now().Add(-time.Minute)
	comment := func(id int, login string) fakeComment {
		return fakeComment{ID: id, Login: login, Collaborator: login != "me", Body: "Why?", At: posted}
	}
	// Its words link to comment 3, which doesn't put that one on record.
	quoting := comment(4, "them")
	quoting.Body = "As in [link](u3)?"
	review := func(id int, login string) fakeComment {
		cm := comment(id, login)
		cm.State = "COMMENTED"
		return cm
	}
	inline := func(id int, login string) fakeComment {
		cm := comment(id, login)
		cm.Path, cm.Line = "a.go", 1
		return cm
	}
	h.fakes.gh.Comments = []fakeComment{comment(2, "me"), quoting}
	h.run(t, "feedback", testTask)

	h.fakes.gh.Comments = []fakeComment{comment(1, "me"), comment(2, "me"), comment(3, "them"), quoting}
	h.fakes.gh.Reviews = []fakeComment{review(5, "me"), review(6, "them")}
	h.fakes.gh.Inline = []fakeComment{inline(7, "me"), inline(8, "them")}
	if said, err := h.run(t, "feedback", testTask); err != nil {
		t.Fatalf("crew feedback: %v\n%s", err, said)
	}

	for _, id := range []string{"1", "2", "5", "7"} {
		n := holding(t, h.task, func(r *Round) bool {
			return slices.ContainsFunc(r.Comments, func(cm UserComment) bool { return cm.ID == id })
		})
		if n != 1 {
			t.Errorf("comment %s is in %d rounds, want 1", id, n)
		}
	}
	if n := openCount(h.task); n != 4 {
		t.Errorf("the task has %d open questions, want 4", n)
	}
	if _, err := h.run(t, "feedback", testTask); exitCode(err) != 3 {
		t.Errorf("a third read, with nothing new, gave %v, want exit 3", err)
	}
}

// crew tick paces its reads of an unchanged PR by when the last one was, so only
// a read that was made, from where crew feedback itself starts, is noted.
func TestFeedbackNotesWhenItReadAPRsComments(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		read := func(wantExit int, args ...string) {
			t.Helper()
			time.Sleep(time.Minute)
			said, err := h.run(t, append([]string{"feedback", testTask}, args...)...)
			if exitCode(err) != wantExit {
				t.Fatalf("crew feedback %v gave %v, want exit %d\n%s", args, err, wantExit, said)
			}
		}
		noted := func(what string, want time.Time) {
			t.Helper()
			if got := h.commentsLastRead(h.task); !got.Equal(want) {
				t.Errorf("after %s the last read is at %s, want %s", what, got, want)
			}
		}

		read(3)
		noted("a read that found nothing", time.Now())
		h.fakes.gh.Comments = []fakeComment{userComment(1, "First.")}
		read(0)
		last := time.Now()
		noted("a read that recorded a comment", last)

		future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
		read(3, "--since", future)
		noted("a --since that found nothing", last)
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, userComment(2, "Second."))
		read(0, "--since", "2000-01-01T00:00:00Z")
		noted("a --since that found a comment", last)

		h.fakes.gh.Down = true
		read(1)
		noted("a read that failed", last)
	})
}

// A collaborator's comment found by reaching back, whose question's item wasn't
// written: the next read writes it, though the record is there.
func TestFeedbackFinishesALaggedCommentsQuestion(t *testing.T) {
	t.Cleanup(func() { rename = os.Rename })
	h := newRoundsHistory(t)
	posted := time.Now().Add(-time.Minute)
	mine := fakeComment{ID: 1, Login: "me", Body: "First.", At: posted}
	h.fakes.gh.Comments = []fakeComment{mine}
	h.run(t, "feedback", testTask)

	h.fakes.gh.Comments = []fakeComment{mine, {ID: 2, Login: "them", Collaborator: true, Body: "Why?", At: posted}}
	rename = func(old, new string) error {
		if new == h.task.Doc.Path {
			return errors.New("the write didn't land")
		}
		return os.Rename(old, new)
	}
	if _, err := h.run(t, "feedback", testTask); err == nil {
		t.Fatal("crew feedback wrote the task file, want that write to fail")
	}
	rename = os.Rename

	if said, err := h.run(t, "feedback", testTask); err != nil {
		t.Fatalf("crew feedback: %v\n%s", err, said)
	}

	if !strings.Contains(contents(t, h.task.Doc), "[link](u2)") {
		t.Error("Open questions lacks the collaborator's question")
	}
	if n := openCount(h.task); n != 1 {
		t.Errorf("the task has %d open questions, want 1", n)
	}
}

// crew feedback's caller learns from what it returns which rounds and questions it
// wrote, those that a stopped run had only recorded included.
func TestFeedbackReturnsTheRoundsAndQuestionsItWrote(t *testing.T) {
	mine := userComment(1, "Not this way.")
	theirs := fakeComment{ID: 2, Login: "them", Collaborator: true, Body: "Why?", At: time.Now()}
	for name, c := range map[string]struct {
		comments  []fakeComment
		stopped   bool // an earlier run recorded it, and stopped before writing it into the task
		rounds    []int
		questions []string // the comments they ask about
		exit      int
	}{
		"nothing new":              {exit: 3},
		"a round and a question":   {comments: []fakeComment{mine, theirs}, rounds: []int{1}, questions: []string{"comment 2"}},
		"a stopped run's round":    {comments: []fakeComment{mine}, stopped: true, rounds: []int{1}},
		"a stopped run's question": {comments: []fakeComment{theirs}, stopped: true, questions: []string{"comment 2"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRoundsHistory(t)
			h.fakes.gh.Comments = c.comments
			if c.stopped {
				h.stopAfterRecord(t, "feedback", testTask)
			}

			found, err := h.feedback(h.projectOf(t, h.task), h.task, "", "crew feedback", "")
			h.unlock()

			if exitCode(err) != c.exit {
				t.Fatalf("feedback gave %v, want exit %d", err, c.exit)
			}
			var rounds []int
			for _, r := range found.rounds {
				rounds = append(rounds, r.Round().Number)
			}
			var questions []string
			for _, r := range found.questions {
				questions = append(questions, r.Question().Comment)
			}
			if !slices.Equal(rounds, c.rounds) || !slices.Equal(questions, c.questions) {
				t.Errorf("feedback returned the rounds %v and questions about %q, want %v and %q", rounds, questions, c.rounds, c.questions)
			}
		})
	}
}

// openCount is how many questions on the task are open.
func openCount(t Task) int {
	open, _ := t.OpenQuestions()
	return len(open)
}
