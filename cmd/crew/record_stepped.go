package main

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Stepped, a stepped record, says the task entered a step of the worker's
// machine (package worker), by the move that made it. The move writes it, in
// the same commit as the records its own work wrote. Its time is when the task
// entered the step, and the newest one is the step the task is in.
//
// Only the driver writes a stepped, called or call_ended record, and no command
// starts it yet.
type Stepped struct {
	Step  string `json:"step"`            // the step's Name
	Move  string `json:"move"`            // the move's name ("Implemented"), or "dispatch" for the first (worker.CheckMove)
	Round int    `json:"round,omitempty"` // the round the move took up
	Head  string `json:"head,omitempty"`  // the branch's head when the move was made, in full
	Why   string `json:"why,omitempty"`   // why crew refused what the last step did, when that's what led here
	// The step's own fields, as worker.Data gives them: a review's number, a
	// restack's target, the step a Resolving, Blocked or BaseQuestion goes back to.
	Data json.RawMessage `json:"data,omitempty"`
}

func init() {
	registerPayload("stepped", &Stepped{})
	registerView(stepHeading, withStepCrewCantLoad)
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

// stepIn is the step the task is in, and the newest stepped record, which says
// so. The step is nil when no record says one, and it fails when this crew can't
// load it: a newer crew wrote it, say, or the step has changed since. A new
// stepped record, of a step crew has, takes the task on from there.
func stepIn(records []Record) (at Record, step worker.Step, err error) {
	at, ok := newest(records, func(r Record) bool { return r.Stepped() != nil })
	if !ok {
		return at, nil, nil
	}
	if step, err = at.Stepped().Load(); err != nil {
		return at, nil, fmt.Errorf("crew can't load the step it's in: %w", err)
	}
	return at, step, nil
}

// withStepCrewCantLoad says under ## Step, just before the Log, why crew can't
// load the step the task is in. Any other task has no such section. The other
// views say when the records can't be read.
func withStepCrewCantLoad(t Task, ls []string) []string {
	records, _ := t.Records()
	_, _, err := stepIn(records)
	if err == nil {
		return ls
	}
	return withRecorded(ls, stepHeading, []string{fmt.Sprintf("%s goes no further: %v", t.ID(), err)}, "")
}

// stepNote is a note that crew can't load the step the task is in. A task whose
// records crew can't read has none: its other notes say why.
func stepNote(t Task) []wording {
	records, _ := t.Records()
	if _, _, err := stepIn(records); err != nil {
		return []wording{forUser(err.Error(), "step?")}
	}
	return nil
}
