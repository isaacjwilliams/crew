package main

import (
	"errors"
	"slices"
)

// Restack, a restack record, is a clean restack that a task's driver has started:
// the rebase it makes of the task's branch, on a detached HEAD, and what it records
// of the result once the branch here has it. The driver writes it under the ledger
// lock before the rebase starts (rebaseHere), and a restack_ended record settles it.
// While it's open, no session starts in the task's worktree (launchSession), nor
// does a step's call (mayCall). The next driver settles it (settleRestack), or
// crew restack --finish (finishCutShort), so a restack crew was stopped in is
// never lost and never made twice.
//
// A rebased record follows it with the commit the rebase made. It doesn't say
// which branches have it: takeRebase asks the branch here and origin's.
type Restack struct {
	Reason   string `json:"reason"`             // why it's needed: restackReason's answer
	Parent   string `json:"parent,omitempty"`   // the ID of the task it's stacked on; older records lack it
	Branch   string `json:"branch"`             // the task's branch
	From     string `json:"from"`               // the branch's tip before the rebase
	Base     string `json:"base"`               // the task's base then
	Cut      string `json:"cut"`                // base_sha then: the last of the parent's commits in the branch
	Onto     string `json:"onto"`               // the commit it's rebased onto: origin's tip of NewBase
	NewBase  string `json:"new_base"`           // the branch the task belongs on now
	Retarget string `json:"retarget,omitempty"` // the base its PR moves to, if it moves; only in older records
}

func init() {
	registerPayload("restack", &Restack{})
	registerPayload("restack_ended", &RestackEnded{})
}

const kindRestack = "a restack"

func (r Record) Restack() *Restack { p, _ := r.Payload.(*Restack); return p }

func (r *Restack) check() error {
	for _, v := range []string{r.Reason, r.Branch, r.From, r.Base, r.Cut, r.Onto, r.NewBase} {
		if v == "" {
			return errors.New("a restack record needs its reason, its branch, the bases it moves from and to, and the commits it moves from and onto")
		}
	}
	return nil
}

func (*Restack) adds() string { return kindRestack }

// RestackEnded, a restack_ended record, settles a Restack. The branch here may be
// on its rebase by then, which the driver pushes afterwards.
type RestackEnded struct {
	Restack string `json:"restack"`          // the Restack record's ID
	Pushed  bool   `json:"pushed,omitempty"` // origin has the rebase; only in older records, from when crew restack pushed it first
}

func (r Record) RestackEnded() *RestackEnded { p, _ := r.Payload.(*RestackEnded); return p }

func (e *RestackEnded) check() error {
	if e.Restack == "" {
		return errors.New("a restack_ended record needs its restack")
	}
	return nil
}

func (e *RestackEnded) names() link { return link{e.Restack, kindRestack, "ends"} }
func (*RestackEnded) settles() bool { return true }
func (e *RestackEnded) lines(r Record) []string {
	if e.Pushed {
		return settledLines(r, "pushed")
	}
	return settledLines(r, "ended with no push seen")
}

// endOfRestack is what goes on record when restack, a rebase crew started of t's
// branch, ends. onNewBase says the task is on restack's new base: the branch has
// then followed the last base someone gave the task before restack (BaseFollowed),
// but not one given since.
func (t Task) endOfRestack(restack Record, onNewBase bool) ([]Payload, error) {
	ended := &RestackEnded{Restack: restack.ID}
	if !onNewBase || t.Branch() != restack.Restack().Branch {
		return []Payload{ended}, nil
	}
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	began := slices.IndexFunc(records, func(r Record) bool { return r.ID == restack.ID })
	if followed := followedBase(records[:began]); followed != nil {
		return []Payload{followed, ended}, nil
	}
	return []Payload{ended}, nil
}

// openRestack is the restack crew is making, or was stopped in, if there is
// one. A driver takes the task's worktree lock before it starts one, and settles
// any open one first (holdWorktree), so there's at most one.
func openRestack(records []Record) (Item, bool) {
	for _, i := range items(records, kindRestack) {
		if i.Open() {
			return i, true
		}
	}
	return Item{}, false
}

// restacking says whether a restack is open in d. Records crew can't read
// hold none: a driver can't start one in them either (rebaseHere).
func (d Doc) restacking() bool {
	records, _ := d.Records()
	_, open := openRestack(records)
	return open
}
