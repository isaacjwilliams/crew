package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// withUserTask is prTask's, handed over and waiting on the user.
func withUserTask(t *testing.T) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	if err := task.InsertBefore("## Log", roundsHeading+"\n"); err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.WithUser{})
	return f, task, gitRepo{t, f.worktree()}
}

// commented records a round of the user's comments.
func commented(t *testing.T, task Task, number int, comments ...UserComment) {
	t.Helper()
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: number, Comments: comments}})
}

// repliesTo are replies to the conversation comments with these IDs.
func repliesTo(ids ...string) []worker.Reply {
	replies := []worker.Reply{} // a return's list, never null
	for _, id := range ids {
		replies = append(replies, worker.Reply{Comment: "comment " + id, Text: "Done for " + id + "."})
	}
	return replies
}

// replying is a turn that returns replies to the conversation comments with
// these IDs.
func replying(ids ...string) func() string {
	return func() string { return returning(worker.Answered{Replies: repliesTo(ids...)}) }
}

// The call is told each comment's name, which tells apart two that share an ID,
// and the comment as its round lists it. A note the lead passed on has no name to
// reply to.
func TestCommentsTold(t *testing.T) {
	task := newTestCrew(t, "git").task(t)
	if got, err := commentsTold(task); got != "None." || err != nil {
		t.Errorf("with no comments in hand, the call is told %q, %v; want None.", got, err)
	}
	commented(t, task, 1,
		UserComment{Kind: reviewSummary, ID: "9", State: "approved"},
		UserComment{Kind: inlineComment, ID: "9", Path: "a.go", Line: 3, URL: "u9", Text: "Rename it.\nIt's vague."},
		UserComment{Kind: inlineComment, ID: "11", Path: "a.go", Line: 3, Thread: "9", URL: "u11", Text: "Or drop it."},
		convo("10", "Why?"),
		UserComment{Kind: passedOn, ID: "1", Text: "Ship it soon."})
	add(t, task, Record{Payload: &Stepped{Step: "answering", Move: "Comments", Round: 1}})

	got, err := commentsTold(task)
	if err != nil {
		t.Fatal(err)
	}
	want := "- `review 9`: review 9 (approved)\n" +
		"- `inline comment 9`: `a.go:3` — comment 9 — [link](u9)\n  > Rename it.\n  > It's vague.\n" +
		"- `inline comment 11`: `a.go:3` — comment 11 (in thread 9) — [link](u11)\n  > Or drop it.\n" +
		"- `comment 10`: comment 10 — [link](u10)\n  > Why?\n" +
		"- note 1 — not on GitHub, so there's nothing to react or reply to\n  > Ship it soon."
	if got != want {
		t.Errorf("the call is told\n%s\nwant\n%s", got, want)
	}
}

// crew reacts 👀 as the call starts, so the prompt takes that off the worker, whose
// profile asks for it.
func TestTheAnsweringPromptLeavesEyesToCrew(t *testing.T) {
	f := newTestCrew(t, "git")
	prompt := f.stepPrompt(t, f.task(t), worker.Answering{})
	for _, want := range []string{"It reacts 👀 to the comments below", "don't react 👀 yourself"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("Answering's prompt lacks %q", want)
		}
	}
}

// Every comment gets a reply, even when the project shows none on the PR. The
// call is told the comment as the user wrote it, a {{TASK}} in it included. A
// return that's refused runs the call again, told why, and the replies crew takes
// are on record.
func TestARoundOfCommentsRunsACallUntilEachIsAnswered(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.setting(t, "REPLY_TO_THREADS=no")
	commented(t, task, 1, convo("5", "Rename {{TASK}}."), convo("6", "Why?"))

	calls := f.driveTurns(t, task, takingTurns(t, replying("5"), replying("5", "6")))

	if len(calls) != 2 {
		t.Fatalf("crew made %d calls, want 2", len(calls))
	}
	if want := "> Rename {{TASK}}."; !strings.Contains(calls[0].Prompt, want) {
		t.Errorf("the call is told\n%s\nwant it to hold %q", calls[0].Prompt, want)
	}
	if want := "it has no reply to comment 6"; !strings.Contains(calls[1].Prompt, want) {
		t.Errorf("the next call is told\n%s\nwant it to hold %q", calls[1].Prompt, want)
	}
	wantAnswered(t, task, []string{"5", "6"})
}

