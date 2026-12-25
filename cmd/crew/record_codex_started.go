package main

import "errors"

// CodexStarted, a codex_started record, says crew is about to run Codex on a
// task's change, as the reviewer beside Claude's. It's committed before Codex
// starts, and its ID names the files Codex writes (codexCallOf). So whichever
// driver finishes the review can say what every run of Codex cost, one under a
// driver that stopped included.
type CodexStarted struct {
	Step   string `json:"step"` // the stepped record of the review's step
	Host   string `json:"host"` // the machine that holds the run's files
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

func init() { registerPayload("codex_started", &CodexStarted{}) }

func (r Record) CodexStarted() *CodexStarted { p, _ := r.Payload.(*CodexStarted); return p }

func (c *CodexStarted) check() error {
	if c.Step == "" || c.Host == "" {
		return errors.New("a codex_started record needs its step and its host")
	}
	return nil
}

func (c *CodexStarted) names() link { return link{c.Step, kindStep, "is a run for"} }
