package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

func init() {
	addCommand("dispatch", cmdDispatch)
	addHelp(helpEntry{
		section: helpTasks,
		order:   90,
		usage:   `crew dispatch TASK [--force|--tick]`,
		text: `Create worktree + branch and start an implementer.
--force dispatches a task that isn't ready; a
brief with a plan is refused either way. crew
tick passes --tick: it holds the dispatch back
once its goal or go-ahead no longer lets tick
dispatch it`,
	})
}

// crew dispatch TASK [--force|--tick]: makes the task's worktree and branch, and
// starts its worker.
func cmdDispatch(c *Crew, args []string) error {
	for _, tool := range []string{"git", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	if err := c.requireHost(); err != nil {
		return err
	}
	arg, by := "", byHand
	for _, a := range args {
		switch a {
		case "--force":
			by = byForce
		case "--tick":
			by = byTick
		default:
			arg = a
		}
	}
	if arg == "" {
		return usage("crew dispatch TASK")
	}
	t, err := c.resolveTask(arg)
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	// Building the launcher reads the worker settings, so a bad one stops here,
	// before anything changes.
	start, err := c.launchWorker(p, t.Model(), t.Effort())
	if err != nil {
		return err
	}
	// A bad mcp.json would stop the launch; stop here instead, before anything changes.
	if _, err := c.projectMCPServers(p.Name, p.Settings); err != nil {
		return err
	}
	if err := t.canRecordStatus(); err != nil {
		return fail("not dispatching %s, since crew can't record that it's working: %v", t.ID(), err)
	}
	base := t.Base()
	if base == "" {
		base = p.DefaultBranch()
	}
	branch := t.Branch()
	wt := p.taskWorktree(t)

	if err := c.lock(); err != nil {
		return err
	}
	// Before the stacked base below is rewritten: dispatchChecks checks again
	// after the worktree is made.
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	idx := c.branches(p.Name)
	parent, stacked := idx.parentOf(t)
	// A parent that merged before this task started leaves nothing to stack on, so
	// start from whatever the parent was based on.
	if stacked && parent.Status() == Merged && !gitOK(p.Repo(), "show-ref", "--verify", "--quiet", "refs/heads/"+branch) {
		base = idx.effectiveBase(t)
		t.Set("base", base)
		t.Log(parent.ID() + " has merged; based on " + base + " instead of its branch")
		parent, stacked = idx.parentOf(t)
	}
	if err := c.dispatchChecks(p, t, by); err != nil {
		return err
	}
	// Setting up the worktree can take minutes when the project's Worktrunk hooks
	// install dependencies or create databases, so don't hold the ledger lock (and
	// block every worker's `crew log`) meanwhile. The checks run again afterwards.
	c.unlock()
	if !gitOK(p.Repo(), "fetch", "--quiet", "origin", base) {
		// A stacked task's PR targets its parent's branch, so origin must have it.
		// The parent has handed over, so it was pushed: it may be gone because
		// its PR merged and crew sync hasn't seen that yet.
		if stacked && parent.Status() != Merged {
			return notYet("%s is stacked on %s, whose branch %s crew couldn't fetch from origin; if that task's PR has merged, run 'crew sync' and dispatch %s again", t.ID(), parent.ID(), base, t.ID())
		}
		warn("git fetch origin %s failed; using local refs", base)
	}
	_, startSHA, err := p.setupWorktree(t, wt, branch, base, c.out())
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	t.Set("worktree", wt)
	if startSHA != "" {
		t.Set("base_sha", startSHA)
	}
	if err := c.dispatchChecks(p, t, by); err != nil {
		return err
	}

	name := cut("crew-"+p.Name+"-"+t.ID(), 80)
	t.Set("worker_name", name)
	prompt := fmt.Sprintf("You are the implementer for task %s in project %s.\nTask file: %s\nWorktree (your working directory): %s\nBranch: %s, based on origin/%s.\nRead the task file completely, with `crew show %s`, then follow your first-run workflow. Update the ledger with `crew log %s \"...\"` and `crew set %s <key> <value>`.",
		t.ID(), p.Name, t.Path, wt, branch, base, t.ID(), t.ID(), t.ID())
	if stacked {
		pr := ""
		if parent.PR() != "" {
			pr = " (PR #" + parent.PRNumber() + ")"
		}
		prompt += fmt.Sprintf("\nThis task is stacked on task %s%s: %s is that task's branch, not the default branch. Your PR targets %s; see \"Stacked tasks\" in your instructions.", parent.ID(), pr, base, base)
	}
	l, err := c.launchSession(start, t.Doc, wt, prompt, false)
	if errors.As(err, new(notStarted)) {
		return fail("could not start the worker session; %v", err)
	} else if err != nil {
		return err
	}
	l.record(t.Doc)
	if err := t.SetStatus(Working, "crew dispatch"); err != nil {
		warn("%s's worker started, but crew couldn't record that it's working: %v", t.ID(), err)
	}
	t.Touch()
	t.Log(fmt.Sprintf("dispatched: worker %s (session %s) in %s on %s", l.job, orUnknown(l.session), wt, branch))
	c.commit("dispatch " + p.Name + "/" + t.ID())
	fmt.Printf("dispatched %s → worker %s (%s)\n", t.ID(), l.job, name)
	fmt.Printf("  worktree: %s\n", wt)
	fmt.Printf("  watch:    crew attach %s   |   claude agents\n", c.taskArg(t))
	return nil
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// dispatchBy is who asked for a dispatch, which decides what it checks.
type dispatchBy int

const (
	byHand  dispatchBy = iota // crew dispatch: the task must be ready
	byForce                   // crew dispatch --force: it may have any status
	byTick                    // crew dispatch --tick: crew tick must still dispatch it
)

// dispatchChecks refuses a dispatch the user hasn't readied, one whose brief
// says how to meet its objective (with --force too), or one stacked on an
// abandoned task, and holds back (notYet) one for a paused project, one crew
// tick no longer dispatches, one that still waits on other tasks (pendingDeps),
// or one that would go over MAX_WORKERS or its goal's max_in_flight, or whose
// workers claude agents can't count. The caps are counted only once nothing is
// waited on, since counting the workers running asks claude. Call it with the
// lock held.
func (c *Crew) dispatchChecks(p *Project, t Task, by dispatchBy) error {
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	if st := t.Status(); st != Ready && by != byForce {
		return fail("%s is '%s'; run 'crew ready %s' first", t.ID(), st, t.ID())
	}
	// Its goal or go-ahead may have changed since tick chose it, while its
	// worktree was set up, say.
	if by == byTick {
		dispatches, err := c.tickDispatches(t)
		if err != nil {
			return notYet("%v; leaving %s ready", err, t.ID())
		}
		if !dispatches {
			if g, ok := c.taskGoal(t); ok {
				return notYet("goal %s is %s now; leaving %s ready", g.ID(), g.Status(), t.ID())
			}
			return notYet("its go-ahead was withdrawn, or isn't met any more; leaving %s ready", t.ID())
		}
	}
	// --force or not: a ready task's brief may say how to meet its objective,
	// having been readied before crew ready refused that, or edited since, and
	// crew tick dispatches a goal's ready tasks with nobody to catch it.
	if err := t.DesignInBrief(); err != nil {
		return fail("%v", err)
	}
	idx := c.branches(p.Name)
	if parent, ok := idx.abandonedParent(t); ok {
		return fail("%s is stacked on %s, which is abandoned; give it another base with 'crew set %s base <branch>'", t.ID(), parent.ID(), t.ID())
	}
	deps, err := c.pendingDeps(idx, t)
	if err != nil {
		return err
	}
	if len(deps) > 0 {
		d := deps[0]
		if d.untilHandOver {
			return notYet("%s is stacked on %s, which is '%s' and hasn't handed over yet; leaving %s ready", t.ID(), d.ID(), d.Status(), t.ID())
		}
		return notYet("%s depends on %s, which is '%s' (must be merged or done)", t.ID(), namedFrom(t, d.Task, d.ID()), d.Status())
	}
	as, err := c.listAgents()
	if err != nil {
		return notYet("can't count the workers running, so leaving %s ready: %v", t.ID(), err)
	}
	workers, err := workerSlots(p.Settings, c.runningWorkers(as))
	if err != nil {
		return err
	}
	if workers.full() {
		return notYet("%d workers already running (MAX_WORKERS=%d); leaving %s ready", workers.used, workers.limit, t.ID())
	}
	if g, ok := c.taskGoal(t); ok {
		goal, err := c.goalSlots(p.Settings, g)
		if err != nil {
			return err
		}
		if goal.full() {
			return notYet("goal %s already has %d task(s) in flight (max_in_flight %d); leaving %s ready", g.ID(), goal.used, goal.limit, t.ID())
		}
	}
	return nil
}

// pendingDep is a task that another one needs (needs) and that doesn't let it
// be dispatched yet.
type pendingDep struct {
	Task
	// untilHandOver: it's below the waiting task in that task's stack, so only
	// its first hand-over is waited for. Otherwise it has to be delivered
	// (merged, or for a spike, done).
	untilHandOver bool
}

// pendingDeps are the tasks t needs (needs) that don't let it be dispatched
// yet. A task it needs lets it go once it's delivered, or, when it's below t
// in t's own stack (below), once it has handed over: t's branch starts from
// its branch, so its work is in t's from the start. An abandoned one never
// does. It fails as needs does, and when it can't read a hand-over.
// idx indexes the task's project, or every project: building it reads every
// task file, so a caller checking many tasks builds it once.
func (c *Crew) pendingDeps(idx Branches, t Task) ([]pendingDep, error) {
	needs, err := c.needs(idx, t)
	if err != nil {
		return nil, err
	}
	var deps []pendingDep
	for _, d := range needs {
		switch st := d.Status(); {
		case st.Delivered():
		case st == Abandoned || !idx.below(t, d):
			deps = append(deps, pendingDep{Task: d})
		default:
			handedOver, err := d.HandedOver()
			if err != nil {
				return nil, fail("can't tell whether %s has handed over: %v", d.ID(), err)
			}
			if !handedOver {
				deps = append(deps, pendingDep{Task: d, untilHandOver: true})
			}
		}
	}
	return deps, nil
}

// needs are the tasks t needs before it can be dispatched: the one it's on,
// its stack parent once dispatch has moved it past any that merged
// (liveParent), and those its depends_on names, in its own project or another
// (waitedOn). It comes after the ones it isn't on. Each is listed once, the
// parent first. A depends_on entry that doesn't name exactly one task is an
// error.
func (c *Crew) needs(idx Branches, t Task) ([]Task, error) {
	var needs []Task
	if parent, ok := idx.liveParent(t); ok {
		needs = append(needs, parent)
	}
	for _, dep := range dependencyNames(t.Get("depends_on")) {
		f, matches, project := c.waitedOn(t, dep)
		if f == "" {
			return nil, ambiguousFail(dep, matches, "%s depends on '%s', which doesn't match exactly one task in %s", t.ID(), dep, project)
		}
		if !slices.ContainsFunc(needs, func(n Task) bool { return n.Path == f }) {
			needs = append(needs, Task{Doc{f}})
		}
	}
	return needs, nil
}

// dependencyNames are the entries of a depends_on value, which may be space or
// comma separated, or bracketed.
func dependencyNames(value string) []string {
	return strings.Fields(strings.NewReplacer(",", " ", "[", "", "]", "").Replace(value))
}

// slots is a count against its limit: workers running against MAX_WORKERS, or a
// goal's tasks in flight against its max_in_flight.
type slots struct{ used, limit int }

func (s slots) full() bool { return s.used >= s.limit }

// workerSlots are the workers running across the crew (runningWorkers) against
// MAX_WORKERS in these settings. The count is there even when the setting is bad.
func workerSlots(settings Settings, running int) (slots, error) {
	limit, err := intSetting(settings, "MAX_WORKERS")
	return slots{running, limit}, err
}

// goalSlots are the goal's tasks in flight against its max_in_flight. The count
// is there even when the limit is bad.
func (c *Crew) goalSlots(settings Settings, g Goal) (slots, error) {
	limit, err := goalMaxInFlight(settings, g)
	return slots{c.goalInFlight(g), limit}, err
}
