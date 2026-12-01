package main

import (
	"errors"
	"strings"
)

// ToLearn, a to_learn record, adds an item to a draft's Still to learn:
// something its objective or gates rest on that nobody has checked yet. crew
// to-learn writes it.
type ToLearn struct {
	Text string `json:"text"`
}

func init() {
	registerPayload("to_learn", &ToLearn{})
	registerView(learnHeading, withLearning)
}

const kindToLearn = "an item to learn"

func (r Record) ToLearn() *ToLearn { p, _ := r.Payload.(*ToLearn); return p }

func (l *ToLearn) check() error {
	if strings.TrimSpace(l.Text) == "" {
		return errors.New("a to_learn record needs its text")
	}
	return nil
}

func (*ToLearn) adds() string { return kindToLearn }
