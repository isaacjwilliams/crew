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
// branch that disagrees with origin's, or a rebase that stopped. Call it with
// the lock held, once the worker is known to be idle.
//
// When the push fails, it puts the branch back where it was and records
// nothing, so the restack is still due. When GitHub refuses the retarget after
// the push, the retarget alone is still due, for crew tick to try again.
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
	old, err := git(wt, "rev-parse", branch)
	if err != nil {
		return "", fail("can't restack %s: git rev-parse %s failed in %s", t.ID(), branch, wt)
	}
	// No other branch moves with this one, and no commit is squashed, whatever
	// the user's git config says.
	var out bytes.Buffer
	if !gitTo(&out, wt, "rebase", "--no-update-refs", "--no-autosquash", "--onto", r.onto, r.baseSHA) {
		// Read the conflicts before the abort clears them.
		conflicts, _ := git(wt, "diff", "--name-only", "--diff-filter=U")
		gitOK(wt, "rebase", "--abort")
		head, _ := git(wt, "symbolic-ref", "--quiet", "HEAD")
		if tip, _ := git(wt, "rev-parse", "HEAD"); head != branch || tip != old {
			return "", fail("crew's rebase of %s stopped, and git rebase --abort didn't put the branch back at %s: read git status in %s", r.branch, cut(old, 12), wt)
		}
		stopped := "git stopped it: " + lastLine(out.String())
		if conflicts != "" {
			stopped = "it stopped on conflicts in " + strings.ReplaceAll(conflicts, "\n", ", ")
		}
		return fmt.Sprintf("crew tried this restack itself, and %s. crew put your branch back where it was.", stopped), nil
	}
	if err := c.forcePush(p, t, "", r.lease); err != nil {
		// Fetch, so that when origin moved, the next round's prompt and the
		// next try see the branches disagree. Then put the branch back, so the
		// restack is still due.
		gitOK(wt, "fetch", "--quiet", "origin")
		if !gitOK(wt, "reset", "--quiet", "--keep", old) {
			return "", fail("couldn't push %s's restack (%v), nor put %s back at %s: run git reset --keep %s in %s", t.ID(), err, r.branch, cut(old, 12), old, wt)
		}
		return "", fail("couldn't push %s's restack: %v. crew put the branch back where it was, so the restack is still due", t.ID(), err)
	}

	t.Set("base", r.newBase)
	moveBaseSHA(t, r.onto)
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
// either is missing.
func disagreement(t Task, repo string) string {
	b := t.Branch()
	here, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+b+"^{commit}")
	there, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b+"^{commit}")
	if here == "" || there == "" || here == there {
		return ""
	}
	here, there = cut(here, 12), cut(there, 12)
	return fmt.Sprintf("Your branch %s and origin's disagree: it's at %s here and at %s on origin, as last fetched. Bring them together, so the branch holds every commit of both (git log %s..%s lists the ones only origin has), before you push, and push nothing whose lease would drop a commit only origin has.",
		b, here, there, here, there)
}

// lastLine is the last line of out that holds anything.
func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
