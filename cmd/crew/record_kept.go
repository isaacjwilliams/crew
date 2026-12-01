package main

import "errors"

// Kept, a kept record, settles a suggestion the user kept, once the lead has
// written it into memory.md. crew keep writes it.
type Kept struct {
	Suggestion string `json:"suggestion"` // the Suggested record's ID
}

func init() { registerPayload("kept", &Kept{}) }

func (r Record) Kept() *Kept { p, _ := r.Payload.(*Kept); return p }

func (k *Kept) check() error {
	if k.Suggestion == "" {
		return errors.New("a kept record needs its suggestion")
	}
	return nil
}

func (k *Kept) names() link           { return link{k.Suggestion, kindSuggestion, "names"} }
func (*Kept) settles() bool           { return true }
func (*Kept) lines(r Record) []string { return []string{"kept " + stamp(r)} }
