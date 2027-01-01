package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
)

func init() {
	addCommand("cleanup", cmdCleanup)
	addHelp(helpEntry{
		section: helpTasks,
		order:   430,
		usage:   `crew cleanup TASK|--merged [--project P] [--force]`,
		text: `Remove worktree/local branch of merged tasks and
done spikes`,
	})
}

// crew cleanup TASK|--merged [--force]: ends what a finished task's worker left
// running in the worktree, removes the worktree, and deletes the local branch of a
// task that delivered (merged, or a spike done). --merged cleans up every task that
// delivered. A task it leaves alone is warned of last, "<task>: worktree stays: <why>", and
// the exit code is exitNotYet. crew tick runs it for one task and reads that
// warning, the last line of stderr, to tell the leads why.
func cmdCleanup(c *Crew, args []string) error {
	if err := c.tools.need("git"); err != nil {
		return err
	}
	// It ends processes and removes worktrees before it takes the ledger lock,
	// which checks the host too late for that.
	if err := c.requireHost(); err != nil {
		return err
	}
	arg, proj, force, merged := "", "", false, false
	for len(args) > 0 {
		switch {
		case args[0] == "--force":
			force = true
		case args[0] == "--merged":
			merged = true
		case args[0] == "--project" && len(args) > 1:
			proj, args = args[1], args[1:]
		default:
			arg = args[0]
		}
		args = args[1:]
	}
	var tasks []Task
	if merged {
		p, err := c.oneProject(proj)
		if err != nil {
			return err
		}
		for _, t := range c.tasks(p) {
			if t.Status().Delivered() && t.Worktree() != "" {
				tasks = append(tasks, t)
			}
		}
		if len(tasks) == 0 {
			fmt.Println("Nothing to clean up.")
			return nil
		}
	} else {
		if arg == "" {
			return usage("crew cleanup TASK|--merged [--force]")
		}
		t, err := c.resolveTask(arg)
		if err != nil {
			return err
		}
		tasks = []Task{t}
	}
	var stays []string
	// Warned of after the ledger commits, so these are the last lines of stderr;
	// deferred, so an error on a later task doesn't hide them.
	defer func() {
		for _, line := range stays {
			warn("%s", line)
		}
	}()
	for _, t := range tasks {
		p, err := c.loadProject(t.Project())
		if err != nil {
			return err
		}
		why, err := c.cleanUp(p, t, force)
		if err != nil {
			return err
		}
		if why != "" {
			stays = append(stays, fmt.Sprintf("%s: worktree stays: %s", t.ID(), why))
		}
	}
	if len(stays) > 0 {
		return exitQuietly(exitNotYet)
	}
	return nil
}

// cleanUp closes the background session of a task from before crew ran tasks through
// drivers, ends what the task's worker left running in its worktree, removes the
// worktree and any copies made for a review, and deletes the branch of a task that
// delivered. It says why when it leaves the worktree. While a driven task's driver
// or call runs, it leaves it even with force. Each of those can wait a long time, on
// the session, the processes or the worktree tool's hooks, so they run without the
// ledger lock. t reads its file afresh for each value, so each check after a wait
// sees the task as it is then.
func (c *Crew) cleanUp(p *Project, t Task, force bool) (why string, err error) {
	// Held until the worktree is gone, so no restack works in it and no session
	// starts in it meanwhile.
	held, err := c.worktreeLock(p, t)
	var busy *exitError
	if errors.As(err, &busy) && busy.code == exitNotYet {
		return err.Error(), nil
	}
	if err != nil {
		return "", err
	}
	defer held.Close()
	if t.stepStatus().driven {
		// Held until the worktree is gone, so no driver starts in it meanwhile.
		driving, err := c.driverLock(t)
		if errors.Is(err, errLocked) {
			return "its driver is still running", nil
		}
		if err != nil {
			return "", err
		}
		defer driving.Close()
		if why := c.callRunning(t); why != "" {
			return why, nil
		}
	}
	// Read before anything that waits, so the branch it deletes is the one its
	// worktree was on.
	branch := t.Branch()
	if why := cleanupBlocked(p, t, force); why != "" {
		return why, nil
	}
	// The old session goes first, so it doesn't carry on in a deleted directory, and
	// the worktree tool's remove hooks run without it or the processes it left
	// (closeOldSession says when this can go).
	if session := t.Get("worker_session"); session != "" {
		as, err := c.listAgents()
		if err != nil {
			return fmt.Sprintf("crew can't tell whether its worker is still running: %v", err), nil
		}
		for _, a := range as {
			if a.SessionID == session && !c.removeSession(as, a.ID) {
				return fmt.Sprintf("worker %s is still running (stop it in claude agents)", a.ID), nil
			}
		}
		// The task, or its worktree, may have changed before the session stopped.
		if why := cleanupBlocked(p, t, force); why != "" {
			return why, nil
		}
	}
	removed := worktreeDirs(p, t)
	for _, dir := range removed {
		// Gone already when two spellings of one path were both found.
		if !isDir(dir) {
			continue
		}
		stopProcessesIn(dir)
		refused, err := p.worktreeRemove(dir, force, p.worktreeLog(t))
		if err != nil {
			return "", err
		}
		if refused != "" {
			fmt.Fprintln(os.Stderr, refused)
			return fmt.Sprintf("the worktree tool couldn't remove %s", dir), nil
		}
	}
	// Found by the worktree on record, which goes next. A driver that died in a review
	// left them.
	if err := (driver{Crew: c, task: t}).dropReviewCopies(); err != nil {
		return "", err
	}
	return c.recordCleanup(p, t, branch, removed)
}