// wantAnswered checks the replies on record: those of each call of Answering
// whose return crew took, by the comments' IDs.
func wantAnswered(t *testing.T, task Task, want ...[]string) {
	t.Helper()
	var got [][]worker.Reply
	for _, end := range endsOf(t, task, worker.Answering{}) {
		if end.Outcome != callReturned {
			continue
		}
		ret, err := worker.ParseReturn[worker.Answered](end.Result)
		if err != nil {
			t.Fatal(err)
		}
		if ret.Result != nil {
			got = append(got, ret.Result.Replies)
		}
	}
	var replies [][]worker.Reply
	for _, ids := range want {
		replies = append(replies, repliesTo(ids...))
	}
	if !reflect.DeepEqual(got, replies) {
		t.Errorf("the replies on record are %+v, want %+v", got, replies)
	}
}

// The comments in hand are a conversation comment and an inline one that share
// an ID, and a note the lead passed on, which needs no reply. Findings 1.1 and 1.2 are left for the user, who decided 1.2, and 2.1 repeats it.
func TestCheckAnswered(t *testing.T) {
	decided := leftForUser("a race")
	decided.decision = "take it"
	inline := worker.Reply{Comment: "inline comment 5", Text: "Renamed."}
	both := append(repliesTo("5"), inline)
	for name, c := range map[string]struct {
		result worker.Answered
		whys   []string
	}{
		"a reply to each":        {worker.Answered{Replies: both}, nil},
		"none":                   {worker.Answered{}, []string{"it has no reply to comment 5", "it has no reply to inline comment 5"}},
		"one, to the ID of both": {worker.Answered{Replies: repliesTo("5")}, []string{"it has no reply to inline comment 5"}},
		"two to one comment":     {worker.Answered{Replies: append(repliesTo("5"), both...)}, []string{"it replies to comment 5 more than once"}},
		"one to another comment": {worker.Answered{Replies: append(repliesTo("99"), both...)},
			[]string{`it replies to "comment 99", which isn't the name of a comment that needs a reply`}},
		"one to words a lead passed on": {worker.Answered{Replies: append([]worker.Reply{{Comment: "note 1", Text: "Done."}}, both...)},
			[]string{`it replies to "note 1", which isn't the name of a comment that needs a reply`}},
		"an empty one": {worker.Answered{Replies: []worker.Reply{{Comment: "comment 5", Text: " "}, inline}},
			[]string{"its reply to comment 5 is empty (text)"}},
		"a decision crew can't record": {worker.Answered{Replies: both, Decided: deciding(" ", "1.1")},
			[]string{"its decision on finding 1.1 is empty (decision)"}},
		"a decision taken back": {worker.Answered{Replies: both, Decided: []worker.Decided{{Finding: "2.1", Undone: true}}}, nil},
		"a decision taken back from a defect with none": {worker.Answered{Replies: both, Decided: []worker.Decided{{Finding: "1.1", Undone: true}}},
			[]string{"it takes back the decision on finding 1.1, which has none"}},
		"a check to run again": {worker.Answered{Replies: both, CheckAgain: []int{1}}, nil},
		"a check with no evidence to run again": {worker.Answered{Replies: both, CheckAgain: []int{2}},
			[]string{"it asks for the check of criterion 2 to run again, which has no evidence recorded (check_again)"}},
	} {
		t.Run(name, func(t *testing.T) {
			var records testRecords
			records.raised(t, []testFinding{leftForUser("a leak"), decided}, []testFinding{stillOpen("1.2")})
			records = append(records,
				Record{Payload: &CriterionEvidence{Criterion: 1, Ran: true, Shows: "ok"}},
				Record{Payload: &Round{Number: 1, Comments: []UserComment{convo("5", "Why?"), {Kind: inlineComment, ID: "5", Path: "a.go", Text: "Rename it."}, {Kind: passedOn, ID: "1", Text: "Ship it soon."}}}},
				Record{Payload: &Stepped{Step: "answering", Move: "Comments", Round: 1}})
			wantRefusal(t, checkAnswered(driver{}, records, c.result), c.whys...)
		})
	}
}

