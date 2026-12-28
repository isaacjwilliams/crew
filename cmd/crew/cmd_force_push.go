package main

// crew force-push pushes a rebased task branch over the one origin has, with a
// lease. Workers may not run git push --force-with-lease themselves: no
// permission rule can tell a push of their own branch from one that names
// another ref too, so crew names the ref for them.

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func init() {
	addCommand("force-push", cmdForcePush)
	addHelp(helpEntry{
		section: helpTasks,
		order:   185,
		usage:   `crew force-push TASK [SHA]`,
		text: `Push the task's rebased branch over origin's, only
while origin has it at SHA, or doesn't have it yet
when there's no SHA (used by workers)`,
	})
}

// crew force-push TASK [SHA]: forcePush, with SHA as the lease.
func cmdForcePush(c *Crew, args []string) error {
	if len(args) < 1 || len(args) > 2 {
		return usage("crew force-push TASK [SHA]")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	if t.Worktree() == "" {
		return fail("%s has no worktree, so it isn't in flight and has no branch to push", t.ID())
	}
	branch := t.Branch()
	if branch == "" {
		return fail("%s has no branch", t.ID())
	}
	lease := ""
	if len(args) == 2 {
		lease = args[1]
		if !fullSHA.MatchString(lease) {
			return fail("%s isn't a full commit SHA: give the 40 characters 'git rev-parse origin/%s' printed", lease, branch)
		}
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	return c.forcePush(p, t, t.Worktree(), branch, "", lease, os.Stderr)
}

// forcePush runs git push --force-with-lease=<branch>:<lease> origin
// <from>:<branch> in wt, for t's own branch and worktree and no other ref.
// from is what origin's branch moves to: a commit, or the branch here when
// it's empty. The caller reads branch and wt from t, so a push crew makes
// without the ledger lock goes where crew planned it, whatever crew set
// changes meanwhile. With an empty lease, git refuses the push if origin has
// the branch already. forcePush refuses a branch that is the project's default
// branch or another task's, and a worktree that isn't one of the project's,
// since crew set can point a task at any branch or folder. It also refuses to bring back
// a branch that was deleted once its PR opened (refuseIfDeleted). The caller has checked that
// the task has a worktree and a branch, that lease is a full commit SHA or
// empty, and that from is a commit SHA or empty. What git says, a pre-push
// hook's words included, goes to out. Callers include stderr in it,
// since a refusal says "see above" for git's reason.
func (c *Crew) forcePush(p *Project, t Task, wt, branch, from, lease string, out io.Writer) error {
	if branch == p.DefaultBranch() {
		return fail("%s is %s's default branch; crew only force-pushes a task's own branch", branch, p.Name)
	}
	for _, other := range c.tasks(t.Project()) {
		if other.ID() != t.ID() && other.Branch() == branch {
			return fail("%s is %s's branch too; crew only force-pushes a branch no other task has", branch, other.ID())
		}
	}
	// The push spells out the full ref, so git can't read the branch as an
	// option or a short name for another ref. A leading dash, which git branch
	// refuses, or a name check-ref-format refuses (a pattern, a refspec) is
	// no branch a task could have, so it's refused here.
	ref := "refs/heads/" + branch
	if strings.HasPrefix(branch, "-") || !gitOK(p.Repo(), "check-ref-format", ref) {
		return fail("%s isn't a branch name git accepts", branch)
	}
	// The push runs in the task's worktree, so the repo's pre-push hooks check
	// the branch being pushed, not the main checkout. The worktree must be one
	// of the project's, so the push still goes to the project's origin.
	if root, ok := repoRoot(wt); !ok || !sameFile(root, p.Repo()) {
		return fail("%s isn't a worktree of %s's repo %s", wt, p.Name, p.Repo())
	}
	if err := refuseIfDeleted(t, lease); err != nil {
		return err
	}
	if from == "" {
		from = ref
	}
	if err := asksRemote(wt, "origin"); err != nil {
		fmt.Fprintln(out, err)
		return fail("crew couldn't push %s: origin is out of reach; see above for why", branch)
	}
	if !gitTo(out, wt, "push", "--force-with-lease="+ref+":"+lease, "origin", from+":"+ref) {
		return fail("git push refused to move origin's %s; see above for why", branch)
	}
	return nil
}