// callRunning says why cleanUp has to leave a driven task's worktree when its last call,
// which a driver that's gone left with no end on record, may still work in it.
func (c *Crew) callRunning(t Task) string {
	records, err := t.Records()
	if err != nil {
		return fmt.Sprintf("crew can't tell whether its call is still running: %v", err)
	}
	call, end := lastCall(records)
	if call == nil || end != nil {
		return ""
	}
	running, err := callGroupRunning(driver{Crew: c, task: t}.spec(*call).Group)
	switch {
	case err != nil:
		return fmt.Sprintf("crew can't tell whether its call %s is still running: %v", call.ID, err)
	case len(running) > 0:
		return fmt.Sprintf("its call %s is still running", call.ID)
	}
	return ""
}

// recordCleanup records that cleanUp removed the task's worktrees, from the
// task as it is now, and deletes the branch they were on if the task delivered.
func (c *Crew) recordCleanup(p *Project, t Task, branch string, removed []string) (why string, err error) {
	if err := c.lock(); err != nil {
		return "", err
	}
	defer c.unlock()
	// No crew session starts here meanwhile, but someone may make the worktree
	// again by hand: it stays, recorded.
	if again := worktreeDirs(p, t); len(again) > 0 {
		return fmt.Sprintf("%s was made again while crew removed it", again[0]), nil
	}
	// crew deletes a branch only if the task still has the one it read before
	// it waited: a task given another meanwhile keeps both.
	if t.Branch() != branch {
		branch = ""
	}
	// A task set back while crew removed its worktree keeps its branch, which
	// its next session's worktree is made from.
	st := t.Status()
	// Deleting a merged parent's branch is safe. A task stacked on it has the
	// parent's commits in its own branch, and its recorded base_sha says where
	// its own work starts.
	if st.Delivered() && branch != "" {
		gitOK(p.Repo(), "branch", "-D", branch)
	}
	// No recorded worktree: either a dispatch failed while making one, or the task
	// has none to clean up (never dispatched, or cleaned up before).
	if t.Worktree() == "" {
		if len(removed) == 0 {
			fmt.Println(t.ID() + " has no worktree to clean up")
			return "", nil
		}
		p.dropBranchWithoutCommits(t, branch)
	}
	t.Set("worktree", "")
	t.Touch()
	if st != "" {
		t.Log("cleaned up worktree (" + string(st) + ")")
	} else {
		t.Log("cleaned up worktree")
	}
	c.commit("cleanup")
	fmt.Println("cleaned up " + t.ID())
	return "", nil
}

// cleanupBlocked says why crew cleanup leaves a task's worktree as it is now:
// the task isn't finished, or a worktree has uncommitted changes. --force
// removes it all the same.
func cleanupBlocked(p *Project, t Task, force bool) string {
	if force {
		return ""
	}
	if st := t.Status(); !st.Finished() {
		return fmt.Sprintf("it is '%s' (crew cleanup --force removes it)", st)
	}
	if dir := firstDirty(worktreeDirs(p, t)); dir != "" {
		return fmt.Sprintf("%s has uncommitted changes (crew cleanup --force removes it)", dir)
	}
	return ""
}

// worktreeDirs are the task's worktrees on this machine: the one its file
// records, and the one at its own path. A dispatch that failed while setting up
// its worktree left one at the task's own path without recording it, and a
// task moved from another machine records that machine's path.
func worktreeDirs(p *Project, t Task) []string {
	var dirs []string
	for _, dir := range []string{t.Worktree(), p.taskWorktree(t)} {
		if isDir(dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

// dropBranchWithoutCommits deletes the branch a failed dispatch's setup created
// for the task. Left alone, it would pin the next dispatch to the base's old
// tip. A branch with commits of its own stays. It compares with the last
// fetched origin/<base>.
func (p *Project) dropBranchWithoutCommits(t Task, branch string) {
	base := t.Base()
	if base == "" {
		base = p.DefaultBranch()
	}
	if branch != "" && gitOK(p.Repo(), "merge-base", "--is-ancestor", "refs/heads/"+branch, "origin/"+base) {
		gitOK(p.Repo(), "branch", "-D", branch)
	}
}

// firstDirty is the first of the worktrees that has uncommitted changes.
func firstDirty(dirs []string) string {
	for _, dir := range dirs {
		if out, _ := uncommitted(dir); out != "" {
			return dir
		}
	}
	return ""
}
