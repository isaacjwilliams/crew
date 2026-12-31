package main

import (
	"errors"
	"strings"
)

// UserDecided, a user_decided record, is the user's decision on a review
// finding or, when Undone, takes back one the user didn't make. The driver writes
// it, for each decision Answering returned or took back (userDecisions), and crew
// migrate from a finding's Decision line. A later one for the same finding stands
// in its place.
type UserDecided struct {
	Finding  string `json:"finding"` // the finding record's ID
	Decision string `json:"decision,omitempty"`
	Undone   bool   `json:"undone,omitempty"`
}

func init() { registerPayload("user_decided", &UserDecided{}) }

func (r Record) UserDecided() *UserDecided { p, _ := r.Payload.(*UserDecided); return p }

// check says what's missing from a user_decided record or wrong with it.
func (d *UserDecided) check() error {
	switch {
	case d.Finding == "":
		return errors.New("a user_decided record needs its finding")
	case d.Undone && d.Decision != "":
		return errors.New("an undone user_decided record has no decision")
	case !d.Undone && strings.TrimSpace(d.Decision) == "":
		return errors.New("a user_decided record needs the user's decision, or undone")
	}
	return nil
}

func (d *UserDecided) names() link { return link{d.Finding, kindFinding, "names"} }
