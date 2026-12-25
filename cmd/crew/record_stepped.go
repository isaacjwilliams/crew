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
// entered the step, and the last one (lastDriverRecord) is the step the task is in.
//
// The driver writes the stepped, called and call_ended records, and no command
// starts it yet. The one other writer is crew dismiss, whose stepped record moves
// a spike from WithReader to Delivered. It writes none for a spike with no step
// on record.
type Stepped struct {
	Step  string `json:"step"`            // the step's Name
	Move  string `json:"move"`            // the move's name ("Implemented"), or "dispatch" for the first (worker.CheckMove)
	Round int    `json:"round,omitempty"` // the newest round the move took up its step's kind of thing from (takenUp)
	Head  string `json:"head,omitempty"`  // the branch's head when the move was made, in full
	Why   string `json:"why,omitempty"`   // what stopped crew, when that's what led here: why it refused what the last step did, say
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
	data, err := worker.Data(next.to)
	if err != nil {
		return nil, err
	}
	return &Stepped{Step: next.to.Name(), Move: next.name, Head: head, Data: data}, nil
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

// stuckBecause is why crew can't load the step the task is in, or nil when it
// can. It's nil too for a finished task, which goes no further anyway, and for
// one whose records crew can't read: the rest of crew show and crew status says
// so.
func stuckBecause(t Task) error {
	if t.Status().Finished() {
		return nil
	}
	records, _ := t.Records()
	_, _, err := stepIn(records)
	return err
}

// withStepCrewCantLoad says why under ## Step, just before the Log. A task whose
// step crew can load has no such section.
func withStepCrewCantLoad(t Task, ls []string) []string {
	err := stuckBecause(t)
	if err == nil {
		return ls
	}
	return withRecorded(ls, stepHeading, []string{fmt.Sprintf("%s goes no further: %v", t.ID(), err)}, "")
}

// stepNote is a note that crew can't load the step the task is in.
func stepNote(t Task) []wording {
	if err := stuckBecause(t); err != nil {
		return []wording{forUser(err.Error(), "step?")}
	}
	return nil
}
