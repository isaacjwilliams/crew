package main

// A clean restack is one crew runs itself, with no session: a rebase git
// makes on its own, in a worktree that holds nothing else, of a branch that
// is the same here and on origin. CI on the pushed commits stands in for the
// checks a session would have run.

import (
	"bytes"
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
// Call it with the ledger lock and t's restack lock held, once the worker is
// idle with its process closed. It lets go of the ledger lock while it pushes,
// and while GitHub retargets the PR, and may return without it.
//
// A restack refused, or cut short, leaves the restack, or only the retarget,
// still due.
func (c *Crew) cleanRestack(p *Project, t Task, r rebase, retargetTo string) (faces string, err error) {
	wt, ref := t.Worktree(), "refs/heads/"+r.branch
	if head, _ := git(wt, "symbolic-ref", "--quiet", "HEAD"); head != ref {
		return fmt.Sprintf("Your worktree doesn't have your branch %s checked out, so crew didn't restack it itself. Read git status, and settle what's there without losing any work, before the restack below.", r.branch), nil
	}
	switch out, err := git(wt, "status", "--porcelain"); {
	case err != nil:
		return "", fail("can't restack %s: git status failed in %s", t.ID(), wt)
	case out != "":
		return uncommittedChanges + " Once they're committed, restack as below.", nil
	}
	if line := disagreement(t, p.Repo()); line != "" {
		return line + " Then restack as below.", nil
	}
	tip, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		return "", fail("can't restack %s: git rev-parse HEAD failed in %s", t.ID(), wt)
	}
	// The rebase runs on a detached HEAD, and the branch moves only once origin
	// has the result. A restack cut short at any point, the process killed
	// included, leaves the branch where it was, so the restack is still due.
	if !switchTo(wt, "", tip, "--detach") {
		return "", fail("can't restack %s: git switch --detach failed in %s", t.ID(), wt)
	}
	// back checks the branch out again, where it was.
	back := func() bool { return switchTo(wt, ref, tip, r.branch) }
	// No other branch moves with this one, and no commit is squashed, whatever
	// the user's git config says.
	var out bytes.Buffer
	if !gitTo(&out, wt, "rebase", "--no-update-refs", "--no-autosquash", "--onto", r.onto, r.baseSHA) {
		// Read the conflicts before the abort clears them.
		conflicts, _ := git(wt, "diff", "--name-only", "--diff-filter=U")
		gitOK(wt, "rebase", "--abort")
		if !back() {
			return "", fail("crew's rebase of %s stopped, and crew couldn't check the branch out again: read git status in %s", r.branch, wt)
		}
		var stopped string
		if conflicts != "" {
			stopped = "it stopped on conflicts in " + strings.ReplaceAll(conflicts, "\n", ", ")
		} else {
			stopped = "git stopped it: " + strings.TrimSuffix(lastLine(out.String()), ".")
		}
		return fmt.Sprintf("crew tried this restack itself, and %s. Your branch is where it was.", stopped), nil
	}
	rebased, err := git(wt, "rev-parse", "HEAD")
	if err != nil {
		back()
		return "", fail("can't restack %s: git rev-parse HEAD failed in %s after the rebase", t.ID(), wt)
	}
	// A rebase drops merge commits, and with them any change made in a merge
	// alone. crew pushes only a rebase that kept the branch's work as it was,
	// by the check the hand-over makes of the evidence.
	if kept, err := (branchWork{since: r.onto, tip: rebased}).unchangedSince(wt, branchWork{since: r.baseSHA, tip: tip}); err != nil || !kept {
		if !back() {
			return "", fail("crew's rebase of %s changed its work, and crew couldn't check the branch out again: read git status in %s", r.branch, wt)
		}
		if err != nil {
			return "", fail("can't restack %s: %v", t.ID(), err)
		}
		return "crew tried this restack itself, and the rebase changed your branch's work: a change made only in a merge commit, say, which a rebase drops. Your branch is where it was. Restack so that it keeps every change it makes.", nil
	}
	// From here, origin decides how the restack ends, and crew asks it without
	// the ledger lock: a push runs the repo's pre-push hooks, which may take
	// minutes. The restack record says what crew is pushing, so that no
	// session starts in the worktree meanwhile (launchSession), and a restack
	// crew is stopped in is finished from it (finishCutShort).
	push, err := addRestackRecord(t, &Restack{Reason: r.reason, Branch: r.branch, From: tip, Base: t.Base(), Cut: r.baseSHA, Onto: r.onto, NewBase: r.newBase, Commit: rebased, Retarget: retargetTo})
	if err != nil {
		back()
		return "", fail("can't restack %s: can't record the restack: %v", t.ID(), err)
	}
	c.commit("restack " + p.Name + "/" + t.ID())
	c.unlock()
	var said bytes.Buffer
	if err := c.forcePush(p, t, rebased, r.lease, io.MultiWriter(&said, os.Stderr)); err != nil {
		// Fetch, so that when origin moved, the next round's prompt and the
		// next try see the branches disagree.
		gitOK(wt, "fetch", "--quiet", "origin")
		backed := back()
		c.endRestack(p, t, push, &RestackEnded{Refused: whatGitSaid(said.String(), err)})
		if !backed {
			return "", fail("couldn't push %s's restack (%v), nor check %s out again: run git switch %s in %s", t.ID(), err, r.branch, r.branch, wt)
		}
		return "", fail("couldn't push %s's restack: %v. The branch is where it was, so the restack is still due", t.ID(), err)
	}
	if err := c.lock(); err != nil {
		return "", fail("pushed %s's restack, but couldn't record it: %v. crew tick records it", t.ID(), err)
	}
	recorded, err := finishRestack(t, push)
	if err != nil {
		return "", err
	}
	c.commit("restack " + p.Name + "/" + t.ID())
	if recorded && retargetTo != "" && t.PR() != "" {
		c.unlock()
		retargetErr := p.retargetPR(t.PR(), retargetTo)
		if err := c.lock(); err != nil {
			return "", fail("restacked %s, but couldn't record its PR's retarget: %v. crew tick makes it again", t.ID(), err)
		}
		switch {
		case retargetErr != nil:
			warn("%s is restacked, but crew couldn't retarget its PR to %s: %v. crew tick tries again", t.ID(), retargetTo, retargetErr)
		// Record nothing of a task that moved on while GitHub answered.
		case t.Status() == PROpen && t.Base() == retargetTo:
			t.Set("retarget_sent", retargetTo)
			t.Set("pr_base", retargetTo)
			t.Log(fmt.Sprintf("retarget (%s): the PR targets %s now", r.reason, retargetTo))
		}
	}
	// The restack ends last, so no session starts while GitHub answers.
	c.endRestack(p, t, push, &RestackEnded{Pushed: true})
	fmt.Printf("%s restacked onto %s, with no session\n", t.ID(), r.newBase)
	return "", nil
}

