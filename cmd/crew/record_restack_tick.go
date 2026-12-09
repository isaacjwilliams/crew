package main

import "strings"

// RestackTick, a restack_tick record, is a run of crew tick that passed while
// a refused push held up the task's restack (refusedRestack), whether that
// tick tried the push again or not. crew restack --tick writes it.
type RestackTick struct{}

func init() {
	registerPayload("restack_tick", &RestackTick{})
}

func (r Record) RestackTick() *RestackTick { p, _ := r.Payload.(*RestackTick); return p }

func (*RestackTick) check() error { return nil }

// refusedPushTicks is how many ticks after the first refusal of a restack's
// push crew stops trying the restack itself and starts a session: about 30
// minutes, at a tick every 3 minutes. crew can't tell a GitHub outage from a
// hook that refuses the branch, so this is what an outage costs before
// sessions start.
const refusedPushTicks = 10

// refusedPush is a run of refused restack pushes: where origin had the branch
// when git refused them, what git said the last time, and how many ticks have
// passed since the first.
type refusedPush struct {
	from, said string
	ticks      int
}

// refusedPushes is the run of refusals the task's restacks end on, if they end
// on one: every refusal since the last push that went through. A restack onto
// another commit, the parent having moved meanwhile, carries the run on. One
// that ended with no push says nothing of whether a push would go through, so
// it neither ends a run nor starts one.
func refusedPushes(records []Record) (run refusedPush, ok bool) {
	from := map[string]string{} // each restack's From, by its ID
	for _, r := range records {
		switch {
		case r.Restack() != nil:
			from[r.ID] = r.Restack().From
		case r.RestackEnded() != nil:
			switch e := r.RestackEnded(); {
			case e.Pushed:
				run, ok = refusedPush{}, false
			case e.Refused != "":
				run.from, run.said, ok = from[e.Restack], e.Refused, true
			}
		case r.RestackTick() != nil && ok:
			run.ticks++
		}
	}
	return run, ok
}

// refusedRestack is the run of refused pushes that holds up t's restack, for a
// task whose restack is due: one that origin's branch is still where the
// refusals left it. Once it isn't, a push went through, a session's say.
// Records crew can't read hold no run.
func refusedRestack(t Task, repo string) (refusedPush, bool) {
	records, _ := t.Records()
	run, ok := refusedPushes(records)
	if !ok {
		return refusedPush{}, false
	}
	tip, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+t.Branch()+"^{commit}")
	return run, tip == run.from
}

// refusal is the line of what git push said that says why it was refused: the
// first that isn't git's "To <remote>". A pre-push hook's own words come
// first, and git's "error: failed to push" last.
func refusal(said string) string {
	for l := range strings.SplitSeq(said, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "To ") {
			return l
		}
	}
	return "git push said nothing"
}
