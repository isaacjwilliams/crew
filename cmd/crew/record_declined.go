package main

import (
	"errors"
	"strings"
)

// Declined, a declined record, settles a suggestion the user turned down, with
// why. crew decline writes it.
type Declined struct {
	Suggestion string `json:"suggestion"` // the Suggested record's ID
	Reason     string `json:"reason"`
}

func init() { registerPayload("declined", &Declined{}) }

func (r Record) Declined() *Declined { p, _ := r.Payload.(*Declined); return p }

func (d *Declined) check() error {
	if d.Suggestion == "" || strings.TrimSpace(d.Reason) == "" {
		return errors.New("a declined record needs its suggestion and its reason")
	}
	return nil
}

func (d *Declined) names() link { return link{d.Suggestion, kindSuggestion, "names"} }
func (*Declined) settles() bool { return true }
func (d *Declined) lines(r Record) []string {
	return []string{"declined " + stamp(r) + ": " + d.Reason}
}
