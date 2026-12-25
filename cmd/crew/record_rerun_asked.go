package main

import (
	"errors"
	"time"
)

// RerunAsked, a rerun_asked record: crew asks GitHub to run the failed jobs of a
// GitHub Actions run again. crew drive writes it just before it asks, so a
// request whose answer is lost is still on record.
type RerunAsked struct {
	Run int `json:"run"` // the run's ID on GitHub, which its rerun keeps
}

func init() { registerPayload("rerun_asked", &RerunAsked{}) }

func (r Record) RerunAsked() *RerunAsked { p, _ := r.Payload.(*RerunAsked); return p }

func (a *RerunAsked) check() error {
	if a.Run == 0 {
		return errors.New("a rerun_asked record needs its run")
	}
	return nil
}

// rerunAsked is when crew asked GitHub to rerun run, or zero when it hasn't.
func rerunAsked(records []Record, run int) time.Time {
	for _, r := range records {
		if a := r.RerunAsked(); a != nil && a.Run == run {
			return r.At
		}
	}
	return time.Time{}
}
