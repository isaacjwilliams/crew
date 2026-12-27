package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A Round, a round record, is a review round crew wrote for the task's worker,
// with all it holds: the user's comments, their words a lead passed on, and
// requests for another automated review (crew feedback, crew send-back, crew
// review), crew's own report of red CI (crew ci-fix) or of a conflict with
// the base (crew catch-up), or the lead's own notes to a task that's handed over
// (the driver, answerCommentsAndNotes). Its record's at is the round's time. Each of
// those records the round first, then writes its text under ## Review rounds from
// the record (rounds.go).
type Round struct {
	Number         int           `json:"number"`
	PR             string        `json:"pr"` // the PR's number, or "" for a task without one
	RedCI          RedCI         `json:"red_ci,omitzero"`
	Conflict       BaseConflict  `json:"conflict,omitzero"`
	Comments       []UserComment `json:"comments,omitempty"`
	ReviewRequests []string      `json:"review_requests,omitempty"` // where each came from: "comment <id>" or "crew review"
	// Notes are the followed_up records of the lead's own notes, from crew followup.
	// The user's words that a lead passed on are a comment instead (passedOn), and
	// only comments count as feedback. A round's notes give Answering work to do. Its
	// call is told their text as it is any note's (notesFor).
	Notes []string `json:"notes,omitempty"`
}

// RedCI is a head commit whose checks failed.
type RedCI struct {
	Head   string   `json:"head"` // short SHA
	Checks []string `json:"checks"`
}

// IsZero: the round reports no red CI.
func (ci RedCI) IsZero() bool { return ci.Head == "" && len(ci.Checks) == 0 }

// BaseConflict is a PR's conflict with its base branch at a commit of it.
type BaseConflict struct {
	Base string `json:"base"`
	At   string `json:"at"` // the base's commit, short SHA
}

// IsZero: the round reports no conflict.
func (c BaseConflict) IsZero() bool { return c == BaseConflict{} }

// A UserComment is one of the user's comments, as a round holds it: one they
// made on the PR, or their words a lead passed on (passedOn).
type UserComment struct {
	Kind  commentKind `json:"kind"`
	ID    string      `json:"id"`
	State string      `json:"state,omitempty"` // a review's, in lower case: changes_requested, …
	// An inline comment's place, its file and its line (0 when GitHub gave it
	// none), and the comment whose thread it replies in.
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	Thread string `json:"thread,omitempty"`
	URL    string `json:"url,omitempty"` // an inline or conversation comment's
	// Text is the comment's body as the round quotes it: without carriage
	// returns, or the blank lines before and after it.
	Text string `json:"text"`
}

var commentKinds = []commentKind{reviewSummary, inlineComment, convoComment, passedOn}

func init() {
	registerPayload("round", &Round{})
	registerView(roundsHeading, withRounds)
}

func (r Record) Round() *Round { p, _ := r.Payload.(*Round); return p }

func (r *Round) check() error {
	switch {
	case r.Number < 1:
		return errors.New("a round needs its number")
	case !r.Feedback() && r.RedCI.IsZero() && r.Conflict.IsZero() && len(r.Notes) == 0:
		return errors.New("a round holds comments, review requests, red CI, a conflict or notes")
	case !r.RedCI.IsZero() && (r.RedCI.Head == "" || len(r.RedCI.Checks) == 0):
		return errors.New("a round's red CI needs its head and its checks")
	case !r.Conflict.IsZero() && (r.Conflict.Base == "" || r.Conflict.At == ""):
		return errors.New("a round's conflict needs its base and its commit")
	}
	for _, cm := range r.Comments {
		switch {
		case !slices.Contains(commentKinds, cm.Kind):
			return fmt.Errorf("a round's comment is one of %q, not %q", commentKinds, cm.Kind)
		case cm.ID == "":
			return errors.New("a round's comment needs its id")
		case cm.Kind == inlineComment && cm.Path == "":
			return errors.New("a round's inline comment needs its path")
		case cm.Kind == passedOn && cm.Text == "":
			return errors.New("a round's note needs its text")
		}
	}
	return nil
}

// checkAmong refuses a note that isn't on record.
func (r *Round) checkAmong(byID map[string]Record) error {
	for _, id := range r.Notes {
		if !byID[id].FollowedUp().holdsNote() {
			return fmt.Errorf("its round names %q, which isn't a note on record", id)
		}
	}
	return nil
}

// Feedback: the round holds the user's feedback, comments or a request for
// another automated review, rather than only crew's report of red CI or a
// conflict, or the lead's own notes. MAX_REVIEW_ROUNDS limits these.
func (r *Round) Feedback() bool { return len(r.Comments)+len(r.ReviewRequests) > 0 }

