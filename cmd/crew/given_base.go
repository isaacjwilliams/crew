package main

// Taking a task's branch to a base someone gave the task (BaseGiven): whether the
// branch is there, and whether crew can move it itself or that takes a call.

import (
	"fmt"
	"slices"
)

// givenBase is the base someone gave a task last, while its branch isn't known to be
// on it. The task goes one of these ways:
//   - the branch has nothing to leave (nothingToLeave): it follows the base as it
//     follows any parent;
//   - crew can make the rebase itself (crewCanRebase), and does. If that stops, a call
//     takes over;
//   - otherwise a call moves the branch. If it leaves the branch off the base, the task
//     waits for a person (waitsForSomeone).
//
// A task that's with the user waits for a person at once when its PR can't follow, if it
// was built on no task's branch and nobody has moved its branch since (followBase).
type givenBase struct {
	since []Item // the bases given since the branch was last known to be on its base, oldest first
	// parent is the task whose branch it was built on then, if it was stacked on one.
	parent  Task
	stacked bool
	// moved says someone has moved the branch since the first of those bases was given.
	// crew can't tell then where the task's own commits start.
	moved bool
}

// givenBase is the base t was given last, or nil when its branch has followed the last
// one it was given (BaseFollowed), or nobody gave it one.
func (idx Branches) givenBase(t Task, records []Record, repo string) *givenBase {
	given := items(records, kindBaseGiven)
	for i, item := range slices.Backward(given) {
		if !item.Open() {
			given = given[i+1:]
			break
		}
	}
	// giveBase records a base before it sets it. crew was stopped in between for one that
	// comes last and isn't t's base, so t never had it.
	for len(given) > 0 && given[len(given)-1].BaseGiven().To != t.Base() {
		given = given[:len(given)-1]
	}
	if len(given) == 0 || t.Base() == "" {
		return nil
	}
	g := &givenBase{since: given}
	first := g.first()
	g.parent, g.stacked = idx.parentWith(t, first.From)
	gained := func(commit string) bool { return !isAncestor(repo, commit, first.Head) }
	g.moved = !isAncestor(repo, first.Head, "refs/heads/"+t.Branch()) ||
		slices.ContainsFunc(idx.fromOtherBases(t, g, repo), gained)
	return g
}

// whyMove is why t's branch has to move to its base, or "" when it hasn't to. g is the
// base it still has to follow, if any. The branch lacks a new base's commits just as it
// lacks a parent's new ones, so git can't tell whether the parent moved or someone gave
// the task that base (restackReason). The records can.
func (idx Branches) whyMove(t Task, g *givenBase, records []Record, repo string) string {
	reason := idx.restackReason(t, repo)
	hasToLeave := g != nil && (g.stacked || g.moved) // even when its base is no task's branch
	if hasToLeave || reason != "" && idx.notYetOnGivenBase(t, records, repo) {
		return "the task belongs on " + idx.effectiveBase(t) + " now"
	}
	return reason
}

// notYetOnGivenBase says whether someone gave t the base its branch goes to, and neither
// its branch nor its PR has moved since. Its PR alone moves once the branch is there.
func (idx Branches) notYetOnGivenBase(t Task, records []Record, repo string) bool {
	for _, r := range slices.Backward(records) {
		if s := r.Stepped(); s != nil && s.Move == moveBaseChanged {
			return false
		}
		if g := r.BaseGiven(); g != nil {
			return g.To == idx.effectiveBase(t) && isAncestor(repo, g.Head, "refs/heads/"+t.Branch())
		}
	}
	return false
}

// first is the base that took the branch off the one it was built on, and says where
// the branch was then.
func (g *givenBase) first() *BaseGiven { return g.since[0].BaseGiven() }

// latest is the base the task has now.
func (g *givenBase) latest() Item { return g.since[len(g.since)-1] }

