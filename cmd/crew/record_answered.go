package main

import (
	"errors"
	"strings"
)

// Answered, an answered record, settles a question, with what settled it: its
// answer, from crew answer, or the worker moving on, for a nudge question crew
// settle settles.
type Answered struct {
	Question string `json:"question"` // the Question record's ID
	Text     string `json:"text"`
}

func init() { registerPayload("answered", &Answered{}) }

func (r Record) Answered() *Answered { p, _ := r.Payload.(*Answered); return p }

func (a *Answered) check() error {
	if a.Question == "" || strings.TrimSpace(a.Text) == "" {
		return errors.New("an answered record needs its question and its text")
	}
	return nil
}

func (a *Answered) names() link             { return link{a.Question, kindQuestion, "names"} }
func (*Answered) settles() bool             { return true }
func (a *Answered) lines(r Record) []string { return settledLines(r, a.Text) }
