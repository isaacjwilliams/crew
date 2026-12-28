package main

// A clean restack is one crew runs itself, with no session: a rebase git
// makes on its own, in a worktree that holds nothing else, of a branch that
// is the same here and on origin. CI on the pushed commits stands in for the
// checks a session would have run.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

// cleanRestack runs r in t's worktree, pushes the result with r's lease, and
// moves the task and its PR to retargetTo when that's needed too (afterPush).
// The worker stays the one on record, so its next round resumes its own
// session. It returns "" once it's done. When the restack needs judgment
// instead, it changes nothing and returns what the restack session faces.
//
// Call it with the ledger lock and t's restack lock held, once the worker is
// idle with its process closed. It lets go of the ledger lock while it pushes,
// and while GitHub retargets the PR, and returns holding it again, unless it
// fails because it couldn't take it back. Meanwhile a restack record says what
// crew is doing: no session starts in the worktree while it's open
// (launchSession), and crew restack finishes a restack crew was stopped in
// from it (finishCutShort).
//
// A restack cut short leaves the restack, or only the retarget, still due. One
// whose push git refuses again once refusedPushTicks ticks have passed since
// the first refusal goes to a session, with what git said.
func (c *Crew) cleanRestack(p *Project, t Task, r rebase, retargetTo string) (faces string, err error) {
	wt := t.Worktree()
	if stop, err := r.inTheWay(t, wt); stop.why != "" || err != nil {
		return stop.faces(r.branch), err
	}
	if line := disagreement(t, p.Repo()); line != "" {
		return line + " Then restack as below.", nil
	}
	tip, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return "", fail("can't restack %s: git rev-parse HEAD failed in %s", t.ID(), wt)
	}
	push, err := addRestackRecord(t, r.record(t, tip, retargetTo))
	if err != nil {
		return "", fail("can't restack %s: can't record the restack: %v", t.ID(), err)
	}
	// The branch moves only once origin has the rebase. A restack cut short at
	// any point, the process killed included, leaves the branch where it was, so
	// the restack is still due.
	var said bytes.Buffer
	var refused error
	rebased, stop, err := r.run(t, wt, tip, func(rebased string) error {
		if _, err := addRestackRecord(t, &Rebased{Restack: push.ID, Commit: rebased}); err != nil {
			return fail("can't restack %s: can't record its rebase: %v", t.ID(), err)
		}
		// From here origin decides how the restack ends, and crew asks it without
		// the ledger lock: a push runs the repo's pre-push hooks, which may take
		// minutes.
		c.commit("restack " + p.Name + "/" + t.ID())
		c.unlock()
		if refused = c.forcePush(p, t, wt, r.branch, rebased, r.lease, io.MultiWriter(&said, os.Stderr)); refused != nil {
			// Fetch, so that when origin moved, the next round's prompt and the
			// next try see the branches disagree.
			gitOK(wt, "fetch", "--quiet", "origin")
		}
		return refused
	})
	// A restack that leaves the worktree off its branch stays open, for the next
	// crew restack to put it back.
	_, left := errors.AsType[leftOffBranch](err)
	switch {
	case left && refused != nil:
		return "", fail("couldn't push %s's restack (%v), nor check %s out again: run git switch %s in %s", t.ID(), refused, r.branch, r.branch, wt)
	case left:
		return "", err
	case refused != nil:
		if err := c.endRestack(p, t, push, RestackEnded{Refused: whatGitSaid(said.String(), refused)}, false); err != nil { // takes the lock back
			warn("%v", err)
		} else if run, held := refusedRestack(t, p.Repo()); held && run.ticks >= refusedPushTicks {
			return run.faces(), nil
		}
		return "", fail("couldn't push %s's restack: %v. The branch is where it was, so the restack is still due", t.ID(), refused)
	case err != nil || stop.why != "":
		// Nothing was pushed, and the branch is back where it was.
		if ended := c.endRestack(p, t, push, RestackEnded{}, false); ended != nil {
			return "", ended
		}
		return stop.faces(r.branch), err
	}
	if err := c.lock(); err != nil {
		return "", fail("pushed %s's restack, but couldn't record it: %v. 'crew restack %s --finish' records it", t.ID(), err, c.taskArg(t))
	}
	onNewBase, err := c.finishRestack(t, push, wt, rebased)
	if err != nil {
		return "", err
	}
	if onNewBase && retargetTo != "" && t.PR() != "" {
		if err := c.retargetRestacked(p, t, r.reason, retargetTo); err != nil {
			return "", err
		}
	}
	// The restack ends last, so no session starts while GitHub answers.
	if err := c.endRestack(p, t, push, RestackEnded{Pushed: true}, onNewBase); err != nil {
		return "", err
	}
	fmt.Printf("%s restacked onto %s, with no session\n", t.ID(), r.newBase)
	return "", nil
}

