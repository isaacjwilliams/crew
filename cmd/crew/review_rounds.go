package main

// A task's review rounds, as its ## Review rounds records them, and the user's
// comments in them.

import (
	"strings"
	"time"
)

// A review round: its number, when crew recorded it, and the user's comments
// in it.
type ReviewRound struct {
	Number   int
	At       time.Time
	Comments []RoundComment
}

// A comment of the user's in a review round: its checklist item, "review 7
// (changes_requested)", "comment 10 — [link](u10)" or "`a.go:3` — comment 9 —
// [link](u9)", which names it, and its text, which the round quotes on the
// lines below the item.
type RoundComment struct{ Item, Text string }

// ReviewRounds is the task's review rounds, oldest first, as reviewRound.add
// writes them. Red CI and requests for another automated review aren't
// comments, so a round of only those has none.
func (t Task) ReviewRounds() []ReviewRound {
	var rounds []ReviewRound
	var cm *RoundComment // the comment whose quote the line may continue
	for _, l := range strings.Split(t.Section("## Review rounds"), "\n") {
		quote, isQuote := strings.CutPrefix(l, "  >")
		if rest, ok := strings.CutPrefix(l, "### Round "); ok {
			n, at := numberedHeading(rest)
			rounds = append(rounds, ReviewRound{Number: n, At: at})
			cm = nil
		} else if item, ok := checklistItem(l); ok && isComment(item) && len(rounds) > 0 {
			r := &rounds[len(rounds)-1]
			r.Comments = append(r.Comments, RoundComment{Item: item})
			cm = &r.Comments[len(r.Comments)-1]
		} else if isQuote && cm != nil {
			if cm.Text != "" {
				cm.Text += "\n"
			}
			cm.Text += strings.TrimPrefix(quote, " ")
		} else {
			cm = nil
		}
	}
	return rounds
}

// isComment: the checklist item in a review round is one of the user's
// comments: "review 7 (changes_requested)", "comment 10 — …" or
// "`a.go:3` — comment 9 — …".
func isComment(item string) bool {
	return strings.HasPrefix(item, "review ") || strings.HasPrefix(item, "comment ") || strings.Contains(item, " — comment ")
}

// ReviewComments counts the user's comments in the task's review rounds.
func (t Task) ReviewComments() int {
	n := 0
	for _, r := range t.ReviewRounds() {
		n += len(r.Comments)
	}
	return n
}

// A comment the user made after automated review had been through the PR:
// the round it's in, and Review, the newest automated review recorded before
// that round.
type CommentAfterReview struct {
	Round   int
	Comment RoundComment
	Review  AutomatedReview
}
