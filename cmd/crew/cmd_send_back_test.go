package main

import (
	"fmt"
	"os"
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

// What the lead sends a handed-over worker back with is a send-back, passed on
// with crew send-back as a note in a round, the point it passes on beside the
// user's new comments joining their round. Everything else it resumes the
// worker with is crew followup, which records no round: the steps here are the
// ones agents/lead.md gives for each.
func TestOnlyASendBackRecordsARound(t *testing.T) {
	collaborators := userComment(140, "Why not B?")
	collaborators.Login, collaborators.Collaborator = "bob", true
	for _, c := range []struct {
		name        string
		comments    []fakeComment // on the PR before the lead's step
		pre         []string      // a step of crew's before the lead's own
		interrupted bool
		step        []string
		want        []string
	}{
		{"a defect the user passes on", nil, nil, false,
			[]string{"send-back", testTask, "The retry loop never stops on a 404."}, []string{"1: note 1"}},
		{"a collaborator's comment the user wants acted on", []fakeComment{collaborators}, []string{"feedback", testTask}, false,
			[]string{"send-back", testTask, "Do what Bob asks in comment 140: try B."}, []string{"1: note 1"}},
		{"a design point beside the user's comments", []fakeComment{userComment(100, "Rename `f`.")}, nil, false,
			[]string{"send-back", testTask, "Keep the cutover dates."}, []string{"1: comment 100, note 1"}},
		{"the user takes in a finding left for later", nil, nil, false,
			[]string{"send-back", testTask, "The user decided automated review 1's finding 2 (The flag's name says nothing): take the fix. Act on it, record it on the finding, and hand over again."}, []string{"1: note 1"}},
		{"the user takes in a finding already on main", nil, nil, false,
			[]string{"send-back", testTask, "The user decided automated review 1's finding 3 (The parser drops a trailing newline): fix it in this PR. Act on it, record it on the finding, and hand over again."}, []string{"1: note 1"}},
		{"the user keeps the worker's call on a finding left for them", nil, nil, false,
			[]string{"send-back", testTask, "The user decided automated review 1's finding 1 (Retries never back off): keep the worker's call. Act on it, record it on the finding, and hand over again."}, []string{"1: note 1"}},
		{"an answer to the worker's question", nil, nil, false,
			[]string{"followup", testTask, "--note", "Use the v2 endpoint."}, nil},
		{"word to run the security review", nil, nil, false,
			[]string{"followup", testTask, "--note", "The branch touches a sensitive path: run the security review, then hand over again."}, nil},
		{"the user's try again on red CI", nil, nil, false,
			[]string{"followup", testTask, "--note", "The user asks you to try again on the red CI."}, nil},
		{"a resume after a pause", nil, nil, true,
			[]string{"followup", testTask}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newRoundsHistory(t)
				h.workers("done", false)
				h.resumable(t, h.task)
				if c.interrupted {
					if err := h.task.Set("interrupted", time.Now().UTC().Format(time.RFC3339)); err != nil {
						t.Fatal(err)
					}
				}
				time.Sleep(time.Minute)
				h.fakes.gh.Comments = append(h.fakes.gh.Comments, c.comments...)
				if c.pre != nil {
					h.mustRun(t, c.pre...)
				}
				launches := len(h.fakes.claude.Launches)

				h.mustRun(t, c.step...)

				if got := roundComments(t, h.task); !slices.Equal(got, c.want) {
					t.Errorf("the rounds hold %q, want %q", got, c.want)
				}
				if len(h.fakes.claude.Launches) != launches+1 {
					t.Errorf("claude was launched %d times, want the worker resumed once", len(h.fakes.claude.Launches)-launches)
				}
			})
		})
	}
}

// takeInsHistory is a task whose user took in findings automated review had
// left for later or found already on main, each kind both on the PR and
// through a lead, which passed their words on with crew send-back:
//
//	round 1  crew feedback: comment 100, before any automated review
//	         automated review 1: findings 1 and 2 left for later, 3 and 4
//	         already on main
//	round 2  crew feedback: comment 101 takes in finding 1
//	round 3  crew send-back, note 1 taking in finding 2, beside comment 102
//	         of the same sitting, which takes in finding 3
//	round 4  crew send-back: note 2 takes in finding 4
//
// The worker records the user's decision on each finding it took in, as its
// instructions say. MAX_REVIEW_ROUNDS is 3.
func takeInsHistory(t *testing.T) *roundsHistory {
	t.Helper()
	h := newRoundsHistory(t)
	gh := &h.fakes.gh

	time.Sleep(time.Minute)
	gh.Comments = append(gh.Comments, userComment(100, "Before any review."))
	h.round(t, "feedback", testTask)

	time.Sleep(time.Minute)
	review := add(t, h.task, Record{Payload: &AutomatedReview{Number: 1, From: "aaaaaaa", Fork: "aaaaaaa", Head: "bbbbbbb", Reviewers: reviewers, FindingCount: 4}})
	var findings []string
	for i, f := range []struct {
		title       string
		severity    Severity
		preExisting bool
		outcome     string
	}{
		{"Retries never back off", SeverityFixLater, false, "proposal 2026-12-10-back-off.md"},
		{"The flag's name says nothing", SeverityFixLater, false, "recorded"},
		{"The parser drops a trailing newline", SeverityShouldFix, true, "left for the user: pre-existing, a few lines in the parser; proposal 2026-12-10-newline.md"},
		{"A 404 is retried", SeverityShouldFix, true, "left for the user: pre-existing, a few lines in the client; proposal 2026-12-10-404.md"},
	} {
		finding := add(t, h.task, Record{Payload: &Finding{Review: review.ID, Number: i + 1, Title: f.title, Severity: f.severity, PreExisting: f.preExisting}})
		o := FindingOutcome{Finding: finding.ID, Text: f.outcome}
		o.Kind, o.StillOpenFrom = outcomeKind(f.outcome)
		add(t, h.task, Record{Payload: &o})
		findings = append(findings, finding.ID)
	}
	decided := func(k int, decision string) {
		t.Helper()
		add(t, h.task, Record{Payload: &UserDecided{Finding: findings[k-1], Decision: decision}})
	}

	time.Sleep(time.Minute)
	gh.Comments = append(gh.Comments, userComment(101, "Please do back off on retries in this PR after all."))
	h.round(t, "feedback", testTask)
	decided(1, "take the fix, fixed in ccccccc")

	time.Sleep(time.Minute)
	gh.Comments = append(gh.Comments, userComment(102, "Fix the trailing newline here too."))
	h.round(t, "send-back", testTask, "The user decided automated review 1's finding 2 (The flag's name says nothing): take the fix. Act on it, record it on the finding, and hand over again.")
	decided(2, "take the fix, fixed in ddddddd")
	decided(3, "fix it in this PR, fixed in ddddddd")

	time.Sleep(time.Minute)
	h.round(t, "send-back", testTask, "The user decided automated review 1's finding 4 (A 404 is retried): fix it in this PR. Act on it, record it on the finding, and hand over again.")
	decided(4, "fix it in this PR, fixed in eeeeeee")

	if got, want := roundComments(t, h.task), []string{"1: comment 100", "2: comment 101", "3: comment 102, note 1", "4: note 2"}; !slices.Equal(got, want) {
		t.Fatalf("the rounds hold %q, want %q", got, want)
	}
	return h
}

