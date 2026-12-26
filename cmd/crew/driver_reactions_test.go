package main

import (
	"slices"
	"sync"
	"testing"
	"time"
)

// watchReactions follows what the driver does in the background. The function it
// returns waits until all of it is done, then checks that the reactions crew has
// added so far are want, and no others.
func (f testCrew) watchReactions(t *testing.T) func(want ...string) {
	run := besideTheCall
	t.Cleanup(func() { besideTheCall = run })
	var working sync.WaitGroup
	besideTheCall = func(work func()) { working.Go(work) }

	return func(want ...string) {
		t.Helper()
		working.Wait()
		var got []string
		f.fakes.change(func() { got = slices.Clone(f.fakes.gh.Reactions) })
		if !slices.Equal(got, want) {
			t.Errorf("crew reacted %q, want %q", got, want)
		}
	}
}

// While a call answers two rounds, each of the user's comments in them has 👀,
// whatever its kind and though the project shows no replies on the PR. A comment
// deleted since costs the others nothing, and one by anyone else gets none, in a
// round or not.
func TestTheUsersCommentsGetEyesWhileACallAnswersThem(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.setting(t, "REPLY_TO_THREADS=no")
	wantReactions := f.watchReactions(t)
	gh := &f.fakes.gh
	gh.Login = "isaac"
	gh.Reviews = []fakeComment{{ID: 9, Login: "isaac", State: "COMMENTED"}}
	gh.Inline = []fakeComment{{ID: 5, Login: "isaac", Path: "a.go"}}
	gh.Comments = []fakeComment{{ID: 5, Login: "isaac"}, {ID: 6, Login: "kim", Collaborator: true}, {ID: 7, Login: "kim", Collaborator: true}, {ID: 10, Login: "isaac"}}
	commented(t, task, 1,
		UserComment{Kind: reviewSummary, ID: "9", State: "commented"},
		UserComment{Kind: inlineComment, ID: "5", Path: "a.go", Text: "Rename it."},
		convo("404", "Deleted since."))
	commented(t, task, 2, convo("5", "Why?"), convo("6", "Kim's."), convo("10", "And this?"))

	f.driveTurns(t, task, takingTurns(t, func() string {
		wantReactions("EYES PRR_9", "EYES PRRC_5", "EYES IC_5", "EYES IC_10")
		return asks
	}))
}

// A round recorded while a question waits gets its 👀 from the call that answers
// it, not from the one that carries on with the question's answer.
func TestARoundRecordedWhileAQuestionWaitsGetsEyesFromItsOwnCall(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.fakes.gh.Login = "isaac"
	f.fakes.gh.Comments = []fakeComment{{ID: 5, Login: "isaac"}, {ID: 7, Login: "isaac"}}
	wantReactions := f.watchReactions(t)
	sees := func(turn func() string, want ...string) func() string {
		return func() string {
			wantReactions(want...)
			return turn()
		}
	}

	// One agent for both drives, so the second resumes the session of the first.
	a := takingTurns(t,
		sees(func() string { return asks }, "EYES IC_5"),
		sees(replying("5"), "EYES IC_5", "EYES IC_5"),
		sees(replying("7"), "EYES IC_5", "EYES IC_5", "EYES IC_7"))

	commented(t, task, 1, convo("5", "Why?"))
	f.driveTurns(t, task, a)
	commented(t, task, 2, convo("7", "And this?"))
	answerOpen(t, task, "Drop it.")
	f.driveTurns(t, task, a)
	wantAnswered(t, task, []string{"5"}, []string{"7"})
}

// With GitHub out of reach, the call starts without its 👀, and the round goes on
// to its hand-over. A gh that never answers isn't waited out: each request would
// take a minute (ghLimit).
func TestACallDoesNotWaitForItsReactions(t *testing.T) {
	for name, c := range map[string]struct {
		out   func(f testCrew)
		asked func(f testCrew) bool // whether crew has asked GitHub to no avail
		want  []string
	}{
		"gh fails at once": {
			out:   func(f testCrew) { f.fakes.gh.Down = true },
			asked: func(f testCrew) bool { return slices.Contains(f.fakes.ran, "gh api user --jq .login") },
			// The hand-over needs GitHub itself, so the task waits there.
			want: []string{"answering 1", "handing-over"},
		},
		"gh never answers": {
			out:   func(f testCrew) { f.fakes.hung = [][]string{{"gh", "api"}} },
			asked: func(f testCrew) bool { return len(f.fakes.standInPids()) > 0 },
			// Only gh api hangs, so the hand-over goes through.
			want: []string{"answering 1", "handing-over", "with-user"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := withUserTask(t)
			// Replies do wait for GitHub, so they're off here.
			f.setting(t, "REPLY_TO_THREADS=no")
			f.fakes.gh.Login = "isaac"
			f.fakes.gh.Comments = []fakeComment{{ID: 5, Login: "isaac"}}
			commented(t, task, 1, convo("5", "Why?"))
			c.out(f)
			began := time.Now()
			f.driveTurns(t, task, takingTurns(t, func() string {
				waitUntil(t, "crew asked GitHub", func() (asked bool) {
					f.fakes.change(func() { asked = c.asked(f) })
					return asked
				})
				return replying("5")()
			}))
			if took := time.Since(began); took >= ghLimit.after {
				t.Errorf("the round took %s, so it waited out a request to GitHub", took)
			}
			wantSteps(t, task, c.want...)
		})
	}
}

// A comment that asked for a review gets its 👀 and its 🚀 from the review it
// asked for. crew review has no comment to react to.
func TestACommentThatAskedForAReviewGetsBothReactions(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.fakes.onSleep = time.Sleep // the reviewer's call waits its turn at the ledger lock
	nothingLeftRunning(t)
	f.setting(t, "CODEX_REVIEW=no")
	f.fakes.gh.Login = "isaac"
	f.fakes.gh.Comments = []fakeComment{{ID: 8, Login: "isaac"}, {ID: 9, Login: "isaac"}}
	recordRounds(t, task,
		testRound{"2026-12-20 16:00", Round{Number: 1, ReviewRequests: []string{"comment 8"}}},
		testRound{"2026-12-20 16:10", Round{Number: 2, ReviewRequests: []string{"crew review", "comment 9"}}})
	wantReactions := f.watchReactions(t)
	a := takingTurns(t, func() string {
		wantReactions("EYES IC_8", "ROCKET IC_8", "EYES IC_9", "ROCKET IC_9")
		return claudeReports()
	})
	if err := f.drive(task, a, stepPrompt); err != nil {
		t.Fatal(err)
	}
	wantSteps(t, task, "reviewing 2", "handing-over", "with-user")
}
