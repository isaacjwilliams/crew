package main

import (
	"errors"
	"strings"
)

// Restack, a restack record, is a clean restack crew is pushing: the rebase it
// made of the task's branch, on a detached HEAD, and what it records once
// origin has the result. crew restack writes it before it lets go of the
// ledger lock to push, and a restack_ended record settles it. While it's open,
// no session starts in the task's worktree (launchSession), and the next crew
// restack finishes it (finishCutShort), so a restack crew was stopped in is
// never lost.
type Restack struct {
	Reason   string `json:"reason"`             // why it's needed: restackReason's answer
	Branch   string `json:"branch"`             // the task's branch
	From     string `json:"from"`               // the branch's tip before the rebase
	Base     string `json:"base"`               // the task's base then
	Cut      string `json:"cut"`                // base_sha then: the last of the parent's commits in the branch
	Onto     string `json:"onto"`               // the commit it's rebased onto: origin's tip of NewBase
	NewBase  string `json:"new_base"`           // the branch the task belongs on now
	Commit   string `json:"commit"`             // the rebased commit crew pushes
	Retarget string `json:"retarget,omitempty"` // the base its PR moves to once pushed, if it moves
}

func init() {
	registerPayload("restack", &Restack{})
	registerPayload("restack_ended", &RestackEnded{})
	registerPayload("restack_tick", &RestackTick{})
}

const kindRestack = "a restack"

func (r Record) Restack() *Restack { p, _ := r.Payload.(*Restack); return p }

func (r *Restack) check() error {
	for _, v := range []string{r.Reason, r.Branch, r.From, r.Base, r.Cut, r.Onto, r.NewBase, r.Commit} {
		if v == "" {
			return errors.New("a restack record needs its reason, its branch, the bases and the commits it moves from, onto and to")
		}
	}
	return nil
}

func (*Restack) adds() string { return kindRestack }

// RestackEnded, a restack_ended record, settles a Restack: origin has its
// commit (Pushed), or git refused the push (Refused holds what git said), or
// neither, when crew gave up a restack it was stopped in before its push went
// through, with the branch back where it was. crew restack writes it.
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
		return settledLines(r, "push refused: "+e.Refused)
	}
	return settledLines(r, "given up before the push went through")
}

// RestackTick, a restack_tick record, is a run of crew tick that passed while
// the task's restack is stuck on a refused push (stuckRestack), whether that
// tick tried the push again or not. crew restack --tick writes it.
type RestackTick struct{}

func (r Record) RestackTick() *RestackTick { p, _ := r.Payload.(*RestackTick); return p }

func (*RestackTick) check() error { return nil }

// refusedPushTicks is how many ticks after the first refusal of a restack's
// push crew stops trying it itself and starts a session: about 30 minutes,
// at a tick every 3 minutes. crew can't tell an outage from a hook that
// refuses the branch, so this is what an outage costs before sessions start.
const refusedPushTicks = 10

// refusedPush is a run of refused pushes of restacks onto one commit: what git
// said the last time, and how many ticks have passed since the first.
type refusedPush struct {
	onto, said string
	ticks      int
}

// refusedPushes is the run of refusals the task's restacks end on, if they
// end on one. A run starts at a refusal of a push onto another commit than
// the run before, or the first since a push went through.
func refusedPushes(records []Record) (run refusedPush, ok bool) {
	onto := map[string]string{} // each restack's Onto, by its ID
	for _, r := range records {
		switch {
		case r.Restack() != nil:
			onto[r.ID] = r.Restack().Onto
		case r.RestackEnded() != nil:
			e := r.RestackEnded()
			switch o := onto[e.Restack]; {
			case e.Pushed:
				run, ok = refusedPush{}, false
			case e.Refused == "": // given up: crew learned nothing of the push
			case !ok || run.onto != o:
				run, ok = refusedPush{onto: o, said: e.Refused}, true
			default:
				run.said = e.Refused
			}
		case r.RestackTick() != nil && ok:
			run.ticks++
		}
	}
	return run, ok
}

// stuckRestack is the run of refused pushes t's restack is stuck on: one onto
// target, the commit its branch belongs on now (restackTarget). A restack
// that's no longer due isn't stuck, whatever its records say; the caller
// checks that.
func stuckRestack(records []Record, target string) (refusedPush, bool) {
	run, ok := refusedPushes(records)
	return run, ok && target != "" && run.onto == target
}

// openRestack is the restack crew is pushing, or was stopped in, if there is
// one. crew restack takes the task's restack lock before it writes one, and
// settles it before the next, so there's at most one.
func openRestack(records []Record) (Item, bool) {
	for _, i := range items(records, kindRestack) {
		if i.Open() {
			return i, true
		}
	}
	return Item{}, false
}

// refusal is the line of what git push printed that says why it was refused:
// the first that isn't git's "To <remote>". A pre-push hook's own words come
// first, and git's "error: failed to push" last.
func refusal(said string) string {
	for l := range strings.SplitSeq(said, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "To ") {
			return l
		}
	}
	return "git push said nothing"
}
