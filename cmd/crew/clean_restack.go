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
	wt, ref := t.Worktree(), "refs/heads/"+r.branch
	if faces, err := r.inTheWay(t, wt); faces != "" || err != nil {
		return faces, err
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
	// toSession and refuse end the restack with no push, the branch back where
	// it was: toSession gives a session what it faces, and refuse fails with
	// err.
	toSession := func(why string) (string, error) {
		if err := c.endRestack(p, t, push, RestackEnded{}); err != nil {
			return "", err
		}
		return why, nil
	}
	refuse := func(err error) (string, error) {
		if ended := c.endRestack(p, t, push, RestackEnded{}); ended != nil {
			return "", ended
		}
		return "", err
	}
	// The branch moves only once origin has the rebase. A restack cut short at
	// any point, the process killed included, leaves the branch where it was, so
	// the restack is still due.
	rebased, faces, err := r.run(t, wt, tip)
	if _, off := errors.AsType[offBranch](err); off {
		return "", err // the restack stays open, for the next crew restack to put the worktree back
	}
	if err != nil {
		return refuse(err)
	}
	if faces != "" {
		return toSession(faces)
	}
	// From here origin decides how the restack ends, and crew asks it without
	// the ledger lock: a push runs the repo's pre-push hooks, which may take
	// minutes.
	c.commit("restack " + p.Name + "/" + t.ID())
	c.unlock()
	var said bytes.Buffer
	if err := c.forcePush(p, t, wt, r.branch, rebased, r.lease, io.MultiWriter(&said, os.Stderr)); err != nil {
		// Fetch, so that when origin moved, the next round's prompt and the
		// next try see the branches disagree.
		gitOK(wt, "fetch", "--quiet", "origin")
		if !switchTo(wt, ref, tip, r.branch) {
			return "", fail("couldn't push %s's restack (%v), nor check %s out again: run git switch %s in %s", t.ID(), err, r.branch, r.branch, wt)
		}
		if err := c.endRestack(p, t, push, RestackEnded{Refused: whatGitSaid(said.String(), err)}); err != nil { // takes the lock back
			warn("%v", err)
		} else if run, refused := refusedRestack(t, p.Repo()); refused && run.ticks >= refusedPushTicks {
			return run.faces(), nil
		}
		return "", fail("couldn't push %s's restack: %v. The branch is where it was, so the restack is still due", t.ID(), err)
	}
	if err := c.lock(); err != nil {
		return "", fail("pushed %s's restack, but couldn't record it: %v. crew tick records it", t.ID(), err)
	}
	onNewBase, err := finishRestack(t, push, wt, rebased)
	if err != nil {
		return "", err
	}
	if onNewBase && retargetTo != "" && t.PR() != "" {
		if err := c.retargetRestacked(p, t, r.reason, retargetTo); err != nil {
			return "", err
		}
	}
	// The restack ends last, so no session starts while GitHub answers.
	if err := c.endRestack(p, t, push, RestackEnded{Pushed: true}); err != nil {
		return "", err
	}
	fmt.Printf("%s restacked onto %s, with no session\n", t.ID(), r.newBase)
	return "", nil
}

// record is the record of r, about to be made of t's branch, which is at tip.
// retargetTo is the branch t's PR moves to after it, if it moves.
func (r rebase) record(t Task, tip, retargetTo string) *Restack {
	return &Restack{Reason: r.reason, Branch: r.branch, From: tip, Base: t.Base(), Cut: r.baseSHA, Onto: r.onto, NewBase: r.newBase, Retarget: retargetTo}
}

// inTheWay is what stops crew from running r itself in the worktree wt, as a
// session facing it would be told: the worktree isn't on t's branch, or holds
// uncommitted changes. It's "" when nothing does.
func (r rebase) inTheWay(t Task, wt string) (string, error) {
	if head, _ := git(wt, "symbolic-ref", "--quiet", "HEAD"); head != "refs/heads/"+r.branch {
		return fmt.Sprintf("Your worktree doesn't have your branch %s checked out, so crew didn't restack it itself. Read git status, and settle what's there without losing any work, before the restack below.", r.branch), nil
	}
	switch out, err := uncommitted(wt); {
	case err != nil:
		return "", fail("can't restack %s: git status failed in %s", t.ID(), wt)
	case out != "":
		return uncommittedChanges + " Once they're committed, restack as below.", nil
	}
	return "", nil
}

// An offBranch is a rebase that failed and left the worktree off its branch,
// since crew couldn't check the branch out again.
type offBranch struct{ error }