// record is the record of r, about to be made of t's branch, which is at tip.
// retargetTo is the branch t's PR moves to after it, if it moves.
func (r rebase) record(t Task, tip, retargetTo string) *Restack {
	return &Restack{Reason: r.reason, Parent: r.parent, Branch: r.branch, From: tip, Base: t.Base(), Cut: r.baseSHA, Onto: r.onto, NewBase: r.newBase, Retarget: retargetTo}
}

// A rebaseStop is what stopped crew from making a rebase itself, for a session
// to settle. The zero rebaseStop is a rebase nothing stopped.
type rebaseStop struct {
	why    stopReason
	detail string // the files in conflict, or what git said when it stopped
}

type stopReason string

const (
	offItsBranch    stopReason = "the worktree isn't on its branch"
	uncommittedWork stopReason = "the worktree holds uncommitted changes"
	inConflict      stopReason = "the rebase conflicts"
	stoppedByGit    stopReason = "git stopped the rebase"
	workChanged     stopReason = "the rebase changed the branch's work"
)

// faces is what a restack session facing the stop is told, or "" when nothing
// stopped the rebase of branch.
func (s rebaseStop) faces(branch string) string {
	switch s.why {
	case offItsBranch:
		return fmt.Sprintf("Your worktree doesn't have your branch %s checked out, so crew didn't restack it itself. Read git status, and settle what's there without losing any work, before the restack below.", branch)
	case uncommittedWork:
		return uncommittedChanges + " Once they're committed, restack as below."
	case inConflict:
		return fmt.Sprintf("crew tried this restack itself, and it stopped on conflicts in %s. Your branch is where it was.", s.detail)
	case stoppedByGit:
		return fmt.Sprintf("crew tried this restack itself, and git stopped it: %s. Your branch is where it was.", s.detail)
	case workChanged:
		return "crew tried this restack itself, and the rebase changed your branch's work: a change made only in a merge commit, say, which a rebase drops. Your branch is where it was. Restack so that it keeps every change it makes."
	}
	return ""
}

// inTheWay is what stops crew from running r itself in the worktree wt before
// it starts: the worktree isn't on t's branch, or holds uncommitted changes.
func (r rebase) inTheWay(t Task, wt string) (rebaseStop, error) {
	if onBranch(wt, r.branch) != nil {
		return rebaseStop{why: offItsBranch}, nil
	}
	switch out, err := uncommitted(wt); {
	case err != nil:
		return rebaseStop{}, fail("can't restack %s: git status failed in %s", t.ID(), wt)
	case out != "":
		return rebaseStop{why: uncommittedWork}, nil
	}
	return rebaseStop{}, nil
}

// A leftOffBranch is a rebase, or its push, that failed and left the worktree
// off its branch, since crew couldn't check it out again.
type leftOffBranch struct{ error }