// A round that changed the branch reaches the user once its evidence is gathered
// on the new head, and one that didn't at once. Neither gets an automated review.
func TestAnAnsweredRoundGoesBackToTheUser(t *testing.T) {
	for name, c := range map[string]struct {
		commits bool
		calls   int
		want    []string
	}{
		"with a commit": {true, 2, []string{"answering 1", "handing-over", "gathering-evidence", "handing-over", "with-user"}},
		"without one":   {false, 1, []string{"answering 1", "handing-over", "with-user"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := withUserTask(t)
			f.set(t, task, "auto_review", "2")
			add(t, task, Record{Payload: &AutomatedReview{Number: 1, Reviewers: []string{reviewerClaude}}})
			commented(t, task, 1, convo("5", "Rename it."))
			head := ""
			calls := f.driveTurns(t, task, takingTurns(t, func() string {
				if c.commits {
					head = wt.commit("Rename it", "b.go", "package a\n")
				}
				return replying("5")()
			}, func() string { return gathers(checked(head))() }))

			if len(calls) != c.calls {
				t.Errorf("crew made %d calls, want %d", len(calls), c.calls)
			}
			wantSteps(t, task, c.want...)
		})
	}
}

// A comment on the PR's description is settled by a new body.
func TestAnAnsweredRoundGivesThePRANewBody(t *testing.T) {
	f, task, _ := withUserTask(t)
	commented(t, task, 1, convo("5", "Say how many rows a page has."))

	f.driveTurns(t, task, takingTurns(t, func() string {
		return returning(worker.Answered{Replies: repliesTo("5"), PRBody: newBody})
	}))

	wantSteps(t, task, "answering 1", "handing-over", "with-user")
	wantPRBody(t, task, newBody)
}

// wantSteps checks the steps the task has come to since it was with the user,
// each with the round its move took up.
func wantSteps(t *testing.T, task Task, want ...string) {
	t.Helper()
	wantStepsAfter(t, task, 1, want...)
}

// wantStepsAfter checks the steps the task has come to after its first n.
func wantStepsAfter(t *testing.T, task Task, n int, want ...string) {
	t.Helper()
	var got []string
	for _, r := range steppedInOrder(recordsAfter(t, task, 0))[n:] {
		at := r.Stepped().Step
		if n := r.Stepped().Round; n != 0 {
			at += fmt.Sprintf(" %d", n)
		}
		got = append(got, at)
	}
	if !slices.Equal(got, want) {
		t.Errorf("the task came to %q, want %q", got, want)
	}
}

// Each round of comments is answered by one call. Those that wait together share
// one, and one that comes while they're answered waits for the next.
func TestEachRoundOfCommentsIsAnsweredOnce(t *testing.T) {
	five, six, seven := convo("5", "Why?"), convo("6", "Rename it."), convo("7", "And this?")
	oneRound := []string{"answering 1", "handing-over", "with-user"}

	t.Run("two while the user has the task, with a conflict between", func(t *testing.T) {
		f, task, _ := withUserTask(t)
		commented(t, task, 1, five)
		recordRounds(t, task, testRound{"2026-12-20 16:30", Round{Number: 2, Conflict: BaseConflict{Base: "main", At: "abc1234"}}})
		commented(t, task, 3, six)
		f.driveTurns(t, task, takingTurns(t, replying("5", "6")))
		wantAnswered(t, task, []string{"5", "6"})
		wantSteps(t, task, "merging-base 2", "handing-over", "with-user", "answering 3", "handing-over", "with-user")
	})
	t.Run("one during the call", func(t *testing.T) {
		f, task, _ := withUserTask(t)
		commented(t, task, 1, five)
		f.driveTurns(t, task, takingTurns(t, func() string {
			commented(t, task, 2, six)
			return replying("5")()
		}, replying("6")))
		wantAnswered(t, task, []string{"5"}, []string{"6"})
		wantSteps(t, task, append(oneRound, "answering 2", "handing-over", "with-user")...)
	})
	t.Run("one while a question waits", func(t *testing.T) {
		f, task, _ := withUserTask(t)
		commented(t, task, 1, five, six)
		asking := func() string { return asks }
		f.driveTurns(t, task, takingTurns(t, asking))
		commented(t, task, 2, seven)
		answerOpen(t, task, "Drop it.")
		f.driveTurns(t, task, takingTurns(t, replying("5", "6"), replying("7")))
		wantAnswered(t, task, []string{"5", "6"}, []string{"7"})
		wantSteps(t, task, "answering 1", "blocked", "answering", "handing-over", "with-user", "answering 2", "handing-over", "with-user")
	})
}

// A driver writes the rounds that the one before it recorded but couldn't write into the
// task file, also for a task with no PR, which crew feedback refuses.
func TestADriverWritesTheRoundsLeftUnwritten(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.set(t, task, "pr", "", "pr_mode", "none")
	note := add(t, task, Record{Payload: &FollowedUp{Note: testNote}})
	add(t, task, Record{Payload: &Round{Number: 1, Notes: []string{note.ID}}})
	add(t, task, Record{Payload: &Stepped{Step: "answering", Move: "Comments", Round: 1}})
	f.driveTurns(t, task, takingTurns(t, replying()))
	if text := contents(t, task.Doc); strings.Count(text, "### Round 1 ") != 1 {
		t.Errorf("the task file holds\n%s\nwant round 1 in it, once", text)
	}
}

