package main

import (
	"errors"
	"strings"
)

// Concluded, a concluded record, is a spike's conclusion, its answer to its
// question, in a line. crew conclude writes it. A spike may record a better one
// before its hand-over, so the last one stands.
type Concluded struct {
	Conclusion string `json:"conclusion"`
}

func init() {
	registerPayload("concluded", &Concluded{})
	registerView(conclusionHeading, withConclusion)
}

func (r Record) Concluded() *Concluded { p, _ := r.Payload.(*Concluded); return p }

func (c *Concluded) check() error {
	if strings.TrimSpace(c.Conclusion) == "" {
		return errors.New("a concluded record needs its conclusion")
	}
	return nil
}
