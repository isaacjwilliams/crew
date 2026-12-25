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
	f.enter(t, task, worker.WithUser{})
	return f, task, gitRepo{t, f.worktree()}
}

// commented records a round of the user's comments.
func commented(t *testing.T, task Task, number int, comments ...UserComment) {
	t.Helper()
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: number, Comments: comments}})
}

// repliesTo are replies to the comments with these IDs.
func repliesTo(ids ...string) (replies []worker.Reply) {
	for _, id := range ids {
		replies = append(replies, worker.Reply{Comment: id, Text: "Done for " + id + "."})
	}
	return replies
}

// replying is a turn that returns replies to the comments with these IDs.
func replying(ids ...string) func() string {
	return func() string { return returning(worker.Answered{Replies: repliesTo(ids...)}) }
}

// Every kind of comment on the PR gets a reply, whether or not the project shows
// replies there. The call is given each comment. A return that leaves one out,
// or answers another, is refused, and the next call's replies are on record.
func TestEachCommentOfARoundIsAnswered(t *testing.T) {
	inline := func(id, thread string) UserComment {
		return UserComment{Kind: inlineComment, ID: id, Path: "a.go", Line: 3, Thread: thread, URL: "u" + id, Text: "Rename {{TASK}}.\nIt's vague."}
	}
	const inlineText = "\n  > Rename {{TASK}}.\n  > It's vague."
	for name, c := range map[string]struct {
		comments []UserComment
		told     string
		leftOut  string // the last comment, as the refusal names it
	}{
		"an inline comment": {[]UserComment{inline("9", "")},
			"- `a.go:3` — comment 9 — [link](u9)" + inlineText, "inline comment 9 on `a.go:3`"},
		"two in one thread": {[]UserComment{inline("9", ""), inline("11", "9")},
			"- `a.go:3` — comment 9 — [link](u9)" + inlineText + "\n- `a.go:3` — comment 11 (in thread 9) — [link](u11)" + inlineText, "inline comment 11 on `a.go:3`"},
		"a conversation comment": {[]UserComment{convo("10", "Why?")},
			"- comment 10 — [link](u10)\n  > Why?", "conversation comment 10"},
		"a review with no text": {[]UserComment{{Kind: reviewSummary, ID: "7", State: "approved"}},
			"- review 7 (approved)", "review 7 (approved)"},
	} {
		for _, shown := range []string{"yes", "no"} {
			t.Run(name+", REPLY_TO_THREADS="+shown, func(t *testing.T) {
				f, task, _ := withUserTask(t)
				f.setting(t, "REPLY_TO_THREADS="+shown)
				commented(t, task, 1, c.comments...)
				var ids []string
				for _, cm := range c.comments {
					ids = append(ids, cm.ID)
				}

				calls := f.driveTurns(t, task, takingTurns(t, replying(append(slices.Clone(ids[:len(ids)-1]), "99")...), replying(ids...)))

				if len(calls) != 2 {
					t.Fatalf("crew made %d calls, want 2", len(calls))
				}
				if want := "each with its ID:\n\n" + c.told + "\n\n"; !strings.Contains(calls[0].Prompt, want) {
					t.Errorf("the call is told\n%s\nwant it to hold\n%s", calls[0].Prompt, want)
				}
				for _, why := range []string{`it replies to "99", which isn't the ID of a comment this step was given`, "it has no reply to " + c.leftOut} {
					if !strings.Contains(calls[1].Prompt, why) {
						t.Errorf("the next call is told\n%s\nwant it to hold\n%s", calls[1].Prompt, why)
					}
				}
				wantAnswered(t, task, ids)
			})
		}
	}
}

