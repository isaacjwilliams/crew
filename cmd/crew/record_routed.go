package main

import "errors"

// Routed, a routed record, says crew goal followup sent a question to the
// task's goal lead. The question stays open.
type Routed struct {
	Question string `json:"question"` // the Question record's ID
}

func init() { registerPayload("routed", &Routed{}) }

func (r Record) Routed() *Routed { p, _ := r.Payload.(*Routed); return p }

func (rt *Routed) check() error {
	if rt.Question == "" {
		return errors.New("a routed record needs its question")
	}
	return nil
}

func (rt *Routed) names() link          { return link{rt.Question, kindQuestion, "routes"} }
func (*Routed) settles() bool           { return false }
func (*Routed) lines(r Record) []string { return []string{"sent to the goal lead " + stamp(r)} }
