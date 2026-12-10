package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// roundComments names the comments each of the task's rounds holds, in round
// order: "1: comment 100, note 1".
func roundComments(t *testing.T, task Task) []string {
	t.Helper()
	var rounds []string
	for _, r := range roundRecords(t, task) {
		var keys []string
		for _, cm := range r.Round().Comments {
			keys = append(keys, cm.key())
		}
		rounds = append(rounds, fmt.Sprintf("%d: %s", r.Round().Number, strings.Join(keys, ", ")))
	}
	return rounds
}

// The user's words, sent back through a lead, are a note in a review round,
// beside the comment they made on the PR in the same sitting, and the worker
// is sent the round at once. The round's item tells the worker the note isn't
// on GitHub, and the prompt asks it to reply only to the GitHub comments.
func TestSendBackPassesTheUsersWordsOnInARound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		h.setting(t, "REPLY_TO_THREADS=yes")
		h.workers("done", false)
		h.resumable(t, h.task)
		time.Sleep(time.Minute)
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, userComment(100, "Rename `f`."))

		h.mustRun(t, "send-back", testTask, "Keep the cutover dates.\nThe old ones still apply.")

		if got, want := roundComments(t, h.task), []string{"1: comment 100, note 1"}; !slices.Equal(got, want) {
			t.Errorf("the rounds hold %q, want %q", got, want)
		}
		if by := roundsBy(t, h.task); !slices.Equal(by, []string{"1 by crew send-back"}) {
			t.Errorf("the rounds were recorded %q, want by crew send-back", by)
		}
		item := "**Passed on by the lead**\n- [ ] note 1 — not on GitHub, so there's nothing to react or reply to\n" +
			"  > Keep the cutover dates.\n  > The old ones still apply."
		if text := h.task.Section("## Review rounds"); !strings.Contains(text, item) {
			t.Errorf("round 1 reads\n%s\nwant it to hold\n%s", text, item)
		}
		prompt := h.lastPrompt(t)
		for _, want := range []string{"New review feedback is in round 1 under '## Review rounds'", "Reply to each GitHub comment in those rounds with `crew reply`."} {
			if !strings.Contains(prompt, want) {
				t.Errorf("the worker was sent %q, want %q in it", prompt, want)
			}
		}
		if h.task.Status() != AddressingFeedback || h.task.Get("last_round_sent") != "1" {
			t.Errorf("the task is %s with last_round_sent %q, want addressing-feedback and 1", h.task.Status(), h.task.Get("last_round_sent"))
		}
	})
}

// A comment the user makes on the PR after a send-back reaches a round of its
// own, and so does the next send-back, whose note is the task's second. While
// the worker is busy, crew send-back leaves its round for crew tick.
func TestRoundsAfterASendBackHoldOnlyWhatsNew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRoundsHistory(t)
		said := h.mustRun(t, "send-back", testTask, "Keep the cutover dates.")
		if want := "round 1 passes your words on; crew tick sends it once worker w1 is free"; !strings.Contains(said, want) {
			t.Errorf("crew send-back said %q, want %q", said, want)
		}

		time.Sleep(time.Minute)
		h.fakes.gh.Comments = append(h.fakes.gh.Comments, userComment(101, "Name it for the domain."))
		h.round(t, "feedback", testTask)
		time.Sleep(time.Minute)
		h.round(t, "send-back", testTask, "Split the migration out.")

		want := []string{"1: note 1", "2: comment 101", "3: note 2"}
		if got := roundComments(t, h.task); !slices.Equal(got, want) {
			t.Errorf("the rounds hold %q, want %q", got, want)
		}
		if sent := h.sendRounds(t); !slices.Equal(sent, []int{1, 2, 3}) {
			t.Errorf("the worker was sent rounds %v, want 1 to 3", sent)
		}
	})
}

// crew send-back sends back only a task whose PR is open, as crew review does,
// and only with words to pass on.
func TestSendBackRefuses(t *testing.T) {
	for _, c := range []struct {
		name, status, text, want string
	}{
		{"once its PR has merged", "status: merged", "Keep it.", "001-task has no open PR"},
		{"with no words", "status: pr-open", " \n", "send-back text required"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.fakes.gh.Login = "me"
			task := f.task(t, c.status, "pr: "+testPR)
			refuses(t, f, task, c.want, "send-back", testTask, c.text)
		})
	}
}

// A crew send-back that stops at any of its writes loses nothing: run again
// with the same words, as a lead does after an error, and then crew tick, it
// leaves the words in one round, unless the stopped run had written that round
// already, and the worker is sent each round once.
func TestAStoppedSendBackPassesTheWordsOnOnce(t *testing.T) {
	const words = "Keep the cutover dates."
	var writes int
	synctest.Test(t, func(t *testing.T) {
		_, writes = newRoundsHistory(t).stopAt(t, 0, "send-back", testTask, words)
	})
	for write := 1; write <= writes; write++ {
		t.Run(fmt.Sprintf("stopped at write %d of %d", write, writes), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newRoundsHistory(t)
				h.resumable(t, h.task)
				h.stopAt(t, write, "send-back", testTask, words)
				written := h.task.Get("review_rounds") == "1"

				time.Sleep(time.Minute)
				h.mustRun(t, "send-back", testTask, words)
				h.tick(t)
				sent := h.sendRounds(t)

				want := []string{"1: note 1"}
				if written {
					want = append(want, "2: note 2") // its round was written: the lead passed the words on twice
				}
				if got := roundComments(t, h.task); !slices.Equal(got, want) {
					t.Errorf("the rounds hold %q, want %q", got, want)
				}
				if want := []int{1, 2}[:len(want)]; !slices.Equal(sent, want) {
					t.Errorf("the worker was sent rounds %v, want %v", sent, want)
				}
				if got := strings.Count(h.task.Section("## Review rounds"), "\n- [ ] note "); got != len(want) {
					t.Errorf("the rounds' text holds %d notes, want %d", got, len(want))
				}
			})
		})
	}
}
