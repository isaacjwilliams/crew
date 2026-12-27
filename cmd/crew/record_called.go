package main

import (
	"errors"
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// Called, a called record, says crew is about to start an agent call for a
// step. It's committed before the call's process starts, so a session is on
// record before there is one. Its ID is the call's: the call_ended record names
// it.
//
// A call runs in the task's worker session, or is a side call, in a session of
// its own. Only a side call whose return crew refused has its session resumed,
// by the step's next call.
type Called struct {
	Step    string     `json:"step"`           // the stepped record of the step that makes the call
	Role    agent.Role `json:"role,omitempty"` // none for a call whose prompt carries all its instructions
	Session string     `json:"session"`        // the session's ID, chosen by crew for a fresh one
	Fresh   bool       `json:"fresh"`          // a new session, not a resumed one
	Worker  bool       `json:"worker"`         // in the task's worker session, not a side call
	// What the call asked for: the task's model or agent.Light, and the task's
	// effort. Each is empty for the agent's default.
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
	// Fingerprint is Agent.Fingerprint's for the role. Once it changes, the role
	// loads something else, so the next call starts a fresh session.
	Fingerprint string `json:"fingerprint,omitempty"`
	Host        string `json:"host"`
	Head        string `json:"head,omitempty"` // the branch's head as the call starts, in full
	// Range is what a reviewer's call was asked to read, none for any other call.
	Range reviewRange `json:"range,omitzero"`
	// Notes are the followed_up records of the notes its prompt holds. None has
	// reached the worker until a record says the call took it in.
	Notes []string `json:"notes,omitempty"`
}

func init() { registerPayload("called", &Called{}) }

const kindCall = "a call"

func (r Record) Called() *Called { p, _ := r.Payload.(*Called); return p }

func (c *Called) check() error {
	if c.Step == "" || c.Session == "" || c.Host == "" {
		return errors.New("a called record needs its step, its session and its host")
	}
	if len(c.Notes) > 0 && !c.Worker {
		return errors.New("a called record of a side call names no notes: only the worker is told them")
	}
	return nil
}

func (c *Called) checkAmong(byID map[string]Record) error {
	for _, id := range c.Notes {
		if !byID[id].FollowedUp().holdsNote() {
			return fmt.Errorf("its prompt holds %s, which isn't a note", id)
		}
	}
	return nil
}

// adds a call, for its call_ended record to name.
func (*Called) adds() string { return kindCall }

func (c *Called) names() link { return link{c.Step, kindStep, "names"} }