// run makes r's rebase of t's branch, which is at tip, on a detached HEAD in the
// worktree wt, and calls onRebased with the result, rebased. onRebased must not
// move the branch here. When git can't make the rebase on its own, or it would
// change the branch's work, run doesn't call onRebased, and stop says why.
//
// When all of it goes through, onRebased included, HEAD stays detached on rebased and
// the branch is still at tip: the caller moves the branch to rebased and checks
// it out. Otherwise run checks the branch out again itself, at tip, and the
// error is a leftOffBranch when it can't.
func (r rebase) run(t Task, wt, tip string, onRebased func(rebased string) error) (rebased string, stop rebaseStop, err error) {
	back := func() bool { return switchTo(wt, "refs/heads/"+r.branch, tip, r.branch) }
	if !switchTo(wt, "", tip, "--detach") {
		if !back() {
			return "", rebaseStop{}, leftOffBranch{fail("can't restack %s: git switch --detach failed in %s, and crew couldn't check the branch out again: read git status there", t.ID(), wt)}
		}
		return "", rebaseStop{}, fail("can't restack %s: git switch --detach failed in %s", t.ID(), wt)
	}
	// No other branch moves with this one, and no commit is squashed, whatever
	// the user's git config says.
	var out bytes.Buffer
	if !gitTo(&out, wt, "rebase", "--no-update-refs", "--no-autosquash", "--onto", r.onto, r.baseSHA) {
		// Read the conflicts before the abort clears them.
		conflicts, _ := git(wt, "diff", "--name-only", "--diff-filter=U")
		gitOK(wt, "rebase", "--abort")
		if !back() {
			return "", rebaseStop{}, leftOffBranch{fail("crew's rebase of %s stopped, and crew couldn't check the branch out again: read git status in %s", r.branch, wt)}
		}
		if conflicts != "" {
			return "", rebaseStop{inConflict, strings.ReplaceAll(conflicts, "\n", ", ")}, nil
		}
		return "", rebaseStop{stoppedByGit, strings.TrimSuffix(lastLine(out.String()), ".")}, nil
	}
	rebased, err = git(wt, "rev-parse", "HEAD")
	if err != nil {
		if !back() {
			return "", rebaseStop{}, leftOffBranch{fail("can't restack %s: git rev-parse HEAD failed in %s after the rebase, and crew couldn't check the branch out again: read git status there", t.ID(), wt)}
		}
		return "", rebaseStop{}, fail("can't restack %s: git rev-parse HEAD failed in %s after the rebase", t.ID(), wt)
	}
	// A rebase drops merge commits, and with them any change made in a merge
	// alone. crew keeps only a rebase that kept the branch's work as it was,
	// by the check the hand-over makes of the evidence.
	if kept, err := (branchWork{since: r.onto, tip: rebased}).unchangedSince(wt, branchWork{since: r.baseSHA, tip: tip}); err != nil || !kept {
		if !back() {
			return "", rebaseStop{}, leftOffBranch{fail("crew's rebase of %s changed its work, and crew couldn't check the branch out again: read git status in %s", r.branch, wt)}
		}
		if err != nil {
			return "", rebaseStop{}, fail("can't restack %s: %v", t.ID(), err)
		}
		return "", rebaseStop{why: workChanged}, nil
	}
	// onRebased runs with the rebase checked out, so that when it pushes, the
	// repo's pre-push hooks check the files being pushed.
	if err := onRebased(rebased); err != nil {
		if !back() {
			return "", rebaseStop{}, leftOffBranch{err}
		}
		return "", rebaseStop{}, err
	}
	return rebased, rebaseStop{}, nil
}

// retargetRestacked points the PR of t, which a clean restack has just moved
// to base, at base too. It lets go of the ledger lock while GitHub answers,
// and returns holding it again, unless it fails because it couldn't take it
// back. A retarget GitHub refused stays due, for crew restack or the task's driver.
func (c *Crew) retargetRestacked(p *Project, t Task, reason, base string) error {
	c.commit("restack " + p.Name + "/" + t.ID())
	// Whether the retarget was recorded makes no difference here: the restack
	// has already said what it did.
	_, refused, err := c.retargetAndRecord(p, t, reason, base)
	if err != nil {
		return fail("restacked %s, but couldn't record its PR's retarget: %v. 'crew restack %s' makes it again", t.ID(), err, c.taskArg(t))
	}
	if refused != nil {
		warn("%s is restacked, but crew couldn't retarget its PR to %s: %v. 'crew restack %s' tries again", t.ID(), base, refused, c.taskArg(t))
	}
	return nil
}