// crewReview: the round holds the request for another automated review that
// the crew review command makes.
func (r *Round) crewReview() bool { return slices.Contains(r.ReviewRequests, "crew review") }

// requestComments are the PR comments among the round's requests for another
// automated review. crew review's request has none.
func (r *Round) requestComments() []UserComment {
	var comments []UserComment
	for _, source := range r.ReviewRequests {
		if id, onPR := strings.CutPrefix(source, commentKey(convoComment, "")); onPR {
			comments = append(comments, UserComment{Kind: convoComment, ID: id})
		}
	}
	return comments
}

const roundsHeading = "## Review rounds"

// withRounds is the task file's lines with the review rounds crew recorded at
// the top of Review rounds (withRecordedAbove). The rounds' text stays below as
// it's written: the worker reads it and ticks its items. When crew can't read
// the records, before crew migrate too, the section says why.
func withRounds(t Task, ls []string) []string {
	records, unread := t.Records()
	if unread != nil {
		return withRecordedAbove(ls, roundsHeading, []string{"crew can't read the review rounds it recorded: " + unread.Error()})
	}
	words, answers := ciWordsByHead(records), answersByComment(records)
	var shown []string
	for _, r := range records {
		if round := r.Round(); round != nil {
			var notes []string
			for _, id := range round.Notes {
				notes = append(notes, recordOf(records, id).FollowedUp().Note)
			}
			shown = append(shown, round.shownLines(r.At, notes, words[round.RedCI.Head], answers)...)
		}
	}
	if len(shown) > 0 {
		// The text below holds the same rounds again, so the records' view
		// says where it comes from.
		shown = append([]string{"Recorded by crew:"}, shown...)
	}
	return withRecordedAbove(ls, roundsHeading, shown)
}

// shownLines are the round as crew show lists it, recorded at time at: its
// number and time, whether it holds the user's feedback, the lead's own notes or
// only crew's report, and under it what it holds. notes are the texts of the lead's
// notes it names, and each is quoted. Each comment has its text quoted, then the
// worker's answer to it, if answers has one by the comment's key. Its red CI
// says whether it counts toward MAX_CI_FIXES, and lists the worker's words on
// it. It's a summary for reading, so unlike the round's text (text), it has no
// checkboxes or links.
func (r *Round) shownLines(at time.Time, notes []string, words CIWords, answers map[string]string) []string {
	holds := "only crew's report"
	switch {
	case r.Feedback():
		holds = "the user's feedback"
	case len(r.Notes) > 0:
		holds = "from the lead, not the user"
	}
	out := []string{fmt.Sprintf("- Round %d, %s: %s", r.Number, at.Local().Format(logTime), holds)}
	if !r.RedCI.IsZero() {
		counts := "counts toward MAX_CI_FIXES"
		if !words.countsTowardCIFixes() {
			counts = "doesn't count toward MAX_CI_FIXES"
		}
		out = append(out, fmt.Sprintf("  - red CI on %s: %s (%s)", r.RedCI.Head, strings.Join(r.RedCI.Checks, ", "), counts))
		out = append(out, words.shownLines()...)
	}
	if !r.Conflict.IsZero() {
		out = append(out, fmt.Sprintf("  - a conflict with %s at %s", r.Conflict.Base, r.Conflict.At))
	}
	for _, cm := range r.Comments {
		out = append(out, "  - "+cm.shownName())
		// Quoted one level deeper than the round's text does (quoted).
		out = append(out, shownQuote("    ", cm.Text)...)
		if answer := answers[cm.key()]; answer != "" {
			out = append(append(out, "    - the worker's answer:"), shownQuote("      ", answer)...)
		}
	}
	for _, note := range notes {
		out = append(append(out, "  - the lead's note"), shownQuote("    ", note)...)
	}
	for _, source := range r.ReviewRequests {
		out = append(out, "  - a request for another automated review ("+source+")")
	}
	return out
}

// shownQuote is text quoted for crew show, each line behind indent, and with no
// trailing space on a blank one.
func shownQuote(indent, text string) []string {
	quote := blockquote(text)
	if quote == "" {
		return nil
	}
	lines := strings.Split(quote, "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(indent+l, " ")
	}
	return lines
}

// shownName is the comment as crew show names it: "review 7 (changes
// requested)", "inline comment 9 on `a.go:3`", "conversation comment 10" or
// "note 1, passed on by the lead".
func (cm UserComment) shownName() string {
	switch cm.Kind {
	case reviewSummary:
		return fmt.Sprintf("review %s (%s)", cm.ID, strings.ReplaceAll(cm.State, "_", " "))
	case inlineComment:
		return fmt.Sprintf("inline comment %s on %s", cm.ID, place(cm.Path, cm.Line))
	case passedOn:
		return "note " + cm.ID + ", passed on by the lead"
	}
	return "conversation comment " + cm.ID
}
