package main

// A clean restack is one crew runs itself, with no session: a rebase git
// makes on its own, in a worktree that holds nothing else, of a branch that
// is the same here and on origin. CI on the pushed commits stands in for the
// checks a session would have run.

import (
	"bytes"
	"fmt"
	"strings"
)

// cleanRestack runs r in t's worktree, pushes the result with r's lease, and
// moves the task and its PR to retargetTo when that's needed too (afterPush).
// The worker stays the one on record, so its next round resumes its own
// session. It returns "" once it's done. When the restack needs judgment
// instead, it changes nothing and returns what the restack session faces.
// Call it with the lock held, once the worker is idle with its process closed.
//
// A restack cut short leaves the restack, or only the retarget, still due.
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
	record, err := restackRecord(t, r, retargetTo)
	if err != nil {
		return "", fail("can't restack %s: can't read its task file: %v", t.ID(), err)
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
	if err := c.forcePush(p, t, rebased, r.lease); err != nil {
		// Fetch, so that when origin moved, the next round's prompt and the
		// next try see the branches disagree.
		gitOK(wt, "fetch", "--quiet", "origin")
		if !back() {
			return "", fail("couldn't push %s's restack (%v), nor check %s out again: run git switch %s in %s", t.ID(), err, r.branch, r.branch, wt)
		}
		return "", fail("couldn't push %s's restack: %v. The branch is where it was, so the restack is still due", t.ID(), err)
	}
	if !switchTo(wt, ref, rebased, "-C", r.branch) {
		return "", fail("pushed %s's restack, but couldn't move %s here to %s: run git switch -C %s in %s", t.ID(), r.branch, cut(rebased, 12), r.branch, wt)
	}

	ls, err := t.read()
	if err == nil {
		for _, kv := range record {
			ls = setKey(ls, kv[0], kv[1])
		}
		err = t.writeLines(ls)
	}
	if err != nil {
		sets := make([]string, len(record))
		for i, kv := range record {
			sets[i] = strings.TrimSpace("crew set " + t.ID() + " " + kv[0] + " " + kv[1])
		}
		return "", fail("pushed %s's restack onto %s, but couldn't record its base (%v). Once the task file can be written, record it with %s", t.ID(), cut(r.onto, 12), err, strings.Join(sets, "; "))
	}
	line := fmt.Sprintf("restack (%s): crew rebased the branch onto %s at %s and pushed it", r.reason, r.newBase, cut(r.onto, 12))
	if retargetTo != "" && t.PR() != "" {
		if err := p.retargetPR(t.PR(), retargetTo); err != nil {
			warn("%s is restacked, but crew couldn't retarget its PR to %s: %v. crew tick tries again", t.ID(), retargetTo, err)
			line += "; its PR still targets " + t.Get("pr_base")
		} else {
			t.Set("retarget_sent", retargetTo)
			t.Set("pr_base", retargetTo)
			line += "; the PR targets " + retargetTo + " now"
		}
	}
	t.Touch()
	t.Log(line)
	c.commit("restack " + p.Name + "/" + t.ID())
	fmt.Printf("%s restacked onto %s, with no session\n", t.ID(), r.newBase)
	return "", nil
}

// restackRecord is the keys, and their values, that a clean restack records
// in t's file once origin has it, all in one write. They're worked out before
// the push, from a file crew could read, so a write that fails after it can
// say what to record.
//   - base and base_sha move together: a task with one of them moved and not
//     the other has no restack due and isn't on its base, so nothing would
//     finish the restack.
//   - the cut base_sha moves from goes to the front of earlier_base_shas, for
//     the evidence from before the move (workIn).
//   - a retarget_sent naming the retarget this restack makes was an earlier
//     restack session's, which didn't make it. It's cleared, so tick tries the
//     retarget again until crew has made it.
func restackRecord(t Task, r rebase, retargetTo string) ([][2]string, error) {
	ls, err := t.read()
	if err != nil {
		return nil, err
	}
	record := [][2]string{{"base", r.newBase}, {"base_sha", r.onto}}
	if earlier := earlierBaseSHAs(ls); earlier != "" {
		record = append(record, [2]string{"earlier_base_shas", earlier})
	}
	if sent, _ := lookupKey(ls, "retarget_sent"); retargetTo != "" && sent == retargetTo {
		record = append(record, [2]string{"retarget_sent", ""})
	}
	return record, nil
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