// fromOtherBases are the last commits t's branch has of each other base t has had
// since the first one in g. It skips a task stacked on t, whose branch holds t's own.
func (idx Branches) fromOtherBases(t Task, g *givenBase, repo string) []string {
	bases := []string{g.first().From}
	for _, i := range g.since {
		bases = append(bases, i.BaseGiven().To)
	}
	var commits []string
	for _, base := range bases {
		other, ok := idx.parentWith(t, base)
		if base == t.Base() || ok && idx.below(other, t) {
			continue
		}
		if commit := lastCommitOf(t, base, repo); commit != "" {
			commits = append(commits, commit)
		}
	}
	return commits
}

// nothingToLeave says whether t's branch holds no other task's commits that its base
// lacks, so it takes a clean restack at most.
func (idx Branches) nothingToLeave(t Task, g *givenBase, repo string) bool {
	start := g.first().Start
	holdsStart := func(ref string) bool { return isAncestor(repo, start, ref) }
	switch {
	case g.moved:
		return false // crew can't tell
	case g.first().From == t.Base():
		return true // it has the base it was built on back
	case !holdsStart("refs/heads/" + t.Branch()):
		return true // someone moved it off its old parent before the base was given
	}
	return holdsStart("refs/remotes/origin/"+t.Base()) || holdsStart("refs/remotes/origin/"+idx.effectiveBase(t))
}

// startAfterCall is where t's own commits start once a call has put its branch on
// the base g. It's empty while no call has: the branch lacks the commit the call was
// to move it to, or still holds one the call was to leave.
func (idx Branches) startAfterCall(t Task, g *givenBase, repo string) string {
	calls := g.calls()
	if len(calls) == 0 {
		return ""
	}
	call := calls[len(calls)-1]
	start := idx.startFrom(t, call.Onto, repo)
	stillHeld := func(commit string) bool { return heldPast(t, commit, start, repo) }
	if start == "" || slices.ContainsFunc(call.Leaves, stillHeld) {
		return ""
	}
	return start
}

// startFrom is where t's own commits start once its branch has been brought up to onto,
// a commit its base had then. It's empty while the branch neither holds onto nor is on
// the base as it is now, which may have dropped onto since.
func (idx Branches) startFrom(t Task, onto, repo string) string {
	start := lastCommitOf(t, idx.effectiveBase(t), repo)
	switch {
	case isAncestor(repo, onto, start): // on that commit, or on a later one of the base's
		return start
	case isAncestor(repo, onto, "refs/heads/"+t.Branch()):
		return onto // only the base's branch has dropped it since
	case start == idx.restackTarget(t, repo):
		return start
	}
	return ""
}

// heldPast says whether t's branch holds commit, and start doesn't.
func heldPast(t Task, commit, start, repo string) bool {
	return isAncestor(repo, commit, "refs/heads/"+t.Branch()) && !isAncestor(repo, commit, start)
}

// sentToACall is the record that a call was sent to move t's branch to onto, the
// latest commit of the base g. stopped says crew's own rebase there stopped first.
func (idx Branches) sentToACall(t Task, g *givenBase, onto string, stopped bool, repo string) *BaseCall {
	sent := &BaseCall{Given: g.latest().ID, Onto: onto, Stopped: stopped}
	others := append(idx.fromOtherBases(t, g, repo), t.Get("base_sha"))
	for _, i := range g.since {
		others = append(others, i.BaseGiven().Start)
	}
	for _, commit := range others {
		if heldPast(t, commit, onto, repo) && !slices.Contains(sent.Leaves, commit) {
			sent.Leaves = append(sent.Leaves, commit)
		}
	}
	return sent
}

// calls are the calls sent to move the branch to the base, oldest first.
func (g *givenBase) calls() []*BaseCall {
	var calls []*BaseCall
	for _, r := range g.latest().FollowUps {
		calls = append(calls, r.BaseCall()) // a BaseFollowed ends the base's turn (givenBase)
	}
	return calls
}

// crewCanRebase says whether crew can try r, the rebase onto the base, itself: it loses no
// work of another task's. It's false when r is the zero rebase, as it is for a base
// that's no task's branch: crew restacks nothing onto one.
func (g *givenBase) crewCanRebase(r rebase, repo string) bool {
	return r.reason != "" && !g.moved && (!g.stacked || g.parent.Status() == Merged && r.holdsParentsWork(repo))
}

