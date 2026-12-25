package main

import "errors"

// RerunAsked, a rerun_asked record: crew asked GitHub to run the failed jobs of
// a GitHub Actions run again. Refused is what gh said when GitHub didn't take
// it, and empty when it did. crew drive writes one each time it asks.
type RerunAsked struct {
	Run     int    `json:"run"` // the run's ID on GitHub, which its rerun keeps
	Refused string `json:"refused,omitempty"`
}

func init() { registerPayload("rerun_asked", &RerunAsked{}) }

func (r Record) RerunAsked() *RerunAsked { p, _ := r.Payload.(*RerunAsked); return p }

func (a *RerunAsked) check() error {
	if a.Run == 0 {
		return errors.New("a rerun_asked record needs its run")
	}
	return nil
}

// rerunAsked is what came of asking for a rerun of run so far: whether GitHub
// took it, and how many times it didn't.
func rerunAsked(records []Record, run int) (taken bool, refused int) {
	for _, r := range records {
		if a := r.RerunAsked(); a != nil && a.Run == run {
			if a.Refused == "" {
				taken = true
			} else {
				refused++
			}
		}
	}
	return taken, refused
}