// finishRestack records what the push of a restack made true, once origin has
// its commit: the branch here moves to it, and the task to its new base. It
// records the base only while the task is as crew read it before the push:
// pr-open, on the branch, the base and the base_sha the restack moves from. A
// task abandoned, set back or moved meanwhile keeps its own, and its log says
// why. It says whether the base is recorded. Call it with the ledger lock
// held; the caller ends the restack once it's done with it.
func finishRestack(t Task, push Record) (recorded bool, err error) {
	rs := push.Restack()
	cantRecord := func(err error) error {
		return fail("pushed %s's restack onto %s, but couldn't record its base (%v). Once the task file can be written, crew tick records it", t.ID(), cut(rs.Onto, 12), err)
	}
	ls, err := t.read()
	if err != nil {
		return false, cantRecord(err)
	}
	if wt := t.Worktree(); !switchTo(wt, "refs/heads/"+rs.Branch, rs.Commit, "-C", rs.Branch, rs.Commit) {
		return false, fail("pushed %s's restack, but couldn't move %s here to %s: run git switch -C %s %s in %s, and crew tick records the restack", t.ID(), rs.Branch, cut(rs.Commit, 12), rs.Branch, rs.Commit, wt)
	}
	line := fmt.Sprintf("restack (%s): crew rebased the branch onto %s at %s and pushed it", rs.Reason, rs.NewBase, cut(rs.Onto, 12))
	switch {
	case t.Base() == rs.NewBase && t.Get("base_sha") == rs.Onto: // recorded before crew was stopped
		return true, nil
	case t.Status() != PROpen || t.Branch() != rs.Branch || t.Base() != rs.Base || t.Get("base_sha") != rs.Cut:
		t.Log(line + ", but the task changed meanwhile, so crew recorded no new base")
		return false, nil
	}
	for _, kv := range restackKeys(ls, rs) {
		ls = setKey(ls, kv[0], kv[1])
	}
	if err := t.writeLines(ls); err != nil {
		return false, cantRecord(err)
	}
	t.Touch()
	t.Log(line)
	return true, nil
}

