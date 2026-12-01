package main

import (
	"errors"
	"strings"
)

// Learned, a learned record, settles a ToLearn item with its answer. crew
// learned writes it. Two clones may each settle one item, and both answers
// are kept.
type Learned struct {
	Item   string `json:"item"` // the ToLearn record's ID
	Answer string `json:"answer"`
}

func init() { registerPayload("learned", &Learned{}) }

func (r Record) Learned() *Learned { p, _ := r.Payload.(*Learned); return p }

func (l *Learned) check() error {
	if l.Item == "" || strings.TrimSpace(l.Answer) == "" {
		return errors.New("a learned record needs its item and its answer")
	}
	return nil
}

func (l *Learned) names() link             { return link{l.Item, kindToLearn, "names"} }
func (*Learned) settles() bool             { return true }
func (l *Learned) lines(r Record) []string { return settledLines(r, l.Answer) }