// run makes r's rebase of t's branch, which is at tip, in the worktree wt. It
// runs on a detached HEAD, so the branch stays where it is: run leaves HEAD
// detached on the result, rebased, for the caller to move the branch to. When
// git can't make the rebase on its own, or it would change the branch's work,
// faces is what a session settling it is told. Then, and when run fails, the
// branch is checked out again, where it was, unless the error is an offBranch.
func (r rebase) run(t Task, wt, tip string) (rebased, faces string, err error) {
	back := func() bool { return switchTo(wt, "refs/heads/"+r.branch, tip, r.branch) }
	if !switchTo(wt, "", tip, "--detach") {
		if !back() {
			return "", "", offBranch{fail("can't restack %s: git switch --detach failed in %s, and crew couldn't check the branch out again: read git status there", t.ID(), wt)}
		}
		return "", "", fail("can't restack %s: git switch --detach failed in %s", t.ID(), wt)
	}
	// No other branch moves with this one, and no commit is squashed, whatever
	// the user's git config says.
	var out bytes.Buffer
	if !gitTo(&out, wt, "rebase", "--no-update-refs", "--no-autosquash", "--onto", r.onto, r.baseSHA) {
		// Read the conflicts before the abort clears them.
		conflicts, _ := git(wt, "diff", "--name-only", "--diff-filter=U")
		gitOK(wt, "rebase", "--abort")
		if !back() {
			return "", "", offBranch{fail("crew's rebase of %s stopped, and crew couldn't check the branch out again: read git status in %s", r.branch, wt)}
		}
		var stopped string
		if conflicts != "" {
			stopped = "it stopped on conflicts in " + strings.ReplaceAll(conflicts, "\n", ", ")
		} else {
			stopped = "git stopped it: " + strings.TrimSuffix(lastLine(out.String()), ".")
		}
		return "", fmt.Sprintf("crew tried this restack itself, and %s. Your branch is where it was.", stopped), nil
	}
	rebased, err = git(wt, "rev-parse", "HEAD")
	if err != nil {
		if !back() {
			return "", "", offBranch{fail("can't restack %s: git rev-parse HEAD failed in %s after the rebase, and crew couldn't check the branch out again: read git status there", t.ID(), wt)}
		}
		return "", "", fail("can't restack %s: git rev-parse HEAD failed in %s after the rebase", t.ID(), wt)
	}
	// A rebase drops merge commits, and with them any change made in a merge
	// alone. crew keeps only a rebase that kept the branch's work as it was,
	// by the check the hand-over makes of the evidence.
	if kept, err := (branchWork{since: r.onto, tip: rebased}).unchangedSince(wt, branchWork{since: r.baseSHA, tip: tip}); err != nil || !kept {
		if !back() {
			return "", "", offBranch{fail("crew's rebase of %s changed its work, and crew couldn't check the branch out again: read git status in %s", r.branch, wt)}
		}
		if err != nil {
			return "", "", fail("can't restack %s: %v", t.ID(), err)
		}
		return "", "crew tried this restack itself, and the rebase changed your branch's work: a change made only in a merge commit, say, which a rebase drops. Your branch is where it was. Restack so that it keeps every change it makes.", nil
	}
	return rebased, "", nil
}

// retargetRestacked points the PR of t, which a clean restack has just moved
// to base, at base too. It lets go of the ledger lock while GitHub answers,
// and returns holding it again, unless it fails because it couldn't take it
// back. A retarget GitHub refused stays due, for crew tick to try again.
func (c *Crew) retargetRestacked(p *Project, t Task, reason, base string) error {
	c.commit("restack " + p.Name + "/" + t.ID())
	refused, err := c.retargetUnlocked(p, t, reason, base)
	if err != nil {
		return fail("restacked %s, but couldn't record its PR's retarget: %v. crew tick makes it again", t.ID(), err)
	}
	if refused != nil {
		warn("%s is restacked, but crew couldn't retarget its PR to %s: %v. crew tick tries again", t.ID(), base, refused)
	}
	return nil
}

// retargetUnlocked points t's PR at base, and records it. It lets go of the
// ledger lock while GitHub answers, and returns holding it again, unless err
// says it couldn't take it back. refused is what gh said when it failed, and
// then nothing is recorded. Nor is anything for a task whose status or PR
// changed meanwhile.
func (c *Crew) retargetUnlocked(p *Project, t Task, reason, base string) (refused, err error) {
	status, pr := t.Status(), t.PR()
	c.unlock()
	refused = p.retargetPR(pr, base)
	if err := c.lock(); err != nil {
		return refused, err
	}
	if refused == nil {
		recordRetarget(t, status, pr, base, reason)
	}
	return refused, nil
}

// finishRestack records what the push of a restack made true, once origin has
// the rebase, commit: the branch here moves to it, in the worktree wt, and the
// task to its new base. It records the base only while the task is as the
// restack found it (taskAsFound): a task abandoned, set back or moved
// meanwhile keeps its own, and its log says why. It says whether the task is
// on the restack's new base now. Call it with the ledger lock held; the caller
// ends the restack once it's done with it.
func finishRestack(t Task, push Record, wt, commit string) (onNewBase bool, err error) {
	rs := push.Restack()
	cantRecord := func(err error) error {
		return fail("pushed %s's restack onto %s, but couldn't record its base (%v). Once the task file can be written, crew tick records it", t.ID(), cut(rs.Onto, 12), err)
	}
	ls, err := t.read()
	if err != nil {
		return false, cantRecord(err)
	}
	// git switch -C moves the branch to commit, and checks it out.
	if !switchTo(wt, "refs/heads/"+rs.Branch, commit, "-C", rs.Branch, commit) {
		return false, fail("pushed %s's restack, but couldn't move %s here to %s: run git switch -C %s %s in %s, and crew tick records the restack", t.ID(), rs.Branch, cut(commit, 12), rs.Branch, commit, wt)
	}
	line := fmt.Sprintf("restack (%s): crew rebased the branch onto %s at %s and pushed it", rs.Reason, rs.NewBase, cut(rs.Onto, 12))
	base, _ := lookupKey(ls, "base")
	baseSHA, _ := lookupKey(ls, "base_sha")
	switch {
	case base == rs.NewBase && baseSHA == rs.Onto:
		// Recorded, Log line and all, before crew was stopped.
		return true, nil
	case !rs.taskAsFound(ls):
		t.Log(line + ", but the task changed meanwhile, so crew recorded no new base")
		return false, nil
	}
	if err := rs.recordBase(t, ls, line); err != nil {
		return false, cantRecord(err)
	}
	return true, nil
}

