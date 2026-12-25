package main

import (
	"errors"
	"time"
)

// RerunAsked, a rerun_asked record: crew asks GitHub to run the failed jobs of a
// GitHub Actions run again. crew drive writes one just before it asks, so a
// request whose answer is lost is still on record, and another, with Taken, once
// GitHub has taken it.
type RerunAsked struct {
	Run   int  `json:"run"` // the run's ID on GitHub, which its rerun keeps
	Taken bool `json:"taken,omitempty"`
}

func init() { registerPayload("rerun_asked", &RerunAsked{}) }

func (r Record) RerunAsked() *RerunAsked { p, _ := r.Payload.(*RerunAsked); return p }

func (a *RerunAsked) check() error {
	if a.Run == 0 {
		return errors.New("a rerun_asked record needs its run")
	}
	return nil
}

// rerunAsked is when crew asked for each rerun of run, oldest first, and whether
// GitHub is known to have taken one.
func rerunAsked(records []Record, run int) (asks []time.Time, taken bool) {
	for _, r := range records {
		if a := r.RerunAsked(); a != nil && a.Run == run {
			if a.Taken {
				taken = true
			} else {
				asks = append(asks, r.At)
			}
		}
	}
	return asks, taken
}
