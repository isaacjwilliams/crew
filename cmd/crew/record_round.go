package main

import (
	"errors"
	"fmt"
	"slices"
)

// A Round, a round record, is a review round crew wrote for the task's worker,
// with all it holds: the user's comments and requests for another automated
// review (crew feedback, crew review), or crew's own report of red CI (crew
// ci-fix) or of a conflict with the base (crew catch-up). Its record's at is
// the round's time. Each of those commands records the round first, then
// writes its text under ## Review rounds from the record (rounds.go).
type Round struct {
	Number         int          `json:"number"`
	PR             string       `json:"pr"` // the PR's number
	RedCI          RedCI        `json:"red_ci,omitzero"`
	Conflict       BaseConflict `json:"conflict,omitzero"`
	Comments       []PRComment  `json:"comments,omitempty"`
	ReviewRequests []string     `json:"review_requests,omitempty"` // where each came from: "comment <id>" or "crew review"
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

// A PRComment is one of the user's comments on the PR, as a round holds it.
type PRComment struct {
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

var commentKinds = []commentKind{reviewSummary, inlineComment, convoComment}

func init() { registerPayload("round", &Round{}) }

func (r Record) Round() *Round { p, _ := r.Payload.(*Round); return p }

func (r *Round) check() error {
	switch {
	case r.Number < 1:
		return errors.New("a round needs its number")
	case !r.Feedback() && r.RedCI.IsZero() && r.Conflict.IsZero():
		return errors.New("a round holds comments, review requests, red CI or a conflict")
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
		}
	}
	return nil
}

// Feedback: the round holds the user's feedback, comments or a request for
// another automated review, rather than only crew's report of red CI or a
// conflict. MAX_REVIEW_ROUNDS limits these.
func (r *Round) Feedback() bool { return len(r.Comments)+len(r.ReviewRequests) > 0 }

// crewReview: the round holds the request for another automated review that
// the crew review command makes.
func (r *Round) crewReview() bool { return slices.Contains(r.ReviewRequests, "crew review") }
