package main

// crew restack: a task's move to its base, made by its driver now rather than after the
// next crew tick. It also finishes a restack crew was stopped in, by hand (--finish).

import (
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const restackUsage = "crew restack TASK [--finish]"

func init() {
	addCommand("restack", cmdRestack)
	addHelp(helpEntry{
		section: helpTasks,
		order:   130,
		usage:   restackUsage,
		text: `Start a pr-open task's driver now, without waiting
for it, to rebase its branch after its parent moved or
merged (bottom of the stack first), push it and point
its PR at its base; a call does a rebase that needs
judgment. It says why when there's nothing to do, or it
has to wait. --finish only finishes a restack crew was
stopped in, and starts no driver`,
	})
}

// crew restack TASK [--finish]: starts the driver of a task whose branch or PR has to move
// to the task's base, as crew tick would (restackNow). With --finish, it only finishes a
// restack crew was stopped in (finishCutShort): a driver that can't tell how asks a person
// to run it (checkStoppedRestack).
func cmdRestack(c *Crew, args []string) error {
	arg, finish := "", false
	for _, a := range args {
		switch {
		case a == "--finish":
			finish = true
		case arg == "" && !strings.HasPrefix(a, "-"):
			arg = a
		default:
			return usage(restackUsage)
		}
	}
	if arg == "" {
		return usage(restackUsage)
	}
	if err := c.canRunDrivers(); err != nil {
		return err
	}
	t, err := c.resolveTask(arg)
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	if !t.Dispatched() {
		return fail("%s has no branch yet; dispatch it first", t.ID())
	}
	if st := t.Status(); st.Finished() {
		return fail("%s is %s; not restacking it", t.ID(), st)
	}
	// Refuse now if another command is working in the worktree.
	held, err := c.worktreeLock(p, t)
	if err != nil {
		return err
	}
	if finish {
		defer held.Close()
		return c.finishCutShort(p, t)
	}
	held.Close() // so the driver can take it
	return driver{Crew: c, task: t}.restackNow(p)
}

// finishCutShort finishes the restack of t that crew was stopped in, if one is open. It
// keeps a rebase that was made and records the task's base for it, as the next driver
// would (settleRestack). When none was, it gives the restack up, which is still due.
//
// It's what a person runs when that driver can't go on, so it differs from settleRestack:
//   - It doesn't wait where the record doesn't explain the branches (checkStoppedRestack).
//     The person has looked at both, and takeRebase alone drops no commit.
//   - It makes a missing worktree again, where settleRestack fails.
//   - It logs that it gave a restack up. The next driver just makes the rebase again.
//
// Call it with the task's worktree lock held, and without the ledger lock. The caller has
// checked that this machine runs the crew (canRunDrivers): finishCutShort changes the
// worktree before it takes the ledger lock, which checks that too late.
func (c *Crew) finishCutShort(p *Project, t Task) error {
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	stopped, open := openRestack(records)
	if !open {
		fmt.Printf("%s has no restack to finish\n", t.ID())
		return nil
	}
	// A worktree that's here is left as it is: it holds what the stop left.
	if !p.worktreeHere(t) {
		if _, err := c.ensureWorktree(p, t); err != nil {
			return err
		}
	}
	// The one named by the task's ID, which is here now. The task file may name another
	// by the time the fetch is done.
	wt := p.taskWorktree(t)
	// It goes on without a fetch (takeRebase). It doesn't prune: a branch origin has deleted
	// can be a parent's, and only driver.fetch first notes where the tasks on it start.
	fetchOrigin(p.Repo())
	rebased, err := takeRebase(t, wt, stopped)
	if err != nil {
		return err
	}

	defer c.unlock()
	if err := c.lock(); err != nil {
		return err
	}
	rs := stopped.Restack()
	if rebased == "" {
		t.Log(fmt.Sprintf("restack (%s): crew was stopped partway, and gave it up: neither the branch here nor origin's has its rebase", rs.Reason))
	} else if err := rs.recordSettled(t); err != nil {
		return fail("crew was stopped in %s's restack, and couldn't record its base: %v", t.ID(), err)
	}
	if err := addRestackEnd(t, stopped.Record, rebased != ""); err != nil {
		return fail("couldn't record how %s's restack ended (%v); its next driver, or 'crew restack %s --finish', finds out", t.ID(), err, c.taskArg(t))
	}
	c.commit("restack " + p.Name + "/" + t.ID())
	return nil
}

// addRestackEnd adds the records that end restack (endOfRestack), all in one write,
// for crew restack --finish. Call it with the ledger lock held.
func addRestackEnd(t Task, restack Record, onNewBase bool) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	ends, err := t.endOfRestack(restack, onNewBase)
	if err != nil {
		return err
	}
	before := len(records)
	for _, end := range ends {
		r := newRecord("crew restack", records)
		r.Payload = end
		records = append(records, r)
	}
	return t.AddRecords(records[before:]...)
}

