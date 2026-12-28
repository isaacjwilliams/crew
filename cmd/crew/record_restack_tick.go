package main

import (
	"fmt"
	"strings"
)

// RestackTick, a restack_tick record, is a run of crew tick that passed while
// a refused push held up the task's restack (refusedRestack), whether that
// tick tried the push again or not. Only restackByWorker writes it,
// and no command runs that any more.
type RestackTick struct{}

func init() {
	registerPayload("restack_tick", &RestackTick{})
}

func (r Record) RestackTick() *RestackTick { p, _ := r.Payload.(*RestackTick); return p }

func (*RestackTick) check() error { return nil }

// refusedPushTicks is how many ticks after the first refusal of a restack's
// push crew sends the restack to a session if git refuses the push once more:
// about 30 minutes, at a tick every 3 minutes. crew can't tell a GitHub outage from a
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
// on one: every refusal since a push last went through. crew pushes a restack
// only from where origin has the branch (disagreement), so a refusal from
// another commit means someone's push, a session's say, went through since
// the last one, and starts a fresh run. A restack onto another commit, the
// parent having moved meanwhile, carries the run on. One that ended with no
// push says nothing of whether a push would go through, so it neither ends a
// run nor starts one.
func refusedPushes(records []Record) (run refusedPush, ok bool) {
	from := map[string]string{} // each restack's From, by its ID
	for _, r := range records {
		switch p := r.Payload.(type) {
		case *Restack:
			from[r.ID] = p.From
		case *RestackEnded:
			switch {
			case p.Pushed: // ends the run
				run, ok = refusedPush{}, false
			case p.Refused != "": // starts a run, or carries it on
				if !ok || from[p.Restack] != run.from {
					run = refusedPush{from: from[p.Restack]}
				}
				run.said, ok = p.Refused, true
			}
		case *RestackTick: // counts only within a run
			if ok {
				run.ticks++
			}
		}
	}
	return run, ok
}

// faces is what a restack session faces once git has refused crew's push of
// the restack for refusedPushTicks ticks.
func (run refusedPush) faces() string {
	return fmt.Sprintf("crew tried this restack itself, and git refused its push each time, for %d ticks. The last time, it said:\n\n%s\n\nYour branch is where it was. Find out why git refuses the push and settle it, then restack as below.", run.ticks, blockquote(run.said))
}

// refusedRestack is the run of refused pushes that holds up t's restack, if
// the restack is still due: it holds while origin's branch is where the
// refusals left it. Once it isn't there, a push went through, a session's
// say. The caller checks the restack is still due. Records crew can't read
// hold no run.
func refusedRestack(t Task, repo string) (refusedPush, bool) {
	records, _ := t.Records()
	run, ok := refusedPushes(records)
	if !ok {
		return refusedPush{}, false
	}
	tip, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+t.Branch()+"^{commit}")
	return run, tip == run.from
}

// countRefusedTick records a tick that passed while a refused push holds up
// t's restack, up to refusedPushTicks: from then on, the next refusal sends
// the restack to a session, and more ticks change nothing.
func (c *Crew) countRefusedTick(p *Project, idx Branches, t Task) error {
	repo := p.Repo()
	run, refused := refusedRestack(t, repo)
	if !refused || run.ticks >= refusedPushTicks || idx.restackReason(t, repo) == "" {
		return nil
	}
	if err := c.lock(); err != nil {
		return err
	}
	if _, err := addRestackRecord(t, &RestackTick{}); err != nil {
		return err
	}
	c.commit("restack tick " + p.Name + "/" + t.ID())
	return nil
}

// whatGitSaid is what a refused push printed, as a restack_ended record keeps
// it: its last 30 lines, enough for a hook's reasons and git's own, or crew's
// own reason when git printed nothing.
func whatGitSaid(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if said := strings.Join(lines[max(0, len(lines)-30):], "\n"); said != "" {
		return said
	}
	return err.Error()
}

// refusal is the line of what git push said that says why it was refused: the
// last before git's own "error: failed to push", where a hook ends with its
// verdict and git names the ref it rejected, and why. It passes over git's
// "To <remote>" and "hint:" lines.
func refusal(said string) string {
	why := ""
	for l := range strings.SplitSeq(said, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "error: failed to push") && why != "" {
			break
		}
		if l != "" && !strings.HasPrefix(l, "To ") && !strings.HasPrefix(l, "hint:") {
			why = l
		}
	}
	if why == "" {
		return "git push said nothing"
	}
	return why
}
