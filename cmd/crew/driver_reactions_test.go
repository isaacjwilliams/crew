package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// waitUntil waits until done, for up to 10 seconds, asking with the fakes
// locked. It fails t when it gives up, saying what it waited for.
func (f testCrew) waitUntil(t *testing.T, what string, done func() bool) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		ok := false
		f.fakes.change(func() { ok = done() })
		if ok {
			return
		}
	}
	t.Errorf("10 seconds on, still waiting for %s", what)
}

// wantReactions waits until crew has added as many reactions as want, and
// checks that they are want.
func (f testCrew) wantReactions(t *testing.T, want ...string) {
	t.Helper()
	var got []string
	f.waitUntil(t, strings.Join(want, ", "), func() bool {
		got = slices.Clone(f.fakes.gh.Reactions)
		return len(got) >= len(want)
	})
	if !slices.Equal(got, want) {
		t.Errorf("crew reacted %q, want %q", got, want)
	}
}

// While a call answers two rounds, each of the user's comments in them has 👀,
// whatever its kind and though the project shows no replies on the PR. A comment
// deleted since costs the others nothing, and one by anyone else gets none, in a
// round or not.
func TestTheUsersCommentsGetEyesWhileACallAnswersThem(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.setting(t, "REPLY_TO_THREADS=no")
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
		f.wantReactions(t, "EYES PRR_9", "EYES PRRC_5", "EYES IC_5", "EYES IC_10")
		return asks
	}))
}

// A round recorded while a question waits gets its 👀 from the call that answers
// it, not from the one that carries on with the question's answer.
func TestARoundRecordedWhileAQuestionWaitsGetsEyesFromItsOwnCall(t *testing.T) {
	f, task, _ := withUserTask(t)
	f.fakes.gh.Login = "isaac"
	f.fakes.gh.Comments = []fakeComment{{ID: 5, Login: "isaac"}, {ID: 7, Login: "isaac"}}
	sees := func(turn func() string, want ...string) func() string {
		return func() string {
			f.wantReactions(t, want...)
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
func TestACallWaitsForNoReaction(t *testing.T) {
	for name, c := range map[string]struct {
		out   func(f testCrew)
		asked func(f testCrew) bool // whether crew has asked GitHub to no avail
		want  []string
	}{
		"gh fails at once": {
			out:   func(f testCrew) { f.fakes.gh.Down = true },
			asked: func(f testCrew) bool { return slices.Contains(f.fakes.ran, "gh api user --jq .login") },
			want:  []string{"answering 1", "handing-over"}, // which needs GitHub itself
		},
		"gh never answers": {
			out:   func(f testCrew) { f.fakes.hung = [][]string{{"gh", "api"}} },
			asked: func(f testCrew) bool { return len(f.fakes.standInPids()) > 0 },
			want:  []string{"answering 1", "handing-over", "with-user"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := withUserTask(t)
			f.fakes.gh.Login = "isaac"
			f.fakes.gh.Comments = []fakeComment{{ID: 5, Login: "isaac"}}
			commented(t, task, 1, convo("5", "Why?"))
			c.out(f)
			began := time.Now()
			f.driveTurns(t, task, takingTurns(t, func() string {
				f.waitUntil(t, "crew to ask GitHub", func() bool { return c.asked(f) })
				return replying("5")()
			}))
			if took := time.Since(began); took >= ghLimit.after {
				t.Errorf("the round took %s, so it waited out a request to GitHub", took)
			}
			wantSteps(t, task, c.want...)
			f.wantReactions(t)
		})
	}
}
