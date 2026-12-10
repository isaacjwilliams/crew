package main

import (
	"fmt"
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

// crew cleanup TASK|--merged [--force]: stops a finished task's worker and
// removes it from agent view, ends what it left running in the worktree,
// removes the worktree, and deletes the local branch of a task that delivered
// (merged, or a spike done). --merged cleans up every task that delivered.
// A task it leaves alone is warned of last, "<task>: worktree stays: <why>", and
// the exit code is exitNotYet. crew tick runs it for one task and reads that
// warning, the last line of stderr, to tell the leads why.
func cmdCleanup(c *Crew, args []string) error {
	if err := c.tools.need("git"); err != nil {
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

// cleanUp stops a task's worker, ends what it left running in its worktree,
// removes the worktree, and deletes the branch of a task that delivered. It
// says why when it leaves the worktree. Each of those can wait a long time, on
// the session, the processes or the worktree tool's hooks, so they run without
// the ledger lock, and the task is read again before each step that acts on
// what it says.
func (c *Crew) cleanUp(p *Project, t Task, force bool) (stays string, err error) {
	// Held until the worktree is gone, so no restack works in it and no session
	// starts in it meanwhile. The worker it stops is the one on record now.
	held, err := c.worktreeLock(p, t)
	if err != nil {
		return err.Error(), nil
	}
	defer held.Close()
	if why := cleanupBlocked(p, t, force); why != "" {
		return why, nil
	}
	// The worker goes first, so it doesn't carry on in a deleted directory, and
	// the worktree tool's remove hooks run without it or the processes it left.
	if job := t.WorkerJob(); job != "" {
		as, err := c.listAgents()
		if err != nil {
			return fmt.Sprintf("crew can't tell whether worker %s is still running: %v", job, err), nil
		}
		if !c.removeSession(as, job) {
			return fmt.Sprintf("worker %s is still running (stop it in claude agents)", job), nil
		}
		// The task, or its worktree, may have changed before the worker stopped.
		if why := cleanupBlocked(p, t, force); why != "" {
			return why, nil
		}
	}
	dirs := worktreeDirs(p, t)
	for _, dir := range dirs {
		// Gone already when two spellings of one path were both found.
		if !isDir(dir) {
			continue
		}
		stopProcessesIn(dir)
		removed, err := p.worktreeRemove(dir, force, p.worktreeLog(t))
		if err != nil {
			return "", err
		}
		if !removed {
			return fmt.Sprintf("the worktree tool couldn't remove %s", dir), nil
		}
	}
	if err := c.lock(); err != nil {
		return "", err
	}
	defer c.unlock()
	// No crew session starts here meanwhile, but someone may make the worktree
	// again by hand: it stays, recorded.
	if again := worktreeDirs(p, t); len(again) > 0 {
		return fmt.Sprintf("%s was made again while crew removed it", again[0]), nil
	}
	// The status as it is now: a task set back while crew removed its worktree
	// keeps its branch, which its next session's worktree is made from.
	st := t.Status()
	if st.Delivered() && t.Branch() != "" {
		gitOK(p.Repo(), "branch", "-D", t.Branch())
	}
	// No recorded worktree: either a dispatch failed while making one, or the task
	// has none to clean up (never dispatched, or cleaned up before).
	if t.Worktree() == "" {
		if len(dirs) == 0 {
			fmt.Println(t.ID() + " has no worktree to clean up")
			return "", nil
		}
		p.dropBranchWithoutCommits(t)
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

// dropBranchWithoutCommits deletes the branch a failed dispatch's setup created.
// Left alone, it would pin the next dispatch to the base's old tip. A branch with
// commits of its own stays. It compares with the last fetched origin/<base>.
func (p *Project) dropBranchWithoutCommits(t Task) {
	base := t.Base()
	if base == "" {
		base = p.DefaultBranch()
	}
	if t.Branch() != "" && gitOK(p.Repo(), "merge-base", "--is-ancestor", "refs/heads/"+t.Branch(), "origin/"+base) {
		gitOK(p.Repo(), "branch", "-D", t.Branch())
	}
}

// firstDirty is the first of the worktrees that has uncommitted changes.
func firstDirty(dirs []string) string {
	for _, dir := range dirs {
		if out, _ := git(dir, "status", "--porcelain"); out != "" {
			return dir
		}
	}
	return ""
}
