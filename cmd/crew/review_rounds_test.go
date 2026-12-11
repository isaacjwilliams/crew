package main

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// localTime is s, a local time to the minute ("2026-11-10 10:00") or to the
// second ("2026-11-10 10:00:30").
func localTime(t *testing.T, s string) time.Time {
	t.Helper()
	layout := logTime
	if len(s) == len(time.DateTime) {
		layout = time.DateTime
	}
	at, err := time.ParseInLocation(layout, s, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	return at
}

// A testRound is a round crew feedback records at a local time (localTime).
type testRound struct {
	at string
	Round
}

// recordRounds records the rounds on the task, and writes their text, as crew
// feedback does, and returns it.
func recordRounds(t *testing.T, task Task, rounds ...testRound) Task {
	t.Helper()
	for _, r := range rounds {
		if r.PR == "" {
			r.PR = "12"
		}
		recordedRound(t, task, "crew feedback", r.at, r.Round)
	}
	return task
}

// convo is a conversation comment, with its ID and text.
func convo(id, text string) UserComment {
	return UserComment{Kind: convoComment, ID: id, URL: "u" + id, Text: text}
}

func TestReviewRounds(t *testing.T) {
	var got []string
	rounds, err := commentedTask(t).ReviewRounds()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rounds {
		line := fmt.Sprintf("%d %s, feedback %v:", r.Number, r.At.Format(logTime), r.Feedback())
		for _, cm := range r.Comments {
			line += fmt.Sprintf(" [%s: %q]", cm.name(), cm.Text)
		}
		got = append(got, line)
	}
	want := []string{
		`1 2026-11-10 10:00, feedback true: [comment 5: "too early"]`,
		"2 2026-11-10 13:00, feedback false:",
		`3 2026-11-10 14:00, feedback true: [review 7: "Two things.\n- [ ] not an item"] [comment 9: "why?"]`,
		`4 2026-11-11 10:00, feedback true: [comment 12: "ok"]`,
		`5 2026-11-11 11:00, feedback true:`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("ReviewRounds =\n%q\nwant\n%q", got, want)
	}
	if n, err := commentedTask(t).FeedbackRounds(); n != 4 || err != nil {
		t.Errorf("FeedbackRounds = %d, %v; want 4", n, err)
	}
	if rounds, err := learnTask(t, sampleTask).ReviewRounds(); rounds != nil || err != nil {
		t.Errorf("a task without review rounds: %v, %v", rounds, err)
	}
}

// crew migrate records a task's older rounds after any crew recorded before it
// ran, so the records' order isn't the rounds'. ReviewRounds gives them in
// round order, as the briefings quote them and review-eval takes its cases.
func TestReviewRoundsInRoundOrderAfterCrewMigrate(t *testing.T) {
	task := learnTask(t, "## Review rounds\n\n## Log\n")
	recordedRound(t, task, "crew feedback", "2026-11-12 10:00", Round{Number: 3, PR: "12", Comments: []UserComment{convo("9", "third")}})
	recordedRound(t, task, "crew migrate", "2026-11-10 10:00", Round{Number: 1, PR: "12", Comments: []UserComment{convo("5", "first")}})
	recordedRound(t, task, "crew migrate", "2026-11-11 10:00", Round{Number: 2, PR: "12", Comments: []UserComment{convo("7", "second")}})
	rounds, err := task.ReviewRounds()
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, r := range rounds {
		got = append(got, r.Number)
	}
	if !slices.Equal(got, []int{1, 2, 3}) {
		t.Errorf("ReviewRounds gives rounds %v, want 1, 2, 3", got)
	}
}

// The misses run and review-eval's briefings place a round against a review by
// one rule: a round recorded before the review, to the second, came before it;
// one in the same second or later came after it. A round crew migrate recorded
// from its heading knows only its minute, so it came after any review in that
// minute.
func TestRoundsPlacedAgainstAReview(t *testing.T) {
	for _, c := range []struct {
		name, by, at string
		after        bool
	}{
		{"seconds before the review, in its minute", "crew feedback", "2026-11-10 12:00:25", false},
		{"seconds after the review, in its minute", "crew feedback", "2026-11-10 12:00:40", true},
		{"in the review's second", "crew feedback", "2026-11-10 12:00:30", true},
		{"on the review's minute, seconds before it", "crew feedback", "2026-11-10 12:00:00", false},
		{"migrated, in the review's minute", "crew migrate", "2026-11-10 12:00", true},
		{"migrated, in the minute before the review's", "crew migrate", "2026-11-10 11:59", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			task := learnTask(t, "## Review rounds\n\n## Log\n")
			recordedRound(t, task, c.by, c.at, Round{Number: 1, PR: "12", Comments: []UserComment{convo("5", "the point")}})
			recordReviews(t, task,
				testReview{"2026-11-10 10:00:00", nil, nil},
				testReview{"2026-11-10 12:00:30", nil, nil})
			reviews, err := task.AutomatedReviews()
			if err != nil {
				t.Fatal(err)
			}

			comments, err := task.CommentsAfterReview(reviews)
			if err != nil {
				t.Fatal(err)
			}
			want := 1
			if c.after {
				want = 2
			}
			if len(comments) != 1 || comments[0].Review.Number != want {
				t.Errorf("the misses run pairs the round's comment with %+v, want review %d", comments, want)
			}

			briefing, err := evalBriefing(task, reviews[1], "/work/_eval", 1, "----- h2\nA commit")
			if err != nil {
				t.Fatal(err)
			}
			if quoted := strings.Contains(briefing, "> the point"); quoted == c.after {
				t.Errorf("review 2's briefing quotes the round: %v, want %v", quoted, !c.after)
			}
		})
	}
}

