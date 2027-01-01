package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Stepped, a stepped record, says the task entered a step of the worker's
// machine (package worker), by the move that made it. The move writes it, in
// the same commit as the records its own work wrote. Its time is when the task
// entered the step, and the last one (lastDriverRecord) is the step the task is in.
//
// crew dispatch writes a task's first stepped record, and the driver the others.
// There are two other writers. crew dismiss writes one that moves a spike from
// WithReader to Delivered, and none for a spike with no step on record. crew migrate
// wrote the first ones of a task that was in flight before the machine (migrateTaskSteps).
type Stepped struct {
	Step  string `json:"step"`            // the step's Name
	Move  string `json:"move"`            // the move's name ("Implemented"), or "dispatch" or "migrate" for the first (worker.CheckMove)
	Round int    `json:"round,omitempty"` // the last round the move took up (driver_rounds.go)
	Head  string `json:"head,omitempty"`  // the branch's head when the move was made, in full
	// The commit origin's copy of the branch was at then, as crew last fetched or pushed
	// it, in full: origin held it, even if the branch is deleted there later (originHeld).
	OriginHead string `json:"origin_head,omitempty"`
	// What stopped crew, when that's what led here: why it refused what the last
	// step did, say. For a handed-over task's PR moved to its base, why that was due.
	Why string `json:"why,omitempty"`
	// The step's own fields, as worker.Data gives them: a review's number, a
	// restack's target, the step a Resolving, Blocked or BaseQuestion goes back to.
	Data json.RawMessage `json:"data,omitempty"`
}

// newStepped is the record of next's move out of step, made with the branch at
// head.
func newStepped(step worker.Step, next stepMove, head string) (*Stepped, error) {
	if err := worker.CheckMoveFrom(step, next.name); err != nil {
		return nil, err
	}
	return steppedTo(next, head)
}

// steppedTo is the record of next, a move made with the branch at head. A move
// that enters the machine comes from no step to check it against (newStepped).
func steppedTo(next stepMove, head string) (*Stepped, error) {
	data, err := worker.Data(next.to)
	if err != nil {
		return nil, err
	}
	return &Stepped{Step: next.to.Name(), Move: next.name, Head: head, Data: data}, nil
}

// originHeld says whether origin once held commit, by the records of a task whose clone is
// repo.
func originHeld(repo string, records []Record, commit string) bool {
	return slices.ContainsFunc(records, func(r Record) bool {
		s := r.Stepped()
		return s != nil && s.OriginHead != "" && holds(repo, s.OriginHead, commit)
	})
}

// firstStepped is the record of a dispatch, which puts a task of this kind on its
// first step with its branch at head.
func firstStepped(kind Kind, head string) (*Stepped, error) {
	var first worker.Step = worker.Implementing{}
	if kind == KindSpike {
		first = worker.Trying{}
	}
	return steppedTo(stepMove{"dispatch", first}, head)
}

func init() {
	registerPayload("stepped", &Stepped{})
	registerView(stepHeading, withStatusUnknown)
}

const (
	kindStep    = "a step"
	stepHeading = "## Step"
)

func (r Record) Stepped() *Stepped { p, _ := r.Payload.(*Stepped); return p }

// check lets through a step or a move this crew doesn't have, and data its step
// doesn't take. Were they refused here, a step dropped from the machine would
// make every task that ever passed through it unreadable.
func (s *Stepped) check() error {
	if s.Step == "" || s.Move == "" {
		return errors.New("a stepped record needs its step and its move")
	}
	return nil
}

// checkWrite refuses a step this crew couldn't load again, and a move the
// machine doesn't have.
func (s *Stepped) checkWrite() error {
	if _, err := s.Load(); err != nil {
		return err
	}
	return worker.CheckMove(s.Move)
}

// Load is the step the record says the task entered, with its data.
func (s *Stepped) Load() (worker.Step, error) { return worker.Load(s.Step, s.Data) }

// adds a step, for the calls it makes to name.
func (*Stepped) adds() string { return kindStep }

// stepIn is the step the task is in, and the last stepped record, which says
// so. The step is nil when no record says one, and it fails when this crew can't
// load it: a newer crew wrote it, say, or the step has changed since. A repair
// takes the task on from there: a new stepped record, of a step crew has. No
// command writes one yet.
func stepIn(records []Record) (at Record, step worker.Step, err error) {
	at, ok := lastDriverRecord(records, func(r Record) bool { return r.Stepped() != nil })
	if !ok {
		return at, nil, nil
	}
	if step, err = at.Stepped().Load(); err != nil {
		return at, nil, fmt.Errorf("crew can't load the step it's in: %w", err)
	}
	return at, step, nil
}

// withStatusUnknown says under ## Step, just before the Log, why crew can't tell
// the task's status from its step. A task whose status it can tell has none.
func withStatusUnknown(t Task, ls []string) []string {
	_, err := t.readStatus()
	if err == nil {
		return ls
	}
	return withRecorded(ls, stepHeading, []string{fmt.Sprintf("%s goes no further: %v", t.ID(), err)}, "")
}

// stepNames are the words for a step whose name doesn't read as words once its
// hyphens go.
var stepNames = map[string]string{
	worker.OpeningPR{}.Name(): "opening the PR",
	worker.FixingCI{}.Name():  "fixing CI",
	worker.WithUser{}.Name():  "with you",
	worker.Stopped{}.Name():   "stopped by you",
}

// stepWords is what a person calls the step: "reviewing, review 2".
func stepWords(step worker.Step) string {
	switch s := step.(type) {
	case worker.Reviewing:
		return fmt.Sprintf("reviewing, review %d", s.Review)
	case worker.AddressingReview:
		return fmt.Sprintf("addressing review %d", s.Review)
	}
	return stepNameWords(step.Name())
}

// stepNameWords is a step's name as a person reads it, whether or not this crew
// has the step: "reviewing".
func stepNameWords(name string) string {
	if words, ok := stepNames[name]; ok {
		return words
	}
	return strings.ReplaceAll(name, "-", " ")
}

// stepNote is a note on the step a task in flight is in and how long it has been
// there, or that crew can't load the step. When it can't read the task's records at
// all, questionsNote says so.
func stepNote(t Task) []wording {
	at := t.stepStatus()
	if at.err == nil {
		if at.step == nil || !at.status.InFlight() {
			return nil
		}
		return []wording{same(stepWords(at.step) + ", " + lasted(time.Since(at.entered)))}
	}
	if _, unreadable := t.Records(); unreadable != nil {
		return nil
	}
	return []wording{forUser(at.err.Error(), "step?")}
}
