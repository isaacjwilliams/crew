package main

import (
	"errors"
	"strings"
)

// Suggested, a suggested record, adds a fact suggested for the project's
// memory.md, which waits on the user until Kept or Declined settles it. crew
// remember writes it.
type Suggested struct {
	Fact   string `json:"fact"`
	Why    string `json:"why"`
	Source string `json:"source"` // who suggested it, as ledgerSource checks it
}

func init() { registerPayload("suggested", &Suggested{}) }

const kindSuggestion = "a memory suggestion"

func (r Record) Suggested() *Suggested { p, _ := r.Payload.(*Suggested); return p }

func (s *Suggested) check() error {
	if strings.TrimSpace(s.Fact) == "" || strings.TrimSpace(s.Why) == "" || s.Source == "" {
		return errors.New("a suggested record needs its fact, its why and its source")
	}
	return nil
}

func (*Suggested) adds() string { return kindSuggestion }