// What crew reads from a task's rounds, and the briefings review-eval builds
// from them, come from the round records, so editing the rounds' text by hand
// changes none of it.
func TestRoundTextEditedByHandChangesNothing(t *testing.T) {
	task := commentedTask(t)
	type read struct {
		Rounds    []ReviewRound
		Feedback  int
		After     []CommentAfterReview
		Briefings []string
	}
	readAll := func() read {
		t.Helper()
		var r read
		var err error
		if r.Rounds, err = task.ReviewRounds(); err != nil {
			t.Fatal(err)
		}
		if r.Feedback, err = task.FeedbackRounds(); err != nil {
			t.Fatal(err)
		}
		reviews, err := task.AutomatedReviews()
		if err != nil {
			t.Fatal(err)
		}
		if r.After, err = task.CommentsAfterReview(reviews); err != nil {
			t.Fatal(err)
		}
		for _, rv := range reviews {
			b, err := evalBriefing(task, rv, "/work/_eval", 1, "----- h1\nA commit")
			if err != nil {
				t.Fatal(err)
			}
			r.Briefings = append(r.Briefings, b)
		}
		return r
	}
	before := readAll()
	if !strings.Contains(before.Briefings[1], "> too early") {
		t.Fatalf("review 2's briefing quotes no round: %q", before.Briefings[1])
	}

	// Every round's heading renumbered and moved to another day, an item taken
	// out, a quoted line changed, and a comment, red CI and a request typed in.
	edited := "### Round 7 — 2026-12-01 09:00 (PR #12)\n\n" +
		"**Conversation comments**\n- [x] comment 5 — [link](u5)\n  > said by hand\n" +
		"- [ ] comment 99 — [link](u99)\n  > typed in\n\n" +
		"### Round 8 — 2026-12-01 09:01 (PR #12)\n\n- [ ] CI failed on bbb2222: lint\n\n" +
		"### Round 9 — 2026-12-01 09:02 (PR #12)\n\n**Inline comments**\n- [x] `b.go:1` — comment 9 — [link](u9)\n  > why not?\n\n" +
		"### Round 10 — 2026-12-01 09:03 (PR #12)\n\n- [ ] Automated review requested (crew review)\n"
	if err := task.ReplaceSection("## Review rounds", edited); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(task.Section("## Review rounds"), "said by hand") {
		t.Fatal("the rounds' text wasn't edited")
	}
	if after := readAll(); !reflect.DeepEqual(after, before) {
		t.Errorf("after the rounds' text was edited, crew reads\n%+v\nwant\n%+v", after, before)
	}
}
