package main

import (
	"fmt"
	"slices"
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
func convo(id, text string) PRComment {
	return PRComment{Kind: convoComment, ID: id, URL: "u" + id, Text: text}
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
