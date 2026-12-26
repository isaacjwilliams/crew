package main

import "errors"

// CodexStarted, a codex_started record, says a driver is about to run Codex as a
// reviewer. It's committed before the run starts, so a review lists every run it
// took, one whose driver died included. Its ID is the run's: the codex_ended
// record names it.
type CodexStarted struct {
	Step string `json:"step"` // the stepped record of the Reviewing that runs it
}

const kindCodexRun = "a run of Codex"

func init() { registerPayload("codex_started", &CodexStarted{}) }

func (r Record) CodexStarted() *CodexStarted { p, _ := r.Payload.(*CodexStarted); return p }

func (c *CodexStarted) check() error {
	if c.Step == "" {
		return errors.New("a codex_started record needs its step")
	}
	return nil
}

// adds a run of Codex, for its codex_ended record to name.
func (*CodexStarted) adds() string { return kindCodexRun }

func (c *CodexStarted) names() link { return link{c.Step, kindStep, "names"} }
