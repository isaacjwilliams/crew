package main

import (
	"errors"
	"time"
)

// CIRerun, a ci_rerun record, is crew's one request that GitHub run the failed
// jobs of a GitHub Actions run again. crew's driver writes it just before it asks,
// so a request that was never sent, or whose answer was lost, counts as made. The
// first driver after that to find GitHub listing no rerun writes one more, with
// Unlisted.
type CIRerun struct {
	Run      int  `json:"run"` // the run's ID on GitHub, which its rerun keeps
	Unlisted bool `json:"unlisted,omitempty"`
}

func init() { registerPayload("ci_rerun", &CIRerun{}) }

func (r Record) CIRerun() *CIRerun { p, _ := r.Payload.(*CIRerun); return p }

func (c *CIRerun) check() error {
	if c.Run == 0 {
		return errors.New("a ci_rerun record needs its run")
	}
	return nil
}

// rerunOf says whether crew has asked GitHub to rerun run, and since when it has
// known that GitHub lists no rerun: zero when it hasn't found that.
func rerunOf(records []Record, run int) (asked bool, unlisted time.Time) {
	for _, r := range records {
		c := r.CIRerun()
		if c == nil || c.Run != run {
			continue
		}
		asked = true
		if c.Unlisted {
			unlisted = r.At
		}
	}
	return asked, unlisted
}
