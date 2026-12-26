package main

import "errors"

// Rebased, a rebased record, is the commit a Restack's rebase made: the tip the
// task's branch moves to. Whoever began the restack, crew restack or a step's
// base check, writes it once the rebase is made and before any branch moves, here
// or on origin. So when crew was stopped in the restack, a branch has the rebase
// if it holds this commit, and no branch has it while there's no such record
// (takeRebase).
type Rebased struct {
	Restack string `json:"restack"` // the Restack record's ID
	Commit  string `json:"commit"`
}

func init() { registerPayload("rebased", &Rebased{}) }

func (r Record) Rebased() *Rebased { p, _ := r.Payload.(*Rebased); return p }

func (r *Rebased) check() error {
	if r.Restack == "" || r.Commit == "" {
		return errors.New("a rebased record needs its restack and the commit the rebase made")
	}
	return nil
}

func (r *Rebased) names() link { return link{r.Restack, kindRestack, "records the rebase of"} }
func (*Rebased) settles() bool { return false }
func (r *Rebased) lines(rec Record) []string {
	return []string{"rebased to " + cut(r.Commit, 12) + " " + stamp(rec)}
}

// rebasedCommit is the commit that the rebase of restack made, or "" when none is on
// record.
func rebasedCommit(restack Item) string {
	for _, r := range restack.FollowUps {
		if made := r.Rebased(); made != nil {
			return made.Commit
		}
	}
	return ""
}