// onOrigin is origin's tip of the branch, as last fetched, and whether it holds
// the commit rs moved onto: whether the push of rs went through.
func (rs *Restack) onOrigin(repo string) (tip string, pushed bool) {
	tip, _ = git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+rs.Branch)
	return tip, tip != "" && gitOK(repo, "merge-base", "--is-ancestor", rs.Onto, tip)
}

// reattach checks the branch out again, at tip, where it is, when crew was
// stopped while the worktree wt was off it, on a detached HEAD.
func (rs *Restack) reattach(wt, tip string) bool {
	on, _ := git(wt, "symbolic-ref", "--quiet", "HEAD")
	return on != "" || switchTo(wt, "refs/heads/"+rs.Branch, tip, rs.Branch)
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

// taskAsFound says whether the task, whose file's lines are ls, is as the
// restack found it: pr-open, on its branch, its base and the base_sha the
// restack moves from.
func (rs *Restack) taskAsFound(ls []string) bool {
	status, _ := lookupKey(ls, "status")
	branch, _ := lookupKey(ls, "branch")
	base, _ := lookupKey(ls, "base")
	baseSHA, _ := lookupKey(ls, "base_sha")
	return Status(status) == PROpen && branch == rs.Branch && base == rs.Base && baseSHA == rs.Cut
}

// finishCutShort finishes a restack crew was stopped in: one it recorded and
// never ended, crew killed, say. origin decides how it ends. Once origin's
// branch holds the commit the restack moved onto, the push went through: the
// branch here moves to origin's, and crew records what the push made true
// (finishRestack), with no second push and no session. Otherwise crew puts the
// branch back where it was, gives the restack up, and the restack is still due.
// Call it with t's restack lock held, so that no crew restack is still at it,
// and without the ledger lock. It returns holding the ledger lock, unless it
// fails.
func (c *Crew) finishCutShort(p *Project, t Task, push Record) error {
	rs := push.Restack()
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
	if !gitOK(p.Repo(), "fetch", "--quiet", "origin") {
		return notYet("crew was stopped in %s's restack, and can't fetch to see whether origin has it", t.ID())
	}
	// A rebase crew was stopped in never got pushed. Aborting it puts HEAD
	// back where the rebase started: detached, at the branch's old tip.
	gitOK(wt, "rebase", "--abort")
	// Neither the worktree's HEAD nor the branch here says whether the push
	// went through: a worktree made again starts from the branch here, which
	// may be older than origin's.
	tip, pushed := rs.onOrigin(p.Repo())
	if !pushed && !rs.reattach(wt, rs.From) {
		return fail("crew was stopped in %s's restack before its push went through, and couldn't check %s out again: run git switch %s in %s", t.ID(), rs.Branch, rs.Branch, wt)
	}
	if err := c.lock(); err != nil {
		return err
	}
	if !pushed {
		t.Log(fmt.Sprintf("restack (%s): crew was stopped before its push went through, and gave it up", rs.Reason))
		return c.endRestack(p, t, push, RestackEnded{})
	}
	if _, err := finishRestack(t, push, wt, tip); err != nil {
		return err
	}
	return c.endRestack(p, t, push, RestackEnded{Pushed: true})
}

// restackKeys is the keys, and their values, that a clean restack records in
// the task's file, whose lines are ls, once it's made, all in one write.
//   - base and base_sha move together: a task with one of them moved and not
//     the other has no restack due and isn't on its base, so nothing would
//     finish the restack.
//   - the cut base_sha moves from goes to the front of earlier_base_shas, for
//     the evidence from before the move (workIn).
//   - a retarget_sent naming the retarget this restack makes was an earlier
//     restack session's, which didn't make it. It's cleared, so tick tries the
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

// endRestack settles push as ended says: whether origin has its rebase, or
// what git said when it refused the push. It commits the ledger, and takes
// the ledger lock, if the caller doesn't hold it. When it can't record the
// end, the restack stays open, and the next crew restack finishes it.
func (c *Crew) endRestack(p *Project, t Task, push Record, ended RestackEnded) error {
	ended.Restack = push.ID
	err := c.lock()
	if err == nil {
		_, err = addRestackRecord(t, &ended)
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
