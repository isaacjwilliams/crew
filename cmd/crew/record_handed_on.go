package main

import (
	"errors"
	"slices"
	"strings"
)

// HandedOn, a handed_on record, leaves a question for the user, saying why: a
// goal lead hands on a worker's question it won't answer itself, with crew
// hand-on. The question stays open.
type HandedOn struct {
	Question string `json:"question"` // the Question record's ID
	Why      string `json:"why"`
}

func init() { registerPayload("handed_on", &HandedOn{}) }

func (r Record) HandedOn() *HandedOn { p, _ := r.Payload.(*HandedOn); return p }

func (h *HandedOn) check() error {
	if h.Question == "" || strings.TrimSpace(h.Why) == "" {
		return errors.New("a handed_on record needs its question and its why")
	}
	return nil
}

func (h *HandedOn) names() link { return link{h.Question, kindQuestion, "hands on"} }
func (*HandedOn) settles() bool { return false }
func (h *HandedOn) lines(r Record) []string {
	return []string{"handed on to the user " + stamp(r) + ": " + h.Why}
}

// WaitsOn is who a question waits on: the one it was asked of, until someone
// hands it on to the user.
func (i Item) WaitsOn() string {
	if slices.ContainsFunc(i.FollowUps, func(r Record) bool { return r.HandedOn() != nil }) {
		return "user"
	}
	return i.Question().For
}
