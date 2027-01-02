package main

// crew tick is one pass over every project, or over one with --project, doing
// what needs no decision: sync with GitHub, record new PR comments, red CI and
// conflicts on PRs handed to the user, send evidence that its repo doesn't have yet,
// start the drivers of tasks with something to do (driver_due.go), clean up the tasks
// that delivered (merged, or a spike done), pass goal leads their input and close
// finished goals. Last, it dispatches the ready tasks of running goals, highest priority
// first, and those outside a goal whose go-ahead is met.
// The crew-tick service runs it every few minutes; the lead runs it too. It
// prints one line per thing it did, and one per thing it held back and why, and
// keeps them as news for the leads (news.go), all but a driver's start.
//
// Every step is a crew command's work, and one that refuses, fails or crashes skips
// that step and not the rest. The steps that sync, rebuild the mcp files and record what
// a PR's comments, CI and base say are operations the tick calls itself (callStep). It
// tells of the rounds and questions that the steps reading a PR return. Of sync and mcp
// sync, it shows only the warnings and errors. Each of the other steps runs as a process
// of its own (step). A tick waits for each step but two: a driver, which can run for
// hours, and a push of evidence, whose repo may never answer. The stand-down and the
// lease check are gates, not steps: they decide whether the tick does anything.

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"time"
)

func init() {
	addCommand("tick", cmdTick)
	addHelp(helpEntry{
		section: helpTasks,
		order:   340,
		usage:   `crew tick [--project P]`,
		text: `Do what needs no decision, across all projects
(or one): sync, record new PR comments (each PR's
are read at least hourly), red CI and conflicts,
send evidence its repo doesn't have yet, start the
drivers of tasks with a step to take, clean up
merged tasks and done spikes, send goal leads
what's new, close finished goals, dispatch
running goals' ready tasks and those whose
go-ahead is met. crew host up runs it every 3
minutes; its log is journalctl --user -u crew-tick,
or logs/crew-tick.log on a Mac`,
	})
}