// finishRestack records what the push of a restack made true, once origin has
// the rebase, commit: the branch here moves to it, in the worktree wt, and the
// task to its new base. A task given another branch meanwhile has its worktree
// left on one instead (reattach). It records the base only while the task is as
// the restack found it (pr-open, and branchAsFound): a task abandoned, set back
// or moved meanwhile keeps its own, and its log says why. It says whether the
// task is on the restack's new base now. Call it with the ledger lock held; the
// caller ends the restack once it's done with it.
func (c *Crew) finishRestack(t Task, push Record, wt, commit string) (onNewBase bool, err error) {
	rs := push.Restack()
	cantRecord := func(err error) error {
		return fail("pushed %s's restack onto %s, but couldn't record its base (%v). Once the task file can be written, 'crew restack %s --finish' records it", t.ID(), cut(rs.Onto, 12), err, c.taskArg(t))
	}
	ls, err := t.read()
	if err != nil {
		return false, cantRecord(err)
	}
	left := t.Branch() != rs.Branch
	switch {
	case left && !reattach(t, wt):
		return false, fail("pushed %s's restack, but couldn't check out its new branch, %s: run git switch %s in %s, and 'crew restack %s --finish' records the restack", t.ID(), t.Branch(), t.Branch(), wt, c.taskArg(t))
	case !left && !rs.moveBranch(wt, commit):
		return false, fail("pushed %s's restack, but couldn't move %s here to %s: run git switch -C %s %s in %s, and 'crew restack %s --finish' records the restack", t.ID(), rs.Branch, cut(commit, 12), rs.Branch, commit, wt, c.taskArg(t))
	}
	line := fmt.Sprintf("restack (%s): crew rebased the branch onto %s at %s and pushed it", rs.Reason, rs.NewBase, cut(rs.Onto, 12))
	base, _ := lookupKey(ls, "base")
	baseSHA, _ := lookupKey(ls, "base_sha")
	switch {
	case base == rs.NewBase && baseSHA == rs.Onto:
		// Recorded, Log line and all, before crew was stopped.
		return true, nil
	case t.Status() != PROpen || !rs.branchAsFound(ls):
		t.Log(line + ", but the task changed meanwhile, so crew recorded no new base")
		return false, nil
	}
	if err := rs.recordBase(t, ls, line); err != nil {
		return false, cantRecord(err)
	}
	return true, nil
}

// tipOnOrigin is the tip of the branch on origin, as last fetched, or "" when
// origin has no such branch.
func (rs *Restack) tipOnOrigin(repo string) string {
	tip, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+rs.Branch)
	return tip
}

// partlyIn says whether tip, in repo, holds some of the commits that rs's rebase
// made, but not the last of them, rebased.
func (rs *Restack) partlyIn(repo, tip, rebased string) bool {
	shared, _ := git(repo, "merge-base", tip, rebased)
	// What tip shares with the rebase beyond Onto, the rebase made.
	return shared != "" && shared != rebased && !holds(repo, rs.Onto, shared)
}

// reattach checks t's branch out in the worktree wt when HEAD is detached there.
// A worktree that's on a branch stays on it, whichever it is. It's false when it
// can't.
func reattach(t Task, wt string) bool {
	if on, _ := git(wt, "symbolic-ref", "--quiet", "HEAD"); on != "" {
		return true
	}
	branch := "refs/heads/" + t.Branch()
	tip, err := git(wt, "rev-parse", "--verify", "--quiet", branch)
	return err == nil && switchTo(wt, branch, tip, t.Branch())
}

// moveBranch moves the branch here to commit, and checks it out in the worktree
// wt. It's false when it can't.
func (rs *Restack) moveBranch(wt, commit string) bool {
	return switchTo(wt, "refs/heads/"+rs.Branch, commit, "-C", rs.Branch, commit)
}