// restackNow starts the task's driver if the task has a move to its base to make, or is
// making one. The driver makes the move, so what follows is what follows a driver crew
// tick started. Otherwise restackNow says why there's no move to make now.
func (d driver) restackNow(p *Project) error {
	t := d.task
	if !t.stepStatus().driven {
		return fail("%s has no step on record, so it has no driver: its worker is a background session", t.ID())
	}
	at, err := d.current()
	if err != nil {
		return err
	}
	if !at.movingToBase() {
		if err := d.refuseUnlessMovable(p, at); err != nil {
			return err
		}
	}
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	// The driver fails on bad worker settings or a bad mcp.json. Stop here instead.
	if _, err := d.driverAgent(p); err != nil {
		return err
	}
	if !at.movingToBase() {
		if due, err := d.findBaseMove(p); err != nil || !due {
			return err
		}
	}
	// When crew can't tell, the driver it starts fails on the same error (tickDriver).
	if runs, _ := d.driverRuns(t); runs {
		return fail("a driver of %s is running, so crew started no other; if it leaves the restack undone, run 'crew restack %s' once it's done", t.ID(), d.taskArg(t))
	}
	if _, started := d.startDriver(t); !started {
		return exitQuietly(1) // startDriver said why
	}
	fmt.Printf("%s: its driver started, to move it to its base\n", t.ID())
	fmt.Printf("  watch:    crew status   |   %s\n", d.driveLog())
	return nil
}

// movingToBase says whether the task is on its way to its base already: a push git
// refused holds it up, say, or its driver was stopped.
func (p taskPlace) movingToBase() bool {
	switch p.step.(type) {
	case worker.Restacking, worker.Retargeting:
		return true
	}
	return false
}

// refuseUnlessMovable refuses a task that never moves to a base, and one that isn't with
// the user, whose driver looks at its base once it is.
func (d driver) refuseUnlessMovable(p *Project, at taskPlace) error {
	t, idx := d.task, d.branches(p.Name)
	if _, stacked := idx.parentOf(t); !stacked && !idx.prOffBase(t) && idx.givenBase(t, at.records, p.Repo()) == nil {
		return fail("%s has nothing to restack: it isn't stacked (its base '%s' isn't another task's branch), and no open PR of its targets another branch", t.ID(), t.Base())
	}
	if !handedOverIn(at.records) {
		return notYet("%s hasn't been handed over: %s", t.ID(), movesBeforeHandOver)
	}
	if st := t.Status(); st != PROpen {
		return notYet("%s is %s; a restack waits until it's %s", t.ID(), st, PROpen)
	}
	return nil
}

// findBaseMove reads origin and GitHub, records what they show of the base of a task that's
// with the user, and says whether the task has a move to that base to make. It fails with
// what holds the move up, if anything does, and prints why when there's none to make.
func (d driver) findBaseMove(p *Project) (due bool, err error) {
	t, repo := d.task, p.Repo()
	// On a machine the task moved to, its branch may be on origin only.
	if err := d.needWorktree(); err != nil {
		return false, err
	}
	unread, unfetched, err := d.readBases(p)
	if err != nil {
		return false, err
	}
	for _, missed := range []error{unread, unfetched} {
		if missed != nil {
			d.warn("%v; going by what crew last read", missed)
		}
	}
	idx, next, err := d.noteBaseThenNext(p)
	switch {
	case err != nil:
		return false, err
	case next.baseWait != nil:
		return false, fail("not restacking %s: %v", t.ID(), next.baseWait)
	case next.kind == moveToBase, next.kind == settleRestack:
		return true, nil
	case idx.retargetReason(t, repo) != "":
		// The PR is off its base, yet the driver has no move to make: it made this one before.
		return false, fail("crew has already retargeted %s's PR to %s, yet it targets %s: point it back on GitHub, or give the task that base with 'crew set %s base %s'", t.ID(), idx.effectiveBase(t), t.Get("pr_base"), d.taskArg(t), t.Get("pr_base"))
	}
	if parent, stacked := idx.parentOf(t); stacked {
		if idx.parentNeedsRestack(t, repo) {
			return false, fail("not restacking %s: %s needs a restack of its own first (%s)", t.ID(), parent.ID(), idx.restackReason(parent, repo))
		}
		fmt.Printf("%s already sits on %s's latest commit; nothing to restack\n", t.ID(), parent.ID())
	} else {
		fmt.Printf("%s's PR targets %s already; nothing to restack\n", t.ID(), t.Base())
	}
	return false, nil
}

// noteBaseThenNext records what git shows of the task's base (noteDrivenBase), then gives
// back the task's next work: what the move to that base waits for shows only then.
func (d driver) noteBaseThenNext(p *Project) (Branches, driverWork, error) {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return nil, driverWork{}, err
	}
	if err := d.noteDrivenBase(p, d.branches(p.Name), d.task); err != nil {
		return nil, driverWork{}, err
	}
	at, err := d.current()
	if err != nil {
		return nil, driverWork{}, err
	}
	idx := d.branches(p.Name)
	next, err := d.nextWork(p, idx, at)
	return idx, next, err
}
