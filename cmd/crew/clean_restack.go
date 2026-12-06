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
// session. It runs only when nothing needs judgment, and then returns "".
// When something does, it changes nothing, and returns what the session that
// runs r faces instead: uncommitted changes, a worktree off its branch, a
// branch that disagrees with origin's, or a rebase that stopped or would
// drop a merge commit's change. Call it with the lock held, once the worker is
// known to be idle.
//
// The branch moves only once origin has the rebase, so when the push fails,
// or crew is stopped before it's through, the restack is still due. When
// GitHub refuses the retarget after the push, the retarget alone is still
// due, for crew tick to try again.
func (c *Crew) cleanRestack(p *Project, t Task, r rebase, retargetTo string) (faces string, err error) {
	wt, branch := t.Worktree(), "refs/heads/"+r.branch
	if head, _ := git(wt, "symbolic-ref", "--quiet", "HEAD"); head != branch {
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
	back := func() bool { return switchTo(wt, branch, tip, r.branch) }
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
	switch kept, err := (branchWork{r.onto, rebased}).unchangedSince(wt, branchWork{r.baseSHA, tip}); {
	case err != nil || !kept:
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
	if !switchTo(wt, branch, rebased, "-C", r.branch) {
		return "", fail("pushed %s's restack, but couldn't move %s here to %s: run git switch -C %s in %s", t.ID(), r.branch, cut(rebased, 12), r.branch, wt)
	}

	// The base and base_sha go in one write. A task with one of them moved and
	// not the other has no restack due and isn't on its base, so nothing would
	// finish the restack.
	ls, err := t.read()
	if err == nil {
		err = t.writeLines(movedBaseSHA(t, setKey(ls, "base", r.newBase), r.onto))
	}
	if err != nil {
		return "", fail("pushed %s's restack onto %s, but couldn't record its base (%v). Once the task file can be written, record it with crew set %s base %s and crew set %s base_sha %s", t.ID(), cut(r.onto, 12), err, t.ID(), r.newBase, t.ID(), r.onto)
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

// uncommittedChanges tells a worker that its worktree holds changes an earlier
// session didn't commit, which the branch doesn't show.
const uncommittedChanges = "An earlier session left changes uncommitted in your worktree. Read git status and git diff before you act, and carry on from them: don't redo or discard them."

// disagreement tells t's worker that its branch here and origin's, as last
// fetched, are different commits, or nothing when they're the same, or
// either is missing. It says how to bring them together: bring in the changes
// only origin's holds, or, when the branch here holds them all (a rebase not
// yet pushed, say), push it over origin's.
func disagreement(t Task, repo string) string {
	b := t.Branch()
	here, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+b+"^{commit}")
	there, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b+"^{commit}")
	if here == "" || there == "" || here == there {
		return ""
	}
	line := fmt.Sprintf("Your branch %s and origin's disagree: it's at %s here and at %s on origin, as last fetched.", b, cut(here, 12), cut(there, 12))
	// The branch here holds origin's work when replaying that work onto it
	// leaves its tree as it is. Trees, not patches: a rebase that changed
	// nearby lines still holds the work, and a merge's own change counts.
	commits := cut(here, 12) + ".." + cut(there, 12)
	if w, err := workIn(t, repo, there); err == nil {
		if held, err := (branchWork{here, here}).unchangedSince(repo, w); err == nil && held {
			return line + fmt.Sprintf(" Yours holds every change origin's does (a rebase not yet pushed, say), so once it's ready, push it over origin's with `crew force-push %s %s`.", t.ID(), there)
		}
		commits = cut(w.since, 12) + ".." + cut(there, 12)
	}
	return line + fmt.Sprintf(" Origin's holds changes yours doesn't: compare its commits (`git log --oneline %s`) with yours, bring those changes in before you push, and push nothing whose lease would drop them.", commits)
}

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