// recordBase records in t's file, whose lines are ls, that its branch is on
// rs's new base (restackKeys), and logs line.
func (rs *Restack) recordBase(t Task, ls []string, line string) error {
	for _, kv := range restackKeys(ls, rs) {
		ls = setKey(ls, kv[0], kv[1])
	}
	if err := t.writeLines(ls); err != nil {
		return err
	}
	t.Touch()
	t.Log(line)
	return nil
}

// branchAsFound says whether the task, whose file's lines are ls, is where the
// restack found it: on its branch, its base and the base_sha the restack moves
// from.
func (rs *Restack) branchAsFound(ls []string) bool {
	branch, _ := lookupKey(ls, "branch")
	base, _ := lookupKey(ls, "base")
	baseSHA, _ := lookupKey(ls, "base_sha")
	return branch == rs.Branch && base == rs.Base && baseSHA == rs.Cut
}

// finishCutShort finishes stopped, a restack of t that crew was stopped in: one
// it recorded and never ended, crew killed, say. It keeps a rebase that was made
// (takeRebase), and records what that made true, with no second rebase or push
// and no session:
//   - a crew restack's counts only once origin has it, and is recorded as that
//     crew restack would have (finishRestack);
//   - a base check's counts once the branch here has it, and is recorded as the
//     next driver would (recordSettled): finishRestack records a base only for a
//     handed-over task, and a base check comes before the hand-over.
//
// Otherwise it gives the restack up, which is still due.
//
// Call it with t's restack lock held, so that no crew restack is still at it,
// and without the ledger lock. It returns holding the ledger lock, unless it
// fails.
func (c *Crew) finishCutShort(p *Project, t Task, stopped Item) error {
	rs := stopped.Restack()
	// It changes the worktree before it takes the ledger lock, which checks
	// the host too late for that.
	if err := c.requireHost(); err != nil {
		return err
	}
	if err := c.makeMissingWorktree(p, t); err != nil {
		return err
	}
	// The worktree is the one makeMissingWorktree made sure of, named by the
	// task's ID. The task file may name another by the time the fetch is done.
	wt := p.taskWorktree(t)
	if !gitOK(p.Repo(), "fetch", "--quiet", "origin") && mayBePushed(stopped) {
		return cantSeeOrigin(t, notYet("git fetch failed"))
	}
	rebased, pushed, err := takeRebase(t, wt, stopped, nil)
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	ended, onNewBase := RestackEnded{}, false
	switch {
	case pushesFirst(stopped.Record) && pushed:
		onNewBase, err = c.finishRestack(t, stopped.Record, wt, rebased)
		ended.Pushed = true
	case !pushesFirst(stopped.Record) && rebased != "":
		onNewBase, err = true, rs.recordSettled(t)
	default:
		t.Log(fmt.Sprintf("restack (%s): crew was stopped partway, and gave it up: it found no rebase of its own on origin's branch", rs.Reason))
	}
	if err != nil {
		return err
	}
	return c.endRestack(p, t, stopped.Record, ended, onNewBase)
}

