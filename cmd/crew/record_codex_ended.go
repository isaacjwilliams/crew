package main

import (
	"errors"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// CodexEnded, a codex_ended record, says what a run of Codex cost, and why its
// report wasn't taken, if it wasn't. The driver that ran it writes it as soon as
// the run ends, so what the run cost is there for the driver that finishes the
// review.
type CodexEnded struct {
	Run string `json:"run"` // the codex_started record
	worker.CodexRun
}

func init() { registerPayload("codex_ended", &CodexEnded{}) }

func (r Record) CodexEnded() *CodexEnded { p, _ := r.Payload.(*CodexEnded); return p }

func (c *CodexEnded) check() error {
	if c.Run == "" || c.Cost == "" {
		return errors.New("a codex_ended record needs its run and its cost")
	}
	return nil
}

func (c *CodexEnded) names() link             { return link{c.Run, kindCodexRun, "ends"} }
func (*CodexEnded) settles() bool             { return true }
func (c *CodexEnded) lines(r Record) []string { return []string{"ended " + stamp(r) + ": " + c.Cost} }