// wantAnswered checks the replies on record: those of each call of Answering
// whose return crew took, by the comments' IDs.
func wantAnswered(t *testing.T, task Task, want ...[]string) {
	t.Helper()
	var got [][]worker.Reply
	for _, end := range endsOf(t, task, worker.Answering{}) {
		var ret worker.Return[worker.Answered]
		if end.Outcome != callReturned {
			continue
		}
		if err := json.Unmarshal(end.Result, &ret); err != nil {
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

func TestCheckAnswered(t *testing.T) {
	for name, c := range map[string]struct {
		result worker.Answered
		whys   []string
	}{
		"a reply to each":    {worker.Answered{Replies: repliesTo("6", "5")}, nil},
		"none":               {worker.Answered{}, []string{"it has no reply to conversation comment 5", "it has no reply to conversation comment 6"}},
		"two to one comment": {worker.Answered{Replies: repliesTo("5", "6", "5")}, []string{"it replies to comment 5 more than once"}},
		"an empty one": {worker.Answered{Replies: []worker.Reply{{Comment: "5", Text: " "}, {Comment: "6", Text: "Done."}}},
			[]string{"its reply to comment 5 is empty (text)"}},
		"a decision on a finding": {worker.Answered{Replies: repliesTo("5", "6"), Decided: []worker.Decided{{Finding: "1.2", Decision: "take it"}}},
			[]string{"it sets decided, which crew does nothing with yet. Record the user's decision with crew user-decided, and leave decided out"}},
		"a split": {worker.Answered{Replies: repliesTo("5", "6"), Split: &worker.SplitPlan{}},
			[]string{"it sets split or split_chosen, which crew does nothing with yet. Return a question about the split instead"}},
		"a split chosen": {worker.Answered{Replies: repliesTo("5", "6"), SplitChosen: true},
			[]string{"it sets split or split_chosen, which crew does nothing with yet. Return a question about the split instead"}},
	} {
		t.Run(name, func(t *testing.T) {
			records := []Record{
				{Payload: &Round{Number: 1, Comments: []UserComment{convo("5", "Why?"), convo("6", "Rename it.")}}},
				{Payload: &Stepped{Step: "answering", Move: "Comments", Round: 1}},
			}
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

// wantSteps checks the steps the task has come to since it was with the user,
// each with the round its move took up.
func wantSteps(t *testing.T, task Task, want ...string) {
	t.Helper()
	var got []string
	for _, r := range steppedInOrder(recordsAfter(t, task, 0))[1:] {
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
	redCI := func(t *testing.T, task Task, number int) {
		recordRounds(t, task, testRound{"2026-12-20 16:30", Round{Number: number, RedCI: RedCI{Head: "aaa1111", Checks: []string{"test"}}}})
	}
	oneRound := []string{"answering 1", "handing-over", "with-user"}

	t.Run("two while the user has the task", func(t *testing.T) {
		f, task, _ := withUserTask(t)
		commented(t, task, 1, five)
		commented(t, task, 2, six)
		f.driveTurns(t, task, takingTurns(t, replying("5", "6")))
		wantAnswered(t, task, []string{"5", "6"})
		wantSteps(t, task, "answering 2", "handing-over", "with-user")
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
	t.Run("two on either side of red CI", func(t *testing.T) {
		f, task, _ := withUserTask(t)
		commented(t, task, 1, five)
		redCI(t, task, 2)
		commented(t, task, 3, six)
		f.driveTurns(t, task, takingTurns(t, replying("5", "6")))
		wantAnswered(t, task, []string{"5", "6"})
		if got := lastPending(recordsAfter(t, task, 0), worker.FixingCI{}); got != 2 {
			t.Errorf("the round pending for red CI is %d, want 2", got)
		}
	})
}

// crew has no way to answer a note the lead passed on yet, so it makes no call
// for a round that holds one, and says so.
func TestARoundWithALeadsNoteIsNotAnsweredYet(t *testing.T) {
	f, task, _ := withUserTask(t)
	commented(t, task, 1, convo("5", "Why?"), UserComment{Kind: leadNote, ID: "1", Text: "Ship it soon."})
	a := takingTurns(t, replying("5"))
	err := f.drive(task, a, stepPrompt)
	if want := "can't run " + testTask + "'s step answering yet for a round that holds a note the lead passed on"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("the driver says %v, want it to hold %q", err, want)
	}
	if len(a.started) != 0 {
		t.Errorf("crew made the calls %+v, want none", a.started)
	}
}