// noteTo sends the task's worker words as crew followup does, or with crew send-back
// when sentBack.
func (f testCrew) noteTo(t *testing.T, task Task, sentBack bool, words string) {
	t.Helper()
	if !sentBack {
		wantSaid(t, f.steerNow(task, watched(t), doNote, words), "the note goes to "+task.ID()+"'s worker now")
		return
	}
	crewPrints(t, f.Crew, "send-back", testTask, words)
}

// A note to a task that's handed over, the lead's own or the user's words sent back
// through the lead, starts a driver at once. One call answers it, with nothing on
// GitHub, and the task is handed over again: once its evidence is gathered on the new
// head when the call committed something. The next driver has nothing to do.
func TestANoteToAHandedOverTaskIsAnsweredInARound(t *testing.T) {
	for name, c := range map[string]struct {
		sentBack, commits, noPR bool
		steps                   []string
	}{
		"the lead's own":                {steps: []string{"answering 1", "handing-over", "with-user"}},
		"the lead's own, with a commit": {commits: true, steps: []string{"answering 1", "handing-over", "gathering-evidence", "handing-over", "with-user"}},
		"the lead's own, with no PR":    {noPR: true, steps: []string{"answering 1", "handing-over", "with-user"}},
		"sent back":                     {sentBack: true, steps: []string{"answering 1", "handing-over", "with-user"}},
		"sent back, with a commit":      {sentBack: true, commits: true, steps: []string{"answering 1", "handing-over", "gathering-evidence", "handing-over", "with-user"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := withUserTask(t)
			if c.noPR {
				f.set(t, task, "pr", "", "pr_mode", "none")
			}
			wantReactions, started := f.watchReactions(t), recordSteps(t)
			f.fakes.gh.Login = "isaac"
			f.fakes.ran = nil

			f.noteTo(t, task, c.sentBack, testNote)
			waitUntil(t, "the note started a driver", func() bool { return slices.Contains(started(), "drive "+task.Path) })
			a := takingTurns(t, func() string {
				if c.commits {
					wt.commit("Mind the gap", "b.go", "package a\n")
				}
				return replying()()
			}, func() string { return gathers(checked(wt.git("rev-parse", "HEAD")))() })
			f.driveTurns(t, task, a)
			calls := len(a.started)
			f.driveTurns(t, task, a)

			if len(a.started) != calls {
				t.Errorf("the next driver made %d more call(s), want none", len(a.started)-calls)
			}
			if prompt := a.started[0].Prompt; strings.Count(prompt, testNote) != 1 {
				t.Errorf("the call is told the note %d times, want once:\n%s", strings.Count(prompt, testNote), prompt)
			}
			wantAnswered(t, task, []string{})
			wantSteps(t, task, c.steps...)
			wantReactions()
			if got := f.fakes.gh.Comments; len(got) != 0 {
				t.Errorf("the PR holds the comments %+v, want none", got)
			}
			if c.noPR {
				for _, ran := range f.fakes.ran {
					if strings.HasPrefix(ran, "gh ") {
						t.Errorf("crew ran %q for a task with no PR", ran)
					}
				}
			}
		})
	}
}

// A note that waits beside the user's comments is answered by the same call as they
// are. They get their replies and reactions, and it gets none.
func TestANoteBesideCommentsIsAnsweredInTheirCall(t *testing.T) {
	for name, sentBack := range map[string]bool{"the lead's own": false, "sent back": true} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := commentedPR(t)
			wantReactions := f.watchReactions(t)
			recordSteps(t)
			f.noteTo(t, task, sentBack, testNote)
			a := takingTurns(t, returningAnswers)
			f.driveTurns(t, task, a)
			f.driveTurns(t, task, a)

			if len(a.started) != 1 || !strings.Contains(a.started[0].Prompt, testNote) || !strings.Contains(a.started[0].Prompt, "Rename it.") {
				t.Errorf("crew made the calls %+v, want one, told the note and the comments", a.started)
			}
			wantSteps(t, task, "answering 2", "handing-over", "with-user")
			f.wantPosted(t, allPosted...)
			wantReactions("EYES PRR_7", "EYES PRRC_9", "EYES PRRC_11", "EYES IC_10")
		})
	}
}

