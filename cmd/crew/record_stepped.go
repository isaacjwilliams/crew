package main

import (
	"encoding/json"
	"errors"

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
	Move  string `json:"move"`            // the move's method ("Implemented"), or "dispatch" for the first
	Round int    `json:"round,omitempty"` // the round the move took up
	Head  string `json:"head,omitempty"`  // the branch's head when the move was made, in full
	Why   string `json:"why,omitempty"`   // what stopped crew, when that's what led here: why it refused what the last step did, or couldn't move the branch onto its base
	// The step's own fields, as worker.Data gives them: a review's number, a
	// restack's target, the step a Resolving, Blocked or BaseQuestion goes back to.
	Data json.RawMessage `json:"data,omitempty"`
}

func init() { registerPayload("stepped", &Stepped{}) }

const kindStep = "a step"

func (r Record) Stepped() *Stepped { p, _ := r.Payload.(*Stepped); return p }

// check refuses a stepped record whose step this crew can't load: a name a
// newer crew wrote, say, or data its step doesn't have.
func (s *Stepped) check() error {
	if s.Step == "" || s.Move == "" {
		return errors.New("a stepped record needs its step and its move")
	}
	_, err := s.Load()
	return err
}

// Load is the step the record says the task entered, with its data.
func (s *Stepped) Load() (worker.Step, error) { return worker.Load(s.Step, s.Data) }

// adds a step, for the calls it makes to name.
func (*Stepped) adds() string { return kindStep }
