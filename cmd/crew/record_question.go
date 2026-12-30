package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// A Question, a question record, waits on someone: asked by its asker, of its
// kind, for the one who answers it. The command that writes it depends on its
// kind (below).
type Question struct {
	Kind  QuestionKind `json:"kind"`
	Asker string       `json:"asker"` // a role (worker, lead, goal-lead or crew), or the collaborator whose comment it is, as @login
	For   string       `json:"for"`   // who answers it: user, lead or goal-lead
	Text  string       `json:"text"`
	Head  string       `json:"head,omitempty"` // red CI's only: the commit CI was red on
	// Comment is a collaborator's only: the PR comment it asks about, as
	// commentKey names it.
	Comment string `json:"comment,omitempty"`
}

// QuestionKind says what opened a question.
type QuestionKind string

const (
	QuestionWorker       QuestionKind = "worker"        // a worker needs a decision (crew ask)
	QuestionSplit        QuestionKind = "split"         // a worker proposes smaller pieces for its branch (crew ask --split, or the driver)
	QuestionParked       QuestionKind = "parked"        // a lead parks a draft for the user (crew ask)
	QuestionCollaborator QuestionKind = "collaborator"  // a collaborator commented on the PR (crew feedback)
	QuestionNudge        QuestionKind = "nudge"         // a worker stalled again, or its worktree was gone (only in an older crew's ledger)
	QuestionRedCI        QuestionKind = "red-ci"        // CI is still red past MAX_CI_FIXES (crew ci-fix)
	QuestionRetryLimit   QuestionKind = "retry-limit"   // a step's calls keep ending refused or failed (the driver)
	QuestionHandOver     QuestionKind = "hand-over"     // crew refused the hand-over too often, or for the brief (the driver)
	QuestionFailedChecks QuestionKind = "failed-checks" // the evidence keeps showing a failed check (the driver)
	QuestionOpenPieces   QuestionKind = "open-pieces"   // a split was chosen: open its pieces and abandon the task (the driver)
	QuestionBase         QuestionKind = "base"          // a step's base check found the task's parent abandoned (the driver)
	QuestionEdits        QuestionKind = "edits"         // a call that changes no code left uncommitted changes (the driver)
	QuestionOpening      QuestionKind = "opening"       // crew can't open the PR until someone answers (the driver)
	QuestionResolution   QuestionKind = "resolution"    // a conflict was settled on another machine, and never reached origin (the driver)
)

var (
	questionKinds = []QuestionKind{QuestionWorker, QuestionSplit, QuestionParked, QuestionCollaborator, QuestionNudge, QuestionRedCI, QuestionRetryLimit, QuestionHandOver, QuestionFailedChecks, QuestionOpenPieces, QuestionBase, QuestionEdits, QuestionOpening, QuestionResolution}
	answerers     = []string{"user", "lead", "goal-lead"}
	// askers are the roles that ask each kind of question; a collaborator asks
	// by their @login.
	askers = map[QuestionKind][]string{
		QuestionWorker:       {"worker"},
		QuestionSplit:        {"worker"},
		QuestionParked:       {"lead", "goal-lead"},
		QuestionNudge:        {"crew"},
		QuestionRedCI:        {"crew"},
		QuestionRetryLimit:   {"crew"},
		QuestionHandOver:     {"crew"},
		QuestionFailedChecks: {"crew"},
		QuestionOpenPieces:   {"crew"},
		QuestionBase:         {"crew"},
		QuestionEdits:        {"crew"},
		QuestionOpening:      {"crew"},
		QuestionResolution:   {"crew"},
	}
)

func init() {
	registerPayload("question", &Question{})
	registerView(questionsHeading, withQuestions)
}

const kindQuestion = "a question"

func (r Record) Question() *Question { p, _ := r.Payload.(*Question); return p }

// check says what's missing from a question or wrong with it. A collaborator's
// comment is asked by its @login, and the rest by the roles askers gives; only
// red CI names the commit it was red on.
func (q *Question) check() error {
	switch {
	case !slices.Contains(questionKinds, q.Kind):
		return fmt.Errorf("a question's kind is one of %v, not %q", questionKinds, q.Kind)
	case q.Kind == QuestionCollaborator && (len(q.Asker) < 2 || q.Asker[0] != '@'):
		return fmt.Errorf("a collaborator's question is asked by an @login, not %q", q.Asker)
	case q.Kind != QuestionCollaborator && !slices.Contains(askers[q.Kind], q.Asker):
		return fmt.Errorf("a %s question is asked by %s, not %q", q.Kind, strings.Join(askers[q.Kind], " or "), q.Asker)
	case !slices.Contains(answerers, q.For):
		return fmt.Errorf("a question is for one of %v, not %q", answerers, q.For)
	case strings.TrimSpace(q.Text) == "":
		return errors.New("a question needs its text")
	case (q.Kind == QuestionRedCI) != (q.Head != ""):
		return errors.New("a question names the head it's about if, and only if, it's about red CI")
	}
	return nil
}

func (*Question) adds() string { return kindQuestion }