// takeRebase finds the rebase of stopped, a restack of t that crew was stopped
// in, and leaves the worktree wt on a branch. A branch has the rebase when it
// holds the commit on record for it (Rebased). rebased is the tip of the branch
// that has it, or "" when neither does. pushed says that origin has it, as last
// fetched. The branch here moves to rebased, unless t has another branch by now:
// then neither branch moves, and the worktree stays on the one it's on.
//
// It never drops work: when origin has the rebase, or only part of it, and the
// branch here may hold changes that origin's doesn't, takeRebase fails, and
// changes nothing.
//
// unfetched is why origin couldn't be fetched, if it couldn't. takeRebase fails
// with it when only origin can say whether crew restack's push went through: a
// second rebase could never be pushed over the first. Call it with t's worktree
// lock held.
func takeRebase(t Task, wt string, stopped Item, unfetched error) (rebased string, pushed bool, err error) {
	id, rs, made := t.ID(), stopped.Restack(), rebasedCommit(stopped)
	here, _ := git(wt, "rev-parse", "--verify", "--quiet", "refs/heads/"+rs.Branch)
	there := rs.tipOnOrigin(wt)
	pushed = holds(wt, there, made)
	left := t.Branch() != rs.Branch
	// Someone has since taken the rebase's last commits off origin's branch, and
	// the branch here has commits that origin's lacks.
	cutBack := !left && rs.partlyIn(wt, there, made) && !holds(wt, there, here)
	switch {
	case pushed && (left || replaces(wt, stopped.Record, there, here)):
		rebased = there
	case holds(wt, here, made): // the branch here moved, and may hold more than origin's
		rebased = here
	case pushed || cutBack:
		return "", false, fail("crew was stopped in %s's restack after its push, and %s here may hold changes that origin's doesn't. If %s here has commits made since: in %s, move them onto origin/%s. If it's only an older copy, take origin's", id, rs.Branch, rs.Branch, wt, rs.Branch)
	case unfetched != nil && mayBePushed(stopped): // origin may have a rebase crew hasn't seen
		return "", false, cantSeeOrigin(t, unfetched)
	}
	gitOK(wt, "rebase", "--abort") // what git was still making was never pushed
	if left || rebased == "" || rebased == here {
		if !reattach(t, wt) {
			return "", false, fail("crew was stopped in %s's restack, and couldn't check %s out again: read git status in %s", id, t.Branch(), wt)
		}
		return rebased, pushed, nil
	}
	if !rs.moveBranch(wt, rebased) {
		return "", false, fail("crew was stopped in %s's restack after its push, and couldn't move %s here to origin's: read git status in %s", id, rs.Branch, wt)
	}
	return rebased, pushed, nil
}

// cantSeeOrigin is the wait for origin to say whether the crew restack of t that
// crew was stopped in was pushed. why is what kept crew from asking it.
func cantSeeOrigin(t Task, why error) error {
	return fmt.Errorf("crew was stopped in %s's restack, and can't see whether origin has its rebase: %w", t.ID(), why)
}

// pushesFirst says whether whoever made restack pushes its rebase before the
// branch here moves to it, as crew restack does. A base check moves the branch
// here first, and the driver pushes it later.
func pushesFirst(restack Record) bool { return restack.By != byCrewDrive }

// mayBePushed says whether crew may have pushed the rebase of stopped, a restack
// it was stopped in, before the branch here moved to it. Only crew restack pushes
// that early, and only once the rebase is on record.
func mayBePushed(stopped Item) bool {
	return pushesFirst(stopped.Record) && rebasedCommit(stopped) != ""
}

// replaces says whether there, origin's tip, which holds the rebase of stopped,
// can take the place of here, the tip of the branch here, with no work lost.
// crew restack starts only once origin has what it rebases, so its rebase holds
// all of that. Whatever else is here, a commit made since or an older copy of
// the branch, has to be in origin's too (holdsEach).
func replaces(repo string, stopped Record, there, here string) bool {
	if here == "" || pushesFirst(stopped) && gitOK(repo, "merge-base", "--is-ancestor", here, stopped.Restack().From) {
		return true
	}
	shared, _ := git(repo, "merge-base", there, here)
	return shared != "" && holdsEach(repo, there, shared, here)
}

// recordSettled records the base of rs, whose rebase was made: the task's own
// commits start on the commit it moved the branch onto. That holds whatever
// base the task has been given since, so a base set since stays, and only
// base_sha moves. Call it with the ledger lock held.
func (rs *Restack) recordSettled(t Task) error {
	ls, err := t.read()
	if err != nil {
		return err
	}
	base, _ := lookupKey(ls, "base")
	baseSHA, _ := lookupKey(ls, "base_sha")
	if t.Branch() != rs.Branch {
		return nil // rs says nothing of the branch the task has now
	}
	toRecord := *rs
	if base != rs.Base {
		toRecord.NewBase, toRecord.Retarget = base, ""
	}
	if base == toRecord.NewBase && baseSHA == rs.Onto {
		return nil // recorded before crew was stopped
	}
	return toRecord.recordBase(t, ls, fmt.Sprintf("restack (%s): crew was stopped once it had rebased the branch onto %s at %s", rs.Reason, rs.NewBase, cut(rs.Onto, 12)))
}

