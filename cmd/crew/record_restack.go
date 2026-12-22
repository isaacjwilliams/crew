package main

import "errors"

// Restack, a restack record, is a clean restack crew has started: the rebase
// it makes of the task's branch, on a detached HEAD, and what it records once
// that's done. crew restack writes it, and so does the driver's base check
// (driver.checkBase), under the ledger lock before the rebase starts, and a
// restack_ended record settles it. While it's open, no session starts in the
// task's worktree (launchSession), and the next crew restack finishes it
// (finishCutShort), or the next base check does (driver.settleRebase), so a
// restack crew was stopped in is never lost and never made twice.
//
// crew restack records the task's new base once origin has the rebase, and the
// driver once the branch here does. A restack holds no rebased commit: once
// origin's branch holds Onto, origin has the rebase, and the branch here moves
// to origin's tip.
type Restack struct {
	Reason   string `json:"reason"`             // why it's needed: restackReason's answer
	Branch   string `json:"branch"`             // the task's branch
	From     string `json:"from"`               // the branch's tip before the rebase
	Base     string `json:"base"`               // the task's base then
	Cut      string `json:"cut"`                // base_sha then: the last of the parent's commits in the branch
	Onto     string `json:"onto"`               // the commit it's rebased onto: origin's tip of NewBase
	NewBase  string `json:"new_base"`           // the branch the task belongs on now
	Retarget string `json:"retarget,omitempty"` // the base its PR moves to once pushed, if it moves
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

// RestackEnded, a restack_ended record, settles a Restack: origin has its
// rebase (Pushed), or it ended with no push. crew restack then leaves the
// branch where it was; the driver may have moved the branch here, which its
// next push takes to origin. When there was no push because git refused crew
// restack's, Refused holds what git said: a pre-push hook's words, say.
type RestackEnded struct {
	Restack string `json:"restack"` // the Restack record's ID
	Pushed  bool   `json:"pushed,omitempty"`
	Refused string `json:"refused,omitempty"`
}

func (r Record) RestackEnded() *RestackEnded { p, _ := r.Payload.(*RestackEnded); return p }

func (e *RestackEnded) check() error {
	if e.Restack == "" {
		return errors.New("a restack_ended record needs its restack")
	}
	if e.Pushed && e.Refused != "" {
		return errors.New("a restack_ended record says the push went through or was refused, not both")
	}
	return nil
}

func (e *RestackEnded) names() link { return link{e.Restack, kindRestack, "ends"} }
func (*RestackEnded) settles() bool { return true }
func (e *RestackEnded) lines(r Record) []string {
	switch {
	case e.Pushed:
		return settledLines(r, "pushed")
	case e.Refused != "":
		return settledLines(r, "push refused: "+refusal(e.Refused))
	}
	return settledLines(r, "ended with no push")
}

// openRestack is the restack crew is making, or was stopped in, if there is
// one. crew restack takes the task's restack lock before it starts one, and
// settles any open one first, so there's at most one.
func openRestack(records []Record) (Item, bool) {
	for _, i := range items(records, kindRestack) {
		if i.Open() {
			return i, true
		}
	}
	return Item{}, false
}

// restacking says whether a restack is open in d. Records crew can't read
// hold none: a clean restack can't start one in them either (cleanRestack).
func (d Doc) restacking() bool {
	records, _ := d.Records()
	_, open := openRestack(records)
	return open
}
