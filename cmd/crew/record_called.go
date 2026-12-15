package main

import (
	"errors"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// Called, a called record, says crew is about to start an agent call for a
// step. The driver will write it and commit it before the call's process
// starts, so a session is on record before there is one. Its ID is the call's:
// the call_ended record names it. Nothing writes one yet.
type Called struct {
	Step    string     `json:"step"`           // the stepped record of the step that makes the call
	Role    agent.Role `json:"role,omitempty"` // none for a call whose prompt carries all its instructions
	Session string     `json:"session"`        // the session's ID, chosen by crew for a fresh one
	Fresh   bool       `json:"fresh"`          // a new session, not a resumed one
	Worker  bool       `json:"worker"`         // in the task's worker session, not a side call's own
	// What the call asked for: the task's model or agent.Light, and the task's
	// effort. Each is empty for the agent's default.
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"` // Agent.Fingerprint's, which crew only compares
	Host        string `json:"host"`
}

func init() { registerPayload("called", &Called{}) }

const kindCall = "a call"

func (r Record) Called() *Called { p, _ := r.Payload.(*Called); return p }

func (c *Called) check() error {
	switch {
	case c.Step == "" || c.Session == "" || c.Host == "":
		return errors.New("a called record needs its step, its session and its host")
	case !c.Fresh && !c.Worker:
		return errors.New("a called record resumes only the worker session: a side call's is always fresh")
	}
	return nil
}

// adds a call, for its call_ended record to name.
func (*Called) adds() string { return kindCall }

func (c *Called) names() link { return link{c.Step, kindStep, "names"} }