// merged marks the task merged a minute ago, as crew sync does, so the misses
// run, which leaves a task merged in the current minute for its next run,
// picks it.
func (h *roundsHistory) merged(t *testing.T) {
	t.Helper()
	if err := h.task.SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
}

// MAX_REVIEW_ROUNDS counts a round that holds only words the lead passed on as
// it counts one of the user's comments, and a round holding both once.
func TestMaxReviewRoundsCountsASendBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := takeInsHistory(t)
		if want := []string{"round 4: 4"}; !slices.Equal(h.warned, want) || !slices.Equal(h.told, want) {
			t.Errorf("the MAX_REVIEW_ROUNDS warnings were %q, and the lead's news %q, want %q", h.warned, h.told, want)
		}
	})
}

// crew stats counts the words the lead passed on as one of the user's
// comments, and their round as one of the user's feedback.
func TestStatsCountASendBackAsAComment(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := takeInsHistory(t)
		h.merged(t)
		stats, err := statsOf(h.task, history{})
		if err != nil {
			t.Fatal(err)
		}
		if stats.rounds != 4 || stats.comments != 5 {
			t.Errorf("crew stats counts %d rounds of feedback and %d comments, want 4 and 5", stats.rounds, stats.comments)
		}
	})
}

// The misses run lists a take-in the lead passed on among the comments to
// sort, as it lists its twin on GitHub: by its round, the review it came
// after and a name its line in the round gives it.
func TestMissesRunListsATakeInThroughALeadAsItsGitHubTwin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := takeInsHistory(t)
		h.merged(t)
		writeFile(t, h.Crew, "{}\n", "config", "gardener-settings.json")
		if err := os.MkdirAll(h.path("logs"), 0o755); err != nil {
			t.Fatal(err)
		}
		p, err := h.loadProject("p")
		if err != nil {
			t.Fatal(err)
		}

		if err := h.sortMisses(p, h.repo); err != nil {
			t.Fatal(err)
		}

		run := h.fakes.claude.Prints
		if len(run) != 1 {
			t.Fatalf("claude ran %q; want one misses session", run)
		}
		want := "Tasks to read, and the comments to sort in each:\n- " + h.task.Path + "\n" +
			"  - round 2, after automated review 1: comment 101\n" + // finding 1, left for later
			"  - round 3, after automated review 1: comment 102\n" + // finding 3, already on main
			"  - round 3, after automated review 1: note 1\n" + // finding 2, left for later
			"  - round 4, after automated review 1: note 2\n" // finding 4, already on main
		if prompt := run[0][len(run[0])-1]; !strings.Contains(prompt, want) {
			t.Errorf("the misses agent's prompt is\n%s\nwant it to hold\n%s", prompt, want)
		}
		for _, item := range []struct {
			round int
			name  string
		}{{2, "comment 101"}, {3, "comment 102"}, {3, "note 1"}, {4, "note 2"}} {
			if !itemNames(t, h.task, item.round, item.name) {
				t.Errorf("round %d has no line naming %s, for the misses agent to find", item.round, item.name)
			}
		}
	})
}

// crew review-eval takes the words the lead passed on after an automated
// review as a case, as it takes a comment on the PR.
func TestReviewEvalTakesASendBackAsACase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := takeInsHistory(t)
		h.merged(t)
		cases, err := evalCases([]Task{h.task})
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range cases {
			got = append(got, fmt.Sprintf("%s, review %d: %s", c.id, c.review.Number, c.miss))
		}
		want := []string{
			"001-task/round-2/comment-101, review 1: Please do back off on retries in this PR after all.",
			"001-task/round-3/comment-102, review 1: Fix the trailing newline here too.",
			"001-task/round-3/note-1, review 1: The user decided automated review 1's finding 2 (The flag's name says nothing): take the fix. Act on it, record it on the finding, and hand over again.",
			"001-task/round-4/note-2, review 1: The user decided automated review 1's finding 4 (A 404 is retried): fix it in this PR. Act on it, record it on the finding, and hand over again.",
		}
		if !slices.Equal(got, want) {
			t.Errorf("crew review-eval's cases are\n%q\nwant\n%q", got, want)
		}
	})
}