// finishCutShort finishes a restack crew was stopped in after it recorded the
// restack and before it recorded how the push ended: crew killed, say. Once
// origin has the pushed commit, crew records what the push made true
// (finishRestack), with no second push and no session. Otherwise the push
// never went through: crew gives the restack up, with the branch here checked
// out again where it was, and the restack is still due. Call it with t's
// restack lock held, so that no crew restack is still pushing.
func (c *Crew) finishCutShort(p *Project, t Task, push Record) error {
	rs := push.Restack()
	if !gitOK(p.Repo(), "fetch", "--quiet", "origin") {
		return notYet("crew was stopped in %s's restack, and can't fetch to see whether origin has it", t.ID())
	}
	pushed := gitOK(p.Repo(), "merge-base", "--is-ancestor", rs.Commit, "refs/remotes/origin/"+rs.Branch)
	// The branch moves only once origin has the push, so it's still where it
	// was. A worktree off it otherwise goes to a session (cleanRestack).
	if head, _ := git(t.Worktree(), "symbolic-ref", "--quiet", "HEAD"); !pushed && head == "" {
		switchTo(t.Worktree(), "refs/heads/"+rs.Branch, rs.From, rs.Branch)
	}
	if err := c.lock(); err != nil {
		return err
	}
	if !pushed {
		t.Log(fmt.Sprintf("restack (%s): crew was stopped before its push went through, and gave it up", rs.Reason))
		c.endRestack(p, t, push, &RestackEnded{})
		return nil
	}
	if _, err := finishRestack(t, push); err != nil {
		return err
	}
	c.endRestack(p, t, push, &RestackEnded{Pushed: true})
	return nil
}

// refusedRestack is the run of refused pushes that holds up t's restack: one
// onto the commit its branch belongs on now, while the restack is still due.
func (idx Branches) refusedRestack(t Task, repo string, records []Record) (refusedPush, bool) {
	if idx.restackReason(t, repo) == "" {
		return refusedPush{}, false
	}
	return stuckRestack(records, idx.restackTarget(t, repo))
}

// restackTickDue is whether crew tick runs crew restack --tick for t: crew
// was stopped in a restack of it, or a refused push holds it up. Records crew
// can't read hold neither.
func (idx Branches) restackTickDue(t Task, repo string) bool {
	records, _ := t.Records()
	if _, open := openRestack(records); open {
		return true
	}
	_, refused := idx.refusedRestack(t, repo, records)
	return refused
}

// countRefusedTick records a tick that passed while a refused push holds up
// t's restack, until crew sends a session the restack, after
// refusedPushTicks of them.
func (c *Crew) countRefusedTick(p *Project, idx Branches, t Task) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	if run, refused := idx.refusedRestack(t, p.Repo(), records); !refused || t.Get("restack_sent") == run.onto {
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

// restackKeys is the keys, and their values, that a clean restack records
// in the task's file, whose lines are ls, once origin has it, all in one write.
//   - base and base_sha move together: a task with one of them moved and not
//     the other has no restack due and isn't on its base, so nothing would
//     finish the restack.
//   - the cut base_sha moves from goes to the front of earlier_base_shas, for
//     the evidence from before the move (workIn).
//   - a retarget_sent naming the retarget this restack makes was an earlier
//     restack session's, which didn't make it. It's cleared, so tick tries the
//     retarget again until crew has made it.
func restackKeys(ls []string, rs *Restack) [][2]string {
	record := [][2]string{{"base", rs.NewBase}, {"base_sha", rs.Onto}}
	if earlier := earlierBaseSHAs(ls); earlier != "" {
		record = append(record, [2]string{"earlier_base_shas", earlier})
	}
	if sent, _ := lookupKey(ls, "retarget_sent"); rs.Retarget != "" && sent == rs.Retarget {
		record = append(record, [2]string{"retarget_sent", ""})
	}
	return record
}

// addRestackRecord adds a record of what crew restack did to t's records.
func addRestackRecord(t Task, p Payload) (Record, error) {
	records, err := t.Records()
	if err != nil {
		return Record{}, err
	}
	r := newRecord("crew restack", records)
	r.Payload = p
	return r, t.AddRecords(r)
}

// endRestack settles push as e says, under the ledger lock. When crew can't,
// the restack stays open, and the next crew restack finishes it.
func (c *Crew) endRestack(p *Project, t Task, push Record, e *RestackEnded) {
	e.Restack = push.ID
	err := c.lock()
	if err == nil {
		_, err = addRestackRecord(t, e)
	}
	if err != nil {
		warn("couldn't record how %s's restack ended (%v); the next crew restack finds out", t.ID(), err)
		return
	}
	c.commit("restack " + p.Name + "/" + t.ID())
}

// whatGitSaid is what a refused push printed, for the restack session that
// takes over after refusedPushTicks: its last lines, where a hook's and git's
// own reasons are, or crew's own reason when git never ran.
func whatGitSaid(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if said := strings.Join(lines[max(0, len(lines)-30):], "\n"); said != "" {
		return said
	}
	return err.Error()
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
