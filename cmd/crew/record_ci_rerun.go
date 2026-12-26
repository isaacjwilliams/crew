package main

import (
	"errors"
	"strings"
	"time"
)

// CIRerun, a ci_rerun record, is crew's one request that GitHub run the failed
// jobs of a GitHub Actions run again. crew's driver writes it just before it asks,
// so a request that was never sent, or whose answer was lost, counts as made. The
// first driver after that to find GitHub listing no rerun writes one more, with
// Unlisted.
type CIRerun struct {
	Run      int    `json:"run"`  // the run's ID on GitHub, which its rerun keeps
	Head     string `json:"head"` // the commit it's on, in full
	Unlisted bool   `json:"unlisted,omitempty"`
}

func init() { registerPayload("ci_rerun", &CIRerun{}) }

func (r Record) CIRerun() *CIRerun { p, _ := r.Payload.(*CIRerun); return p }

func (c *CIRerun) check() error {
	switch {
	case c.Run == 0:
		return errors.New("a ci_rerun record needs its run")
	case c.Head == "":
		return errors.New("a ci_rerun record needs the commit its run is on (head)")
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

// rerunHead is the full SHA of commit, a short one, when crew has asked GitHub to
// rerun a run on it, and empty when it hasn't.
func rerunHead(records []Record, commit string) string {
	for _, r := range records {
		if c := r.CIRerun(); c != nil && strings.HasPrefix(c.Head, commit) {
			return c.Head
		}
	}
	return ""
}