// waitsForSomeone says whether only a person can take the branch to the base: a call
// left it off, and crew can't try r, the rebase there, or its try already stopped.
func (g *givenBase) waitsForSomeone(r rebase, repo string) bool {
	calls := g.calls()
	stopped := slices.ContainsFunc(calls, func(c *BaseCall) bool { return c.Stopped })
	return len(calls) > 0 && (stopped || !g.crewCanRebase(r, repo))
}

// moveTo tells a call what it takes to move the branch to onto, the latest commit of
// base, the task's base now.
func (g *givenBase) moveTo(base, onto string) string {
	if g.moved {
		return fmt.Sprintf("the task's base is %s now: move the branch onto %s, keeping only the task's own commits. Someone has moved the branch since the task was given another base, so crew can't tell which commits those are", base, onto)
	}
	return fmt.Sprintf("the task's base is %s now, and the branch doesn't start there: move it onto %s, keeping only the task's own commits, which come after %s", base, onto, g.first().Start)
}

// settleGivenBase settles the base someone gave the task, if its branch is there: it
// records where the branch starts, and that it followed the base. From then on,
// whatever the new parent's branch drops, in a squash merge say, takes only a clean
// restack, and what becomes of the old parent's takes nothing. It gives back the base
// while the branch isn't there yet, and nil once there's none to follow.
//
// Choose the commit to rebase onto after it, never before: origin's branches can move
// in between. Call it with the ledger lock held.
func (d driver) settleGivenBase(p *Project) (*givenBase, error) {
	t, idx, repo := d.task, d.branches(p.Name), p.Repo()
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	g := idx.givenBase(t, records, repo)
	var start string
	if g == nil || idx.nothingToLeave(t, g, repo) {
		start = idx.restackedOnto(t, repo)
	} else if start = idx.startAfterCall(t, g, repo); start == "" {
		return g, d.noteFirstStart(g)
	}
	// With no base to follow (g is nil), one can still be open: crew set recorded it and
	// never set it, or it was cleared. It's settled only if the branch was just found on
	// the task's base.
	if followed := followedBase(records); followed != nil && (g != nil || start != "") {
		// Settle it before the task's base is recorded. That can change the base, and a
		// driver stopped in between would leave an older one given open, for a second call.
		err := d.record("on its base", func(add func(Payload) Record) error {
			add(followed)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if start == "" {
		return nil, nil
	}
	return nil, d.recordOnBase(idx, start)
}

// noteFirstStart records where the task's own commits started when the first base in g
// was given, unless someone has moved the branch since.
func (d driver) noteFirstStart(g *givenBase) error {
	if g.moved {
		return nil
	}
	return d.recordStart(g.first().Start)
}

// recordStart records start as where the task's own commits start. Call it with the
// ledger lock held.
func (d driver) recordStart(start string) error {
	if start == d.task.Get("base_sha") {
		return nil
	}
	if err := moveBaseSHA(d.task, start); err != nil {
		return err
	}
	return d.commitWrite("where its branch starts")
}

// offBaseGiven is offBase for the task given the base given, if any. When someone has
// moved the branch, crew may find no start to rebase from: the call it goes to finds
// out where that is. A rebase that's due gives the reason a move there does (whyMove).
func (d driver) offBaseGiven(p *Project, given *givenBase) (offBase, error) {
	off, err := d.offBase(p, d.task)
	if given != nil && given.moved {
		err = nil
	}
	if err != nil || off.rebase.reason == "" {
		return off, err
	}
	records, err := d.task.Records()
	if err != nil {
		return off, err
	}
	off.rebase.reason = d.branches(p.Name).whyMove(d.task, given, records, p.Repo())
	return off, nil
}

// leftOffBase is the wait of a task whose branch a call was to take to its base,
// and left off it. Another call would face the same, so crew starts none
// (waitsForSomeone).
func leftOffBase(t Task) wait {
	return wait{"someone to move the branch", fmt.Sprintf(
		"a call left the branch off %s, the task's base; move it there, or give the task another base with 'crew set %s base <branch>'", t.Base(), t.ID())}
}
