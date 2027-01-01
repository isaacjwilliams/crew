package main

import (
	"cmp"
	"fmt"
	"strings"
	"time"
)

func init() {
	addCommand("dispatch", cmdDispatch)
	addHelp(helpEntry{
		section: helpTasks,
		order:   90,
		usage:   `crew dispatch TASK [--force|--tick]`,
		text: `Create worktree + branch, put the task on its
first step and start its driver, waiting for its
call to start but not to end. --force dispatches a task
that isn't ready, but not one that has begun or a
brief with a plan. crew tick passes --tick: it
holds the dispatch back once its goal or go-ahead
no longer lets tick dispatch it`,
	})
}

// crew dispatch TASK [--force|--tick]: makes the task's worktree and branch, puts
// it on its first step (begin), starts its driver, and waits for the driver's first
// call to start (waitForFirstCall), but not for the call.
// Until that step is on record, a dispatch that fails or is stopped leaves the task
// as it was, for the next one. From then on crew tick starts its driver.
func cmdDispatch(c *Crew, args []string) error {
	if err := c.canRunDrivers(); err != nil {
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
	// The driver fails on bad worker settings or a bad mcp.json. Stop here
	// instead, before anything changes.
	if _, err := c.driverAgent(p); err != nil {
		return err
	}
	if err := c.refuseIfBegun(t); err != nil {
		return err
	}
	base := t.Base()
	if base == "" {
		base = p.DefaultBranch()
	}
	branch := t.Branch()
	wt := p.taskWorktree(t)

	held, err := c.worktreeLock(p, t)
	if err != nil {
		return err
	}
	defer held.Close()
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
	// start from whatever the parent was based on. The task keeps its base until nothing
	// more holds it back, so the next dispatch still knows which merge it waits for.
	mergedParent := ""
	branchHere := hasBranch(p.Repo(), branch)
	if stacked && parent.Status() == Merged && !branchHere {
		mergedParent, base = parent.ID(), idx.effectiveBase(t)
		parent, stacked = idx.liveParent(t)
	}
	if err := c.dispatchChecks(p, t, by); err != nil {
		return err
	}
	// Setting up the worktree can take minutes when the project's Worktrunk hooks
	// install dependencies or create databases, so don't hold the ledger lock (and
	// block every worker's `crew log`) meanwhile. The checks run again afterwards.
	c.unlock()
	if err := fetchOrigin(p.Repo(), base); err != nil {
		// A stacked task's PR targets its parent's branch, so origin must have it.
		// The parent has handed over, so it was pushed: when origin answers, the branch
		// may be gone because its PR merged and crew sync hasn't seen that yet.
		if stacked && parent.Status() != Merged && answered(err) {
			return notYet("%s is stacked on %s, whose branch %s crew couldn't fetch from origin; if that task's PR has merged, run 'crew sync' and dispatch %s again", t.ID(), parent.ID(), base, t.ID())
		}
		// Its base as last fetched may be from before a task it needs merged. A branch
		// that's here already starts from where it is.
		if !branchHere {
			d, missingErr := c.missingMerge(idx, t, p.Repo(), base)
			if missingErr != nil {
				return missingErr
			}
			if d != nil {
				return notYet("%s needs %s, whose merge isn't on origin/%s as crew last fetched it, and crew couldn't fetch it now; leaving %s ready", t.ID(), d.ID(), base, t.ID())
			}
		}
		warn("git fetch origin %s failed; using local refs", base)
	}
	// Before the branch is made: if its setup fails, crew cleanup compares the branch with
	// this base, and the next dispatch goes by it.
	if mergedParent != "" {
		if err := c.lock(); err != nil {
			return err
		}
		t.Set("base", base)
		t.Log(mergedParent + " has merged; based on " + base + " instead of its branch")
		c.unlock()
	}
	_, startSHA, err := c.setupWorktree(p, t, wt, branch, base, c.out())
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	// A branch that was here already starts where it left its base.
	if start := cmp.Or(startSHA, t.Get("base_sha"), startOn(t, base, p.Repo())); start != "" {
		t.Set("base_sha", start)
	}
	t.Set("worktree", wt)
	if err := c.dispatchChecks(p, t, by); err != nil {
		return err
	}
	if err := c.refuseWhileRestacking(t); err != nil {
		return err
	}
	// With --force, the task may still have a background session from before crew
	// ran tasks through drivers. Close it before the driver starts (closeOldSession
	// says when this can go).
	if err := c.closeRecorded(t.Get("worker_session"), false); err != nil {
		return err
	}
	if err := c.begin(t); err != nil {
		return fail("not dispatching %s, since crew can't record its first step: %v", t.ID(), err)
	}
	if err := t.endGoAhead(Working); err != nil {
		c.warn("%s is dispatched, but crew couldn't end its go-ahead: %v", t.ID(), err)
	}
	t.Touch()
	t.Log(fmt.Sprintf("dispatched: its driver works in %s on %s", wt, branch))
	c.commit("dispatch " + p.Name + "/" + t.ID())
	// The driver takes both locks itself.
	c.unlock()
	held.Close()
	exited, started := c.startDriver(t)
	fmt.Printf("dispatched %s\n", t.ID())
	fmt.Printf("  worktree: %s\n", wt)
	fmt.Printf("  watch:    crew status   |   %s\n", driver{Crew: c, task: t}.driveLog())
	if started {
		c.waitForFirstCall(t, exited, firstCallWait)
	}
	return nil
}

// firstCallWait is how long crew dispatch waits for the driver's first call. The
// driver syncs the branch with origin before it, which takes seconds.
const firstCallWait = time.Minute

// waitForFirstCall waits until t's first call is on record, or its driver has exited
// without one, for up to wait. MAX_WORKERS counts calls on record, so the dispatch
// that crew tick runs next counts this one.
func (c *Crew) waitForFirstCall(t Task, exited <-chan struct{}, wait time.Duration) {
	late := time.After(wait)
	for {
		// A failed read is the driver's to report: it reads the records too.
		if records, err := t.Records(); err == nil {
			if call, _ := lastCall(records); call != nil {
				return
			}
		}
		select {
		case <-exited:
			return
		case <-late:
			c.warn("%s's first call hasn't started after %s, so MAX_WORKERS doesn't count it yet", t.ID(), plainDuration(wait))
			return
		default:
			c.tools.sleep(100 * time.Millisecond)
		}
	}
}

// begin puts t, a task no driver has run, on its first step. That's what hands it
// to its driver, so a dispatch that can't commit the step puts the records back.
// Call it with the ledger lock held.
func (c *Crew) begin(t Task) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	head, err := branchHead(t)
	if err != nil {
		return err
	}
	r := newRecord("crew dispatch", records)
	if r.Payload, err = firstStepped(t.Kind(), head); err != nil {
		return err
	}
	return driver{Crew: c, task: t}.commitRecords("dispatched", []Record{r})
}