// crew show gives what the worker said of each comment a call answered, under
// the comment in its round, whatever its kind and though the call answered two
// rounds. A question answers nothing. The last answers show though the task hasn't
// moved on, as when work on GitHub holds it up.
func TestCrewShowGivesTheAnswerToEachComment(t *testing.T) {
	task := learnTask(t, "# A\n\n## Review rounds\n\n## Log\n")
	commented(t, task, 1,
		UserComment{Kind: reviewSummary, ID: "9", State: "changes_requested", Text: "Two names."},
		UserComment{Kind: inlineComment, ID: "5", Path: "a.go", Line: 3, Text: "Rename it."})
	commented(t, task, 2, convo("5", "Why?"))
	answeringEnded(t, task, 1, CallEnded{Outcome: callReturned, Result: json.RawMessage(asks)})
	commented(t, task, 3, convo("7", "And this?"))
	answeringEnded(t, task, 1, CallEnded{Outcome: callReturned, Result: json.RawMessage(returning(worker.Answered{Replies: []worker.Reply{
		{Comment: "review 9", Text: "Renamed both."},
		{Comment: "inline comment 5", Text: "Renamed in abc1234.\n\nThe test too."},
		{Comment: "comment 5", Text: "Nothing changed: the API needs it."}}}))})

	rounds := "- Round 1, 2026-12-20 16:00: the user's feedback\n" +
		"  - review 9 (changes requested)\n    > Two names.\n" +
		"    - the worker's answer:\n      > Renamed both.\n" +
		"  - inline comment 5 on `a.go:3`\n    > Rename it.\n" +
		"    - the worker's answer:\n      > Renamed in abc1234.\n      >\n      > The test too.\n" +
		"- Round 2, 2026-12-20 16:00: the user's feedback\n" +
		"  - conversation comment 5\n    > Why?\n" +
		"    - the worker's answer:\n      > Nothing changed: the API needs it.\n" +
		"- Round 3, 2026-12-20 16:00: the user's feedback\n" +
		"  - conversation comment 7\n    > And this?\n"
	wantShown(t, task, rounds+"\n")

	answeringEnded(t, task, 3, CallEnded{Outcome: callReturned, Result: json.RawMessage(replying("7")())})
	wantShown(t, task, rounds+"    - the worker's answer:\n      > Done for 7.\n")
}

// What a call returned to the driver is what crew show gives.
func TestCrewShowGivesTheAnswerOfADrivenCall(t *testing.T) {
	f, task, _ := withUserTask(t)
	commented(t, task, 1, convo("5", "Why?"))
	f.driveTurns(t, task, takingTurns(t, replying("5")))
	wantShown(t, task, "    > Why?\n    - the worker's answer:\n      > Done for 5.\n")
}

// The commits that settled a comment show under its answer, as they do in the
// reply on the PR.
func TestCrewShowNamesTheCommitsThatSettledAComment(t *testing.T) {
	task := learnTask(t, "# A\n\n## Review rounds\n\n## Log\n")
	commented(t, task, 1, convo("5", "Rename it."))
	answeringEnded(t, task, 1, CallEnded{Outcome: callReturned, Result: json.RawMessage(returning(worker.Answered{Replies: []worker.Reply{
		{Comment: "comment 5", Text: "Renamed.", Commits: []worker.Commit{"abc1234", "def5678"}}}}))})

	wantShown(t, task, "    - the worker's answer:\n      > Renamed.\n      >\n      > Changed in abc1234, def5678.\n")
}

// answeringEnded records a call that answers from the round on, and how it ended.
func answeringEnded(t *testing.T, task Task, round int, ended CallEnded) {
	t.Helper()
	head := strings.Repeat("a", 40)
	step := add(t, task, Record{Payload: &Stepped{Step: "answering", Move: "Comments", Round: round}})
	call := add(t, task, Record{Payload: &Called{Step: step.ID, Role: "implementer", Session: "s", Fresh: true, Worker: true, Host: "here", Head: head}})
	ended.Call, ended.Turns, ended.Exited, ended.Head = call.ID, 1, true, head
	add(t, task, Record{Payload: &ended})
}

// wantShown checks that crew show prints want of the task.
func wantShown(t *testing.T, task Task, want string) {
	t.Helper()
	if got, err := shownTask(task.Path); err != nil || !strings.Contains(got, want) {
		t.Errorf("crew show prints\n%s (%v)\nwant it to hold\n%s", got, err, want)
	}
}
