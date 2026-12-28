package main

import "errors"

// BaseGiven, a base_given record, is another base someone gave a task whose
// branch exists: with crew set, or through crew split, which gives what was
// stacked on the split task its last piece. Neither moves the branch, so it may
// still hold commits of the task it was stacked on that the new base lacks. The
// driver takes it there from this record (driver.settleGivenBase).
//
// The base crew records with its own restack isn't one, and nor is a draft's: its
// branch is cut from its base later. A session that has moved the branch itself
// records its base with crew set too. The driver finds that branch starting on the
// base, whichever came first.
type BaseGiven struct {
	From  string `json:"from,omitempty"` // the base it had, if any
	To    string `json:"to,omitempty"`   // the one it was given; empty when its base was cleared
	Start string `json:"start"`          // where the task's own commits started then
	Head  string `json:"head,omitempty"` // the branch's latest commit then; empty when crew couldn't read it, and then crew takes the branch as moved
}

func init() {
	registerPayload("base_given", &BaseGiven{})
	registerPayload("base_call", &BaseCall{})
	registerPayload("base_followed", &BaseFollowed{})
}

const kindBaseGiven = "a given base"

func (r Record) BaseGiven() *BaseGiven { p, _ := r.Payload.(*BaseGiven); return p }

func (g *BaseGiven) check() error {
	if g.Start == "" || g.From == g.To {
		return errors.New("a base_given record needs another base than the task had, and the commit its own work starts at")
	}
	return nil
}

func (*BaseGiven) adds() string { return kindBaseGiven }

// BaseCall, a base_call record, is a call sent to move the branch to a given base.
// The base is still to be followed: the call may leave the branch off it.
type BaseCall struct {
	Given   string   `json:"given"`             // the BaseGiven record's ID
	Onto    string   `json:"onto"`              // the commit the call was to move the branch to
	Leaves  []string `json:"leaves,omitempty"`  // the commits it was to leave: the last ones the branch had of the other bases
	Stopped bool     `json:"stopped,omitempty"` // the call came because crew's own rebase onto the base stopped
}

func (r Record) BaseCall() *BaseCall { p, _ := r.Payload.(*BaseCall); return p }

func (c *BaseCall) check() error {
	if c.Given == "" || c.Onto == "" {
		return errors.New("a base_call record needs its base_given, and the commit the branch was to move to")
	}
	return nil
}

func (c *BaseCall) names() link { return link{c.Given, kindBaseGiven, "follows"} }
func (*BaseCall) settles() bool { return false }
func (*BaseCall) lines(r Record) []string {
	return []string{"sent to a call that moves the branch there " + stamp(r)}
}

// BaseFollowed, a base_followed record, settles a BaseGiven and those before it: the
// driver, or crew sync in a pause, found the branch on the task's base, or a rebase of
// crew's own put it there.
// That holds for good: the branch keeps its clean restacks, whatever its new parent's
// branch drops later, and what becomes of its old parent's no longer matters.
type BaseFollowed struct {
	Given string `json:"given"` // the BaseGiven record's ID
}

func (r Record) BaseFollowed() *BaseFollowed { p, _ := r.Payload.(*BaseFollowed); return p }

func (f *BaseFollowed) check() error {
	if f.Given == "" {
		return errors.New("a base_followed record needs its base_given")
	}
	return nil
}

func (f *BaseFollowed) names() link { return link{f.Given, kindBaseGiven, "follows"} }
func (*BaseFollowed) settles() bool { return true }
func (*BaseFollowed) lines(r Record) []string {
	return settledLines(r, "the branch is on the task's base")
}

// followedBase settles the last base in records that someone gave the task, now that
// the branch is on the task's base. It's nil when nobody gave it one, or that's settled.
func followedBase(records []Record) *BaseFollowed {
	given := items(records, kindBaseGiven)
	if n := len(given); n > 0 && given[n-1].Open() {
		return &BaseFollowed{Given: given[n-1].ID}
	}
	return nil
}

// giveBase sets t's base to another branch, as someone told the crew command by to,
// and records that they did (BaseGiven) once t has a branch. The record comes first:
// should the base not be written, t still has the base its branch was built on, and
// the driver finds it there. Call it with the ledger lock held.
func (c *Crew) giveBase(t Task, by, to string) error {
	from := t.Base()
	if to != from && t.Get("base_sha") != "" { // it has one once crew made its branch
		records, err := t.Records()
		if err != nil {
			return err
		}
		given := &BaseGiven{From: from, To: to, Start: t.Get("base_sha")}
		if p, err := c.ledgerProject(t.Project()); err == nil {
			given.Head, _ = git(p.Repo(), "rev-parse", "--verify", "--quiet", "refs/heads/"+t.Branch())
			given.Start = startOn(t, from, p.Repo())
		}
		r := newRecord(by, records)
		r.Payload = given
		if err := t.AddRecords(r); err != nil {
			return err
		}
	}
	return t.Set("base", to)
}