// refuseWhileRestacking refuses to start work in t's worktree while a clean restack
// of it is open. That works there without the ledger lock, so work started meanwhile
// would be on a detached HEAD.
func (c *Crew) refuseWhileRestacking(t Task) error {
	if t.restacking() {
		return fail("crew is making %s's restack, or was stopped in it, so it started no session; try again once the restack is through: 'crew restack %s --finish' finishes one crew was stopped in", t.ID(), c.taskArg(t))
	}
	return nil
}

// refuseIfBegun refuses to dispatch a task that has a step on record, with --force
// too, and says what takes it on from there. It also refuses one that was merged or
// abandoned before it had a step, which its driver would take as over at once.
func (c *Crew) refuseIfBegun(t Task) error {
	records, err := t.Records()
	if err != nil {
		return fail("not dispatching %s, since crew can't record that it's working: %v", t.ID(), err)
	}
	id, now := t.ID(), statusFromRecords(records)
	if !now.driven {
		if over := endOfTask(records); over != nil {
			return fail("%s is %s; run 'crew set %s status ready' first", id, over.status, c.taskArg(t))
		}
		return nil
	}
	if now.err != nil {
		return fail("%s has begun already: %v", id, now.err)
	}
	// Always a refusal for a finished task, saying what crew set can still do with it.
	if now.status.Finished() {
		_, refusal := takenByHand(t, records)
		return refusal
	}
	next := ""
	switch now.status {
	case NeedsInput:
		next = fmt.Sprintf("'crew show %s' says what it waits for", c.taskArg(t))
	case PROpen:
		next = "it waits for your review, and comments on its PR send it back"
	case Reported:
		next = fmt.Sprintf("'crew dismiss %s' marks it done", c.taskArg(t))
	default:
		next = "its driver takes it on, and crew tick starts one when none runs"
	}
	return fail("%s has begun already, and is '%s': %s", id, now.status, next)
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
// or one that would go over MAX_WORKERS or its goal's max_in_flight. Call it with
// the lock held. It refuses a task that has begun too (refuseIfBegun), and holds back
// one for a project at a usage limit.
func (c *Crew) dispatchChecks(p *Project, t Task, by dispatchBy) error {
	if err := c.refuseIfBegun(t); err != nil {
		return err
	}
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
	if err := c.heldByLimit(p.Name); err != nil {
		return notYet("%v; leaving %s ready", err, t.ID())
	}
	workers, err := workerSlots(p.Settings, c.taskCalls().count(callAtWork))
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

// needs are the tasks t needs before it can be dispatched, each once: first
// the one it's on, its stack parent once dispatch has moved it past any that
// merged (liveParent), then those its depends_on names, in its own project or
// another (waitedOn). A depends_on entry that doesn't name exactly one task is
// an error.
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
		if !among(needs, f) {
			needs = append(needs, Task{c.doc(f)})
		}
	}
	return needs, nil
}

// missingMerge is a merged task of t's project that t needs, or is stacked on, whose merge
// isn't on origin/<base> as last fetched, or that has no merge commit on record to tell by.
// It's nil when there's none.
func (c *Crew) missingMerge(idx Branches, t Task, repo, base string) (*Task, error) {
	needs, err := c.needs(idx, t)
	if err != nil {
		return nil, err
	}
	// needs looks past a parent that merged. Until t is dispatched, its base still names
	// that parent's branch.
	if parent, ok := idx.parentOf(t); ok {
		needs = append(needs, parent)
	}
	for _, d := range needs {
		// Another project's merge is in a repo of its own.
		if d.Status() == Merged && d.Project() == t.Project() && !isAncestor(repo, mergedAs(d), "refs/remotes/origin/"+base) {
			return &d, nil
		}
	}
	return nil, nil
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

// workerSlots are the workers running across the crew (taskCalls) against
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