func cmdTick(c *Crew, args []string) error {
	for _, tool := range []string{"gh", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	// Every project unless --project says one ("all" is every project, as in
	// crew sync). A bare tick never takes the default project (c.scope would), or a
	// one-project lead's tick would leave the rest idle.
	scope := ""
	if len(args) > 0 {
		if len(args) != 2 || args[0] != "--project" {
			return usage("crew tick [--project P]")
		}
		var err error
		if scope, err = c.scope(args[1], false); err != nil {
			return err
		}
	}
	lock, err := flock(c.path(".crew-tick.lock"), 0, time.Sleep)
	if errors.Is(err, errLocked) {
		fmt.Println("another crew tick is running")
		return nil
	} else if err != nil {
		return err
	}
	defer lock.Close()
	defer watchTick()()
	news := &tickNews{c: c, scope: scope}
	// A machine that ran the crew, and finds on origin that another one does now,
	// steps back and does nothing else.
	if holder, taken := c.leaseTakenElsewhere(); taken {
		// Its news has no scope: a machine stepping back holds nothing back, for any
		// project, so its save clears the whole held-back file.
		return c.standDown(holder, &tickNews{c: c})
	}
	if err := c.requireHost(); err != nil {
		return err
	}
	// Without GitHub, the tick goes on with everything that doesn't need it, and then
	// fails, as it does for a sync that failed.
	_, noGitHub := c.ghLogin()
	if noGitHub != nil {
		warn("this tick reads no PR's comments, checks or conflicts: %v", noGitHub)
	}
	// A sync that fails, on a project it can't load or fetch, holds back none of
	// the rest: the tick goes by the ledger as sync left it. Then the tick fails
	// with sync's refusal as its last line, which names those projects, so the
	// service that ran it shows the tick as failing, and why (tickService). It needs
	// no quiet: callStep has a step print nothing of what it did.
	syncFailed := c.callStep("crew sync", func(c *Crew) error {
		return (&syncRun{Crew: c}).sync(scope)
	})
	// So an edit to a project's mcp.json reaches the leads within a tick. It warns
	// of its own problems, which stop nothing else. It stays for every project on a
	// scoped tick: it only rebuilds the home's own mcp files.
	c.callStep("crew mcp sync", func(c *Crew) error {
		c.syncMCP()
		return nil
	})
	c.tickEvidence(scope)
	c.tickProjects(scope, noGitHub == nil, news)
	news.save()
	c.tellAllOwedNews()
	c.pruneNews()
	// A catch-all for background pushes that failed, or that a crash cut short.
	if gitOK(c.Home, "remote", "get-url", "origin") && !c.pushNow(os.Stderr) {
		warn("couldn't push the ledger to origin; the next tick tries again")
	}
	return cmp.Or(syncFailed, noGitHub)
}

// tickProjects is the tick's pass over the projects in scope ("" for every
// one): each task's and goal's share, then the ready tasks' dispatch. When
// claude agents can't list the sessions, what goes by them (goal leads, cleanups and
// ending a goal) is held back, saying so, and the rest goes on. gitHubAnswers is whether
// GitHub answered this tick.
func (c *Crew) tickProjects(scope string, gitHubAnswers bool, news *tickNews) {
	as, listErr := c.listAgents()
	for _, name := range c.projects(scope) {
		p, err := c.loadProject(name)
		if err != nil {
			continue // sync has said why it couldn't sync it
		}
		idx := c.branches(name)
		var tasks []Task
		for _, t := range c.tasks(name) {
			// Every step below but a driver's start goes by the task's status.
			if _, err := t.readStatus(); err != nil {
				c.tickDriver(p, idx, t) // whose drive.log says why it goes no further
				news.heldBack(name, "%s: crew tick only tries its driver, since crew can't tell its status: %v", t.ID(), err)
				continue
			}
			tasks = append(tasks, t)
		}
		// What only records goes first, and goes on whatever the listing says. So do the
		// drivers, which start on what was just recorded, and why a task's move to its base
		// waits. A delivered task's driver waits for its cleanup (tickDelivered), unless there
		// will be none.
		for _, t := range tasks {
			if gitHubAnswers {
				c.tickRecords(p, t, news)
			}
			c.tickBaseWait(p, idx, t, news)
			if !t.Status().Delivered() || listErr != nil {
				c.tickDriver(p, idx, t)
			}
		}
		// It may wait for an origin that never answers, so the drivers start first.
		c.tickHoldUp(p, tasks, news)
		if listErr != nil {
			news.heldBack(name, "crew tick sent goal leads nothing, cleaned up no worktree and closed no goal, since crew %v", listErr)
			continue
		}
		for _, t := range tasks {
			if t.Status().Delivered() {
				c.tickDelivered(p, idx, t, news)
			}
		}
		// A paused project still gets the steps that start no session (cleanup, goal
		// done); those that would start one are held back, saying so, until crew resume.
		paused := p.Paused()
		for _, g := range c.goals(name) {
			c.tickGoal(p, g, as, paused, news)
		}
	}
	c.dispatchReady(scope, news)
}

// tickEvidence starts sending each project's evidence repo the commits it doesn't have yet,
// whatever has become of the tasks they're of, or of the project. It doesn't wait: a repo
// that never answers would hold up the rest of the tick. What a push says goes in
// logs/evidence.log.
func (c *Crew) tickEvidence(scope string) {
	for _, name := range c.projects(scope) {
		p, err := c.ledgerProject(name)
		if err != nil {
			continue // sync has said why
		}
		// When crew can't tell, it starts the push, which says why in its log.
		if unsent, err := unsentEvidence(evidenceClone(p)); err == nil && !unsent {
			continue
		}
		if _, err := startDetached(c.path("logs/evidence.log"), "evidence", "--push", "--project", name); err != nil {
			warn("couldn't start sending %s's evidence to its repo; the next tick tries again: %v", name, err)
		}
	}
}

// callStep runs op, an operation (operation.go), as a step of the tick in the tick's
// own process. name is the crew command whose work it is. op gets a Crew of its own, so
// it takes the ledger lock as another crew command would, and the lock is free once it
// returns. What op prints of its work is thrown away: whatever the tick is to tell of, op
// has to return. Its warnings are shown as they come, and its error once it ends. A panic
// ends only the step: it's an error that says the step crashed.
func (c *Crew) callStep(name string, op func(*Crew) error) (err error) {
	stepCalled.Store(&name)
	defer stepCalled.Store(nil)
	step := c.withOwnLock()
	step.noOutput = true
	defer step.unlock()
	defer func() {
		if crash := recover(); crash != nil {
			os.Stderr.Write(debug.Stack())
			err = fail("%s crashed: %v", name, crash)
		}
		if err != nil {
			report(err)
		}
	}()
	return op(step)
}

// stepCalled names the step callStep is running, for watchTick to say which one the
// tick's limit stopped, or is nil.
var stepCalled atomic.Pointer[string]

// step runs a crew command in a process of its own and returns its exit code. Its
// output is thrown away; its errors are shown, or go to errs when it's set.
func (c *Crew) step(errs io.Writer, args ...string) int {
	return runStep(errs, args...)
}

// runStep is step's run of the crew binary, as a call with the tick's limit. A
// test that runs crew tick as it runs, its steps and all, swaps it for one that
// runs each step in the test's own process (testCrew.tick), since a Go test has
// no crew binary to run.
var runStep = func(errs io.Writer, args ...string) int {
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	cmd := exec.Command(exe, args...)
	cmd.Args[0] = "crew" // callName names a stopped step 'crew cleanup …', whatever the binary's file
	cmd.Stdout, cmd.Stderr = io.Discard, os.Stderr
	if errs != nil {
		cmd.Stderr = errs
	}
	if err := runWithin(cmd, tickLimit); err != nil {
		var x *exec.ExitError
		if errors.As(err, &x) {
			return x.ExitCode()
		}
		return 1
	}
	return 0
}

// tickLimit is how long a tick may run (watchTick), and the limit of each step that
// runs as a process. Such a step starts after its tick, so the tick's limit comes
// first and watchTick stops the step: what the step's limit adds is how. The step
// takes the TERM to end its own calls, each by its own limit's rules. They run in
// sessions of their own, so a launch's daemon outlives the step, as does a driver.
// Ending them takes a step up to stopGrace, so it has twice that before KILL.
var tickLimit = limit{after: 30 * time.Minute, grace: 2 * stopGrace}

// watchTick stops crew tick once it has run for tickLimit, so the next tick
// starts on schedule: it ends the steps and calls in flight, says which step it
// was in and which calls, and exits 1. stop ends the watch.
func watchTick() (stop func()) {
	t := time.AfterFunc(tickLimit.after, func() {
		var names []string
		// Read before its calls end, which could end the step.
		if step := stepCalled.Load(); step != nil {
			names = append(names, "'"+*step+"'")
		}
		names = append(names, calls.end()...)
		with := ""
		if len(names) > 0 {
			with = ", with " + strings.Join(names, ", ")
		}
		warn("crew tick ran past its %s limit, so crew stopped it%s", tickLimit, with)
		// os.Exit, not exit: exit would call calls.end again, and a second
		// call to it blocks for good.
		os.Exit(1)
	})
	return func() { t.Stop() }
}

// tickCleanup cleans up a delivered task's worktree. When cleanup leaves it
// (uncommitted changes, say), cleanup warns why on its last stderr line. That
// line is held back for the leads, who hear it once, and cleanup is tried again
// next tick.
func (c *Crew) tickCleanup(p *Project, t Task, news *tickNews) {
	var errs strings.Builder
	switch c.step(&errs, "cleanup", t.Path) {
	case 0:
		fmt.Fprint(os.Stderr, errs.String())
		news.did(p.Name, "%s: %s; worktree cleaned up", t.ID(), t.Status())
	case exitNotYet:
		// The reason is held back, which prints it; what came before it is shown here.
		rest, why := splitRefusal(errs.String())
		fmt.Fprint(os.Stderr, rest)
		news.heldBack(p.Name, "%s", why)
	default:
		fmt.Fprint(os.Stderr, errs.String())
	}
}

// splitRefusal splits what a step wrote to stderr into everything before its
// last line, and that line without the "crew: " that crew puts before its
// messages.
func splitRefusal(stderr string) (rest, why string) {
	stderr = strings.TrimRight(stderr, "\n")
	cut := strings.LastIndex(stderr, "\n") + 1
	rest = stderr[:cut]
	return rest, strings.TrimPrefix(stderr[cut:], "crew: ")
}

// tickRecords is the share of a tick that only records, for a task in flight,
// paused or not: its PR's new comments, red CI and conflicts. It reads no sessions. Each
// of its steps asks GitHub, so it waits for a tick that GitHub answers. A step that
// recorded nothing, for whatever reason, returns nothing to tell of.
func (c *Crew) tickRecords(p *Project, t Task, news *tickNews) {
	if !t.Status().InFlight() {
		return
	}
	id, name := t.ID(), p.Name+"/"+t.ID()
	// crew feedback also writes any round a stopped run recorded, even with no
	// new comments to read.
	if t.PR() != "" && (c.commentsReadDue(t) || t.hasUnwrittenRounds()) {
		var found recordedFeedback
		c.callStep("crew feedback "+name, func(c *Crew) (err error) {
			found, err = c.feedback(p, t, "", "crew feedback", "")
			return err
		})
		if n := len(found.rounds); n > 0 {
			news.did(p.Name, "%s: review round %d recorded", id, found.rounds[n-1].Round().Number)
		}
		if n := len(found.questions); n > 0 {
			news.did(p.Name, "%s: %d comment(s) from collaborators, for you", id, n)
		}
	}
	if t.ciFixDue() {
		var reported redCIReport
		c.callStep("crew ci-fix "+name, func(c *Crew) (err error) {
			reported, err = c.ciFix(p, t)
			return err
		})
		if round := reported.round; round != nil {
			news.did(p.Name, "%s: CI round %d recorded: red on %s", id, round.Number, round.RedCI.Head)
		}
		if reported.question != nil {
			news.did(p.Name, "%s: CI still red after %d CI rounds the branch caused, for you", id, reported.fixes)
		}
	}
	if t.catchUpDue() {
		var round *Round
		c.callStep("crew catch-up "+name, func(c *Crew) (err error) {
			round, err = c.catchUp(p, t)
			return err
		})
		if round != nil {
			news.did(p.Name, "%s: catch-up round %d recorded: conflicts with %s", id, round.Number, round.Conflict.Base)
		}
	}
}

// tickDelivered is the rest of a tick for a task that has delivered
// (Status.Delivered): its cleanup, and then its driver, which a cleanup waits for. In
// the other order, a driver that fails on every tick would hold up the cleanup for
// good. The driver's last move needs no worktree.
func (c *Crew) tickDelivered(p *Project, idx Branches, t Task, news *tickNews) {
	if t.Worktree() != "" {
		c.tickCleanup(p, t, news)
	}
	c.tickDriver(p, idx, t)
}

// dispatchReady dispatches the ready tasks tick dispatches (tickDispatches),
// across the scope's projects ("" for every one) but the paused ones, highest
// priority first and then in ledger order. It's the tick's last step, so a goal
// closed or a dependency merged earlier in the tick counts. A task waiting on other
// tasks is skipped without running crew dispatch, which saves a process; one that
// dispatch holds back (exit 4), by a cap say, is left for the next tick.
// Either way the next task is tried: dependencies are per task, and caps per
// goal. Each task is checked again just before its dispatch, since an earlier
// one can take minutes (worktree hooks) while the ledger is unlocked. That's
// time enough for someone to dispatch it by hand, abandon its goal or withdraw
// its go-ahead.
func (c *Crew) dispatchReady(scope string, news *tickNews) {
	var ready []Task
	for _, name := range c.projects(scope) {
		// No clone here, say: sync named it, and the tick goes on without it.
		p, err := c.loadProject(name)
		if err != nil {
			continue
		}
		for _, t := range c.tasks(name) {
			switch dispatches, err := c.tickDispatches(t); {
			case err != nil:
				news.heldBack(name, "%s: dispatch held back: %v", t.ID(), err)
			case !dispatches:
			case p.Paused():
				news.heldBack(name, "%s: dispatch waits: %s is paused", t.ID(), name)
			default:
				ready = append(ready, t)
			}
		}
	}
	sortForDispatch(ready)
	idx := c.branches("")
	for _, t := range ready {
		// Read again, since the dispatch before may have taken minutes. A task
		// whose go-ahead can't be read now is left: the pass above said why,
		// or the next tick will.
		if dispatches, _ := c.tickDispatches(t); !dispatches {
			continue
		}
		project := taskProjectDir(t)
		// If crew can't read the dependencies, crew dispatch runs and reports why.
		// Read afresh for each task: a dependency may have merged while tick
		// dispatched the one before.
		if next, err := newDependencies(c, idx).next(t); err == nil && len(next) > 0 {
			news.heldBack(project, "%s: dispatch waits: it comes %s", t.ID(), after(t, next))
			continue
		}
		// Dispatching ends the go-ahead, so say what it was first. tickDispatches
		// has read it without an error.
		because := "for goal " + t.Goal()
		if g, _ := t.GoAhead(); g != nil {
			because = fmt.Sprintf("on its go-ahead: %s reached %s", andList(namesFrom(t, g.After, Task.ID)), g.Status)
		}
		var errs strings.Builder
		switch c.step(&errs, "dispatch", t.Path, "--tick") {
		case 0:
			news.did(project, "%s: dispatched %s", t.ID(), because)
		case exitNotYet: // held back, by a cap say; the next tick tries again
			_, why := splitRefusal(errs.String())
			news.heldBack(project, "%s: dispatch held back: %s", t.ID(), why)
		default:
			warn("%s: dispatch failed: %s", t.ID(), strings.TrimRight(errs.String(), "\n"))
		}
	}
}

// sortForDispatch puts tasks in the order crew tick tries them: highest priority
// first, the order they came in breaking ties. It warns of a priority that isn't
// a whole number, and treats it as 0.
func sortForDispatch(ts []Task) {
	priority := map[string]int{}
	for _, t := range ts {
		n, err := t.Priority()
		if err != nil {
			warn("%v; treating it as 0", err)
		}
		priority[t.Path] = n
	}
	slices.SortStableFunc(ts, func(a, b Task) int { return cmp.Compare(priority[b.Path], priority[a.Path]) })
}

// tickDispatches: the task is ready, and crew tick dispatches it: its goal is
// running (the goal lead marked it ready, which is the go-ahead), or outside a
// goal, the user's go-ahead is met. It fails when it can't tell whether the
// go-ahead is met.
func (c *Crew) tickDispatches(t Task) (bool, error) {
	if t.Status() != Ready {
		return false, nil
	}
	if g, ok := c.taskGoal(t); ok {
		return g.Status() == GoalRunning, nil
	}
	// A go_ahead crew can't read is crew status's to show (goAheadNotes): the
	// task waits for it to be fixed, as it does for no go-ahead at all.
	g, err := t.GoAhead()
	if err != nil || g == nil {
		return false, nil
	}
	met, err := g.Met()
	if err != nil {
		return false, fmt.Errorf("can't tell whether its go-ahead (%s) is met: %w", g, err)
	}
	return met, nil
}

// commentsReadEvery is how old a PR's last read is when crew tick reads its
// comments again. With a tick every three minutes that is the 19th tick, 57
// minutes on, so a comment is read within an hour of being posted, as long as
// ticks run on time. It's a minute under 57 because a read takes its time a
// moment after the tick found it due, which would otherwise leave it to the
// 20th tick. systemd/crew-tick.timer and launchd/crew-tick.plist set how often
// ticks run.
const commentsReadEvery = 56 * time.Minute

// commentsReadDue says whether to read t's PR comments. Two times say when they
// were last read:
//   - feedback_since is where the next read starts, less commentsLag. It moves
//     only when something is recorded, so a comment one read left out is found
//     by a later one.
//   - commentsLastRead is when this machine last read. It only paces the reads of
//     an unchanged PR.
//
// GitHub moves a PR's updatedAt (recorded as pr_updated by crew sync) when a
// comment is posted, but doesn't promise to. So a PR that hasn't changed since
// feedback_since is still read every commentsReadEvery: a read costs a few API
// calls. A read is also due when any of these times is missing.
func (c *Crew) commentsReadDue(t Task) bool {
	updated, since := t.Get("pr_updated"), t.Get("feedback_since")
	return updated == "" || since == "" || updated > since || time.Since(c.commentsLastRead(t)) >= commentsReadEvery
}

// tickGoal is one running goal's share of a tick: pass the goal lead its input
// once it's free and its project isn't paused, or close the goal once its tasks
// are all finished.
func (c *Crew) tickGoal(p *Project, g Goal, as Agents, paused bool, news *tickNews) {
	if g.Status() != GoalRunning {
		return
	}
	id, job := g.ID(), g.LeadJob()
	if c.goalHasInput(g) {
		switch {
		case as.jobBusy(job):
			news.heldBack(p.Name, "goal %s: input waits for its goal lead (%s)", id, as.jobState(job))
		case paused:
			news.heldBack(p.Name, "goal %s: input waits: %s is paused", id, p.Name)
		case c.step(nil, "goal", "followup", g.Path) == 0:
			news.did(p.Name, "goal %s: input sent to its goal lead", id)
		}
	} else if c.goalFinished(g) && !as.jobBusy(job) {
		if c.step(nil, "goal", "done", g.Path) == 0 {
			news.did(p.Name, "goal %s: done, every task finished", id)
		}
	}
}

// goalHasInput: the user's notes, a worker's questions, a spike's report, or word
// that a pause cut its last turn short wait for the goal lead.
func (c *Crew) goalHasInput(g Goal) bool {
	if atoiOr0(g.Get("unsent_notes")) != 0 || g.Get("interrupted") != "" {
		return true
	}
	for _, t := range c.goalTasks(g) {
		if ids, _ := unroutedQuestions(t); len(ids) > 0 || unsentReport(t) {
			return true
		}
	}
	return false
}

// leaseTakenElsewhere: this machine ran the crew, and origin, freshly fetched,
// names another holder now, or none. A machine that never held the lease has
// nothing to stand down from, and one that can't read origin's branch doesn't
// know it lost it.
func (c *Crew) leaseTakenElsewhere() (holder string, taken bool) {
	if fetchOrigin(c.Home) != nil {
		return "", false
	}
	holder, ok := c.originHolder()
	if !ok || holder == c.Host {
		return "", false
	}
	return holder, c.holder() == c.Host || exists(c.leaseLost())
}

// standDown: another machine has claimed the lease, so this one steps back: its
// drivers' calls ended, its sessions stopped, what origin lacks kept on
// lost/<host>-<time>, its home reset to origin, and its services off. Run with the
// tick lock held. The services go off last, so a stand-down that fails on the way,
// on a call that won't stop say, leaves the tick on to try again.
func (c *Crew) standDown(holder string, news *tickNews) error {
	if holder == "" {
		holder = "no machine"
	}
	// From here on, no command or driver starts anything on this machine.
	if err := os.WriteFile(c.leaseLost(), nil, 0o644); err != nil {
		return err
	}
	stuck := c.quitDrivers()
	// A command that holds the ledger lock may have been starting a session as the lease
	// went. Once this has the lock, nothing more starts.
	stuck = errors.Join(stuck, c.takeLock())
	defer c.unlock()
	// Even when a call won't end, the lock isn't free or the sessions can't be listed, crew
	// stops all it can: another machine runs the crew now.
	if as, err := c.listAgents(); err != nil {
		warn("crew stopped none of its sessions here, so stop them in claude agents: %v", err)
	} else {
		c.stopCrewJobs(as)
		fmt.Println("crew sessions stopped")
	}
	// Before the news, so a stand-down that fails here each tick doesn't repeat it.
	if stuck != nil {
		return fail("crew now runs on %s, but this machine hasn't stood down: %v", holder, stuck)
	}
	news.did("", "crew now runs on %s; standing down here", holder)
	news.save() // this machine holds nothing back now
	// A driver may have been starting as the lease went.
	if err := c.refuseAtWork(); err != nil {
		return err
	}
	// A check that failed, a stopped one included, says nothing about what
	// the reset would discard.
	dirty, err := uncommitted(c.Home)
	if err != nil {
		return fail("couldn't tell whether %s has uncommitted changes, so it isn't reset: %v", c.Home, err)
	}
	unpushed, err := git(c.Home, "rev-list", "@{u}..@")
	if err != nil {
		return fail("couldn't tell whether %s has commits origin lacks, so it isn't reset: %v", c.Home, err)
	}
	if dirty != "" || unpushed != "" {
		lost := "lost/" + c.Host + "-" + time.Now().Format("20060102-150405")
		if err := c.saveLostWork(lost); err != nil {
			return err
		}
		fmt.Println("kept what origin didn't have on " + lost)
	}
	if err := gitDo(c.Home, "reset", "-q", "--hard", "@{u}"); err != nil {
		return err
	}
	os.Remove(c.leaseLost())
	fmt.Println("stood down: home reset to origin, services disabled")
	c.tools.disableServices()
	return nil
}

// saveLostWork keeps what origin doesn't have, ledger commits and uncommitted
// changes alike, on a new branch, before standDown resets the home. The working
// tree is committed through a scratch index, so the home's own index and files
// stay as they are.
func (c *Crew) saveLostWork(branch string) error {
	dir, err := os.MkdirTemp("", "crew-index")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	scratch := func(args ...string) (string, error) {
		cmd := exec.Command("git", append([]string{"-C", c.Home}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_INDEX_FILE="+filepath.Join(dir, "index"))
		out, err := outputWithin(cmd, gitLimitOf(args))
		return strings.TrimSpace(string(out)), err
	}
	if _, err := scratch("read-tree", "HEAD"); err != nil {
		return err
	}
	if _, err := scratch("add", "-A"); err != nil {
		return err
	}
	tree, err := scratch("write-tree")
	if err != nil {
		return err
	}
	tip := "HEAD"
	if head, _ := git(c.Home, "rev-parse", "HEAD^{tree}"); tree != head {
		if tip, err = git(c.Home, "commit-tree", tree, "-p", "HEAD", "-m", "Uncommitted when "+c.Host+" stood down"); err != nil {
			return err
		}
	}
	return gitDo(c.Home, "branch", "-q", branch, tip)
}