// restackKeys is the keys, and their values, that a clean restack records in
// the task's file, whose lines are ls, once origin has it, all in one write.
//   - base and base_sha move together: a task with one of them moved and not
//     the other has no restack due and isn't on its base, so nothing would
//     finish the restack.
//   - the cut base_sha moves from goes to the front of earlier_base_shas, for
//     the evidence from before the move (workIn).
//   - a retarget_sent naming the retarget this restack makes was an earlier
//     restack session's, which didn't make it. It's cleared, so crew tries the
//     retarget again until crew has made it.
func restackKeys(ls []string, rs *Restack) [][2]string {
	keys := [][2]string{{"base", rs.NewBase}, {"base_sha", rs.Onto}}
	if earlier := earlierBaseSHAs(ls); earlier != "" {
		keys = append(keys, [2]string{"earlier_base_shas", earlier})
	}
	if sent, _ := lookupKey(ls, "retarget_sent"); rs.Retarget != "" && sent == rs.Retarget {
		keys = append(keys, [2]string{"retarget_sent", ""})
	}
	return keys
}

// addRestackRecord adds a record of what crew restack did to t's records.
// Call it with the ledger lock held.
func addRestackRecord(t Task, p Payload) (Record, error) {
	records, err := t.Records()
	if err != nil {
		return Record{}, err
	}
	r := newRecord("crew restack", records)
	r.Payload = p
	return r, t.AddRecords(r)
}

// addRestackEnd adds the records that end push (endOfRestack), all in one write.
// Call it with the ledger lock held.
func addRestackEnd(t Task, push Record, ended RestackEnded, onNewBase bool) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	ends, err := t.endOfRestack(push, ended, onNewBase)
	if err != nil {
		return err
	}
	before := len(records)
	for _, end := range ends {
		r := newRecord("crew restack", records)
		r.Payload = end
		records = append(records, r)
	}
	return t.AddRecords(records[before:]...)
}

// endRestack settles push as ended says: whether origin has its rebase, or
// what git said when it refused the push. onNewBase says the task is on push's
// new base (endOfRestack). It commits the ledger, and takes the ledger lock, if
// the caller doesn't hold it. When it can't record the end, the restack stays
// open, and the next crew restack finishes it.
func (c *Crew) endRestack(p *Project, t Task, push Record, ended RestackEnded, onNewBase bool) error {
	err := c.lock()
	if err == nil {
		err = addRestackEnd(t, push, ended, onNewBase)
	}
	if err != nil {
		return fail("couldn't record how %s's restack ended (%v); the next crew restack finds out", t.ID(), err)
	}
	c.commit("restack " + p.Name + "/" + t.ID())
	return nil
}

// uncommittedChanges tells a worker that its worktree holds changes an earlier
// session didn't commit, which the branch doesn't show.
const uncommittedChanges = "An earlier session left changes uncommitted in your worktree. Read git status and git diff before you act, and carry on from them: don't redo or discard them."

// switchTo runs git switch with args in wt, and says whether HEAD is then on
// head (a branch's full ref, or "" for a detached HEAD) at commit. It reads
// where HEAD is, not git's exit status: a post-checkout hook that fails makes
// switch fail once the switch is made. The hook's words go to crew's output.
func switchTo(wt, head, commit string, args ...string) bool {
	gitRun(wt, append([]string{"switch", "--quiet"}, args...)...)
	on, _ := git(wt, "symbolic-ref", "--quiet", "HEAD")
	at, _ := git(wt, "rev-parse", "HEAD")
	return on == head && at == commit
}

// lastLine is the last line of out that holds anything.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
