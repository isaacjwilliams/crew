package main

// crew tick is one pass over every project, or over one with --project, doing
// what needs no decision: sync with GitHub, record new PR comments and red CI
// on PRs handed to the user, send review rounds to idle workers, restack
// stacked tasks once their workers are idle, nudge workers whose turn ended
// mid-task, mark tasks that wait on the user, clean up those that delivered
// (merged, or a spike done), pass goal leads their input and close finished
// goals. A task with a step on record gets a driver in place of all it would send
// a worker (driver_due.go). Last, it dispatches the ready tasks of running goals, highest
// priority first, and those outside a goal whose go-ahead is met.
// The crew-tick service runs it every few minutes; the lead runs it too. It
// prints one line per thing it did, and one per thing it held back and why, and
// keeps them as news for the leads (news.go), all but a driver's start.
//
// Every step is a crew command run as a process of its own, so one that refuses
// skips that step and not the rest. A tick waits for each but a driver, which can
// run for hours. The stand-down and the lease check are gates,
// not steps: they decide whether the tick does anything, so they run here.

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

func init() {
	addCommand("tick", cmdTick)
	addHelp(helpEntry{
		section: helpTasks,
		order:   340,
		usage:   `crew tick [--project P]`,
		text: `Do what needs no decision, across all projects
(or one): sync, record new PR comments, red CI and
conflicts, start the drivers of tasks with a step
to take, send review rounds to idle workers,
restack stacked tasks once their workers are
idle, nudge workers whose turn ended mid-task,
mark tasks waiting on you, clean up merged
tasks and done spikes, dispatch running goals'
ready tasks and those whose go-ahead is met
(run by a timer)`,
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
	if _, err := c.ghLogin(); err != nil {
		return err
	}
	// A sync that fails, on a project it can't load or fetch, holds back none of
	// the rest: the tick goes by the ledger as sync left it. Then the tick fails
	// with sync's refusal, its last line, which names those projects
	// (splitRefusal), so the service that ran it shows the tick as failing, and
	// why (tickService). Sync's lines are shown as they come, that one too, so
	// a tick stopped at its limit mid-sync still shows them.
	syncScope := []string{"--all"}
	if scope != "" { // sync takes --all or --project, not --project ""
		syncScope = []string{"--project", scope}
	}
	var syncSaid strings.Builder
	synced := c.step(io.MultiWriter(os.Stderr, &syncSaid), append([]string{"sync", "--quiet"}, syncScope...)...) == 0
	syncFailed := ""
	if !synced {
		_, syncFailed = splitRefusal(syncSaid.String())
	}
	// So an edit to a project's mcp.json reaches the leads within a tick. It reports
	// its own problems, which stop nothing else. It stays for every project on a
	// scoped tick: it only rebuilds the home's own mcp files.
	c.step(nil, "mcp", "sync")
	c.tickProjects(scope, news)
	news.save()
	c.tellAllOwedNews()
	c.pruneNews()
	// A catch-all for background pushes that failed, or that a crash cut short.
	if gitOK(c.Home, "remote", "get-url", "origin") && !c.pushNow(os.Stderr) {
		warn("couldn't push the ledger to origin; the next tick tries again")
	}
	if !synced {
		return fail("%s", cmp.Or(syncFailed, "crew sync failed"))
	}
	return nil
}

// tickProjects is the tick's pass over the projects in scope ("" for every
// one): each task's and goal's share, then the ready tasks' dispatch. When
// claude agents can't list the sessions, only the steps that record go on
// (tickRecords): the rest goes by the sessions, so it's held back, saying so.
func (c *Crew) tickProjects(scope string, news *tickNews) {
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
		// waits. A delivered task's driver waits for its cleanup (tickTask), unless there
		// will be none.
		for _, t := range tasks {
			c.tickRecords(p, idx, t, news)
			c.tickBaseWait(p, idx, t, news)
			if !t.Status().Delivered() || listErr != nil {
				c.tickDriver(p, idx, t)
			}
		}
		if listErr != nil {
			news.heldBack(name, "crew tick sent workers and goal leads nothing, cleaned up no worktree, marked no task waiting on you, closed no goal and dispatched nothing, since crew %v", listErr)
			continue
		}
		// A paused project still gets the steps that start no session (cleanup,
		// needs-input, goal done); those that would start one are held back,
		// saying so, until crew resume.
		paused := p.Paused()
		for _, t := range tasks {
			c.tickTask(p, idx, t, as, paused, news)
		}
		for _, g := range c.goals(name) {
			c.tickGoal(p, g, as, paused, news)
		}
	}
	// Dispatch counts the workers running, so it waits too: each project's
	// line above says so.
	if listErr == nil {
		c.dispatchReady(scope, news)
	}
}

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
	cmd.Args[0] = "crew" // callName names a stopped step 'crew sync …', whatever the binary's file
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

// tickLimit is how long a tick may run (watchTick). A step starts after its
// tick, so the tick's limit comes first and watchTick stops the step: what the
// step's limit adds is how. The step takes the TERM to end its own calls, each
// by its own limit's rules. They run in sessions of their own, so a launch's
// daemon outlives the step, as does a worker. Ending them takes a step up to
// stopGrace, so it has twice that before KILL.
var tickLimit = limit{after: 30 * time.Minute, grace: 2 * stopGrace}

// watchTick stops crew tick once it has run for tickLimit, so the next tick
// starts on schedule: it ends the steps and calls in flight, says which, and
// exits 1. stop ends the watch.
func watchTick() (stop func()) {
	t := time.AfterFunc(tickLimit.after, func() {
		with := ""
		if names := calls.end(); len(names) > 0 {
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
// paused or not: a restack crew was stopped in, or one a refused push holds
// up (each tick counts toward a session), what settles its nudge
// questions, its PR's new comments, red CI and conflicts. A driven task's
// restack is its driver's. None of it reads the sessions. It goes before
// tickTask's, so the nudge and waiting-on-you rules there see a task whose
// worker moved on as the worker's, not as waiting on a settled question.
func (c *Crew) tickRecords(p *Project, idx Branches, t Task, news *tickNews) {
	id, st := t.ID(), t.Status()
	if !st.InFlight() {
		return
	}
	// No session starts in the worktree until the restack is through
	// (launchSession). crew restack exits 4 while another is still at it.
	switch {
	case t.stepStatus().driven: // its driver settles it
	case t.restacking():
		if c.step(nil, "restack", t.Path, "--tick") == 0 {
			news.did(p.Name, "%s: the restack crew was stopped in is through", id)
		}
	default:
		if _, refused := refusedRestack(t, p.Repo()); refused {
			// Only counts the tick: crew status already says the restack is stuck.
			c.step(nil, "restack", t.Path, "--tick")
		}
	}
	// Questions crew can't read count as none here: crew settle couldn't read
	// them either, and the needs-input check below holds the task back.
	if open, _ := t.OpenQuestions(); len(ofKind(open, QuestionNudge)) > 0 {
		if c.step(nil, "settle", t.Path) == 0 {
			news.did(p.Name, "%s: its worker moved on; nudge question settled", id)
		}
	}
	// crew feedback also writes any round a stopped run recorded, even with no
	// new comments to read.
	if t.PR() != "" && (prMayHaveNewComments(t) || t.hasUnwrittenRounds()) {
		// crew feedback reports what it recorded only in the task file, so compare
		// before and after.
		rounds, asked := t.Get("review_rounds"), openCount(t)
		if c.step(nil, "feedback", t.Path) == 0 {
			if now := t.Get("review_rounds"); now != rounds {
				news.did(p.Name, "%s: review round %s recorded", id, now)
			}
			if n := openCount(t); n != asked {
				news.did(p.Name, "%s: %d comment(s) from collaborators, for you", id, n-asked)
			}
		}
	}
	// crew sync's ci_state is only a filter: crew ci-fix reads the checks again,
	// and decides. It exits 0 when it recorded a round or a question.
	if st == PROpen && t.Get("ci_state") == string(ciFailing) {
		// The news says what crew ci-fix recorded: a question for the user, or a
		// round that sends the red CI to the worker. It exits 0 only once it has
		// read the records and added to them, so the reads here fail only when
		// it does nothing (before crew migrate, say), and there's no news.
		before, _ := t.Records()
		asked, sent := openCount(t), len(redCIRounds(before))
		if c.step(nil, "ci-fix", t.Path) == 0 {
			after, _ := t.Records()
			switch rounds := redCIRounds(after); {
			case openCount(t) != asked:
				news.did(p.Name, "%s: CI still red after %d CI rounds the branch caused, for you", id, ciFixes(after))
			case len(rounds) > sent:
				newest := rounds[len(rounds)-1]
				news.did(p.Name, "%s: CI round %d recorded: red on %s", id, newest.Number, newest.RedCI.Head)
			}
		}
	}
	// Likewise mergeable: crew catch-up reads the PR again, and decides. It exits
	// 0 when it recorded a round. A stacked task's conflicts are a restack's.
	if _, stacked := idx.parentOf(t); st == PROpen && t.Get("mergeable") == conflicting && !stacked {
		if c.step(nil, "catch-up", t.Path) == 0 {
			news.did(p.Name, "%s: catch-up round %s recorded: conflicts with %s", id, t.Get("review_rounds"), t.Base())
		}
	}
}

// tickTask is the rest of one task's share of a tick, for a task already under
// way, with as what claude agents lists: its cleanup once it has delivered
// (Status.Delivered), or what its worker is sent while it's in flight, which is
// nothing while its project is paused. A driven task's worker is sent nothing: its
// driver does all that (tickDriver). Dispatching ready tasks is dispatchReady's.
func (c *Crew) tickTask(p *Project, idx Branches, t Task, as Agents, paused bool, news *tickNews) {
	id, st := t.ID(), t.Status()
	if st.Delivered() {
		if t.Worktree() != "" {
			c.tickCleanup(p, t, news)
		}
		// After the cleanup, which a running driver holds up: with a driver that fails on
		// every tick, it would never be done. A last move needs no worktree.
		c.tickDriver(p, idx, t)
		return
	}
	if !st.InFlight() || t.stepStatus().driven {
		return
	}
	job := t.WorkerJob()
	if movedHere(t, as) {
		// A paused project's task goes on below: it can still be marked as
		// waiting on the user.
		if paused {
			news.heldBack(p.Name, "%s: a fresh worker for it here waits: %s is paused", id, p.Name)
		} else {
			var errs strings.Builder
			if c.step(&errs, "followup", t.Path, "--fresh", "--note", "This task moved to "+c.Host+"; your earlier session is gone. Rebuild context from the task file and the branch.") == 0 {
				news.did(p.Name, "%s: its worker and worktree aren't on this machine; a fresh worker picks it up", id)
			} else {
				warn("%s: couldn't start a fresh worker for it here: %s", id, strings.TrimRight(errs.String(), "\n"))
			}
			return
		}
	}
	// A retarget crew makes itself needs no worker, free or not.
	c.tickRetarget(p, idx, t, paused, news)
	// The rest needs the worker free (see busy); a busy one is left for a later
	// tick. It does at most one thing, in this order: send what the worker hasn't
	// had (forWorker), or mark the task as waiting on the user. A nudge that
	// asks the lead instead does both: the question it adds is what the task
	// then waits on.
	send, held := c.forWorker(p, idx, t, as.find(job))
	busy := as.jobBusy(job)
	switch {
	case held != "":
		news.heldBack(p.Name, "%s: %s", id, held)
	case send == nil: // nothing to send
	case busy:
		news.heldBack(p.Name, "%s: %s waiting for its worker (%s)", id, send.what, as.jobState(job))
	case paused:
		news.heldBack(p.Name, "%s: %s waits: %s is paused", id, send.what, p.Name)
	default:
		// The command runs in a process of its own; a question it adds for the
		// lead lands in the task file, which t reads afresh. A command that fails
		// counts as tried, so the task isn't marked waiting on the strength of it.
		asked := openCount(t)
		if c.step(nil, append([]string{send.command}, t.Path)...) != 0 {
			return
		}
		if openCount(t) == asked {
			sent := send.sent
			// A restack that's no longer due once the step is through is one
			// crew made itself. A session's comes later: the step only starts
			// it, and the branch stays where it was until the session pushes.
			if send.itself != "" && idx.restackReason(t, p.Repo()) == "" {
				sent = send.itself
			}
			news.did(p.Name, "%s: %s", id, sent)
			return
		}
		news.did(p.Name, "%s: %s", id, send.asked)
	}
	if busy { // it may still be answering its open questions
		return
	}
	// Read the status again: the task may have been merged or abandoned while
	// the steps above waited on GitHub.
	if st := t.Status(); !st.InFlight() || st == NeedsInput {
		return
	}
	// A task whose questions can't be read may be waiting on the user, or not,
	// so it's left as it is until they can be.
	switch open, err := t.OpenQuestions(); {
	case err != nil:
		news.heldBack(p.Name, "%s: can't tell whether it waits on you: %v", id, err)
	case len(open) > 0:
		if c.step(nil, "set", t.Path, "status", string(NeedsInput)) == 0 {
			news.did(p.Name, "%s: waiting on you (%d open question(s))", id, len(open))
		}
	}
}

// openCount is how many questions on the task are open, for tick to say what a
// step it ran opened: none when crew can't read them, since a step can't open
// one then either.
func openCount(t Task) int {
	open, _ := t.OpenQuestions()
	return len(open)
}

// workerSend is what crew tick resumes a task's idle worker with: the crew
// command that sends it, what it is, and what tick says once it's sent. A nudge
// can ask the lead instead of resuming the worker, and asked is what tick says
// then. A restack crew makes itself is done once the step is through, and
// itself is what tick says then.
type workerSend struct{ command, what, sent, asked, itself string }

// tickRetarget points a task's PR at its base when crew sync saw it target
// another branch and the branch needs no rebase (onBase), with crew restack,
// which does it with no session. A retarget that comes with a rebase goes in
// the rebase's note instead (forWorker). One that GitHub refused records
// nothing, so each tick tries it again and says why it couldn't. Once crew
// has made one, or asked a rebase's worker for it (retarget_sent is the
// base), tick leaves the PR alone: crew restack would refuse it without
// --again.
func (c *Crew) tickRetarget(p *Project, idx Branches, t Task, paused bool, news *tickNews) {
	repo := p.Repo()
	reason := idx.retargetReason(t, repo)
	if reason == "" || !idx.onBase(t, repo) || t.Get("retarget_sent") == t.Base() {
		return
	}
	what := "retarget (" + reason + ")"
	if held := restackWaits(t, what); held != "" {
		news.heldBack(p.Name, "%s: %s", t.ID(), held)
		return
	}
	if paused {
		news.heldBack(p.Name, "%s: %s waits: %s is paused", t.ID(), what, p.Name)
		return
	}
	var errs strings.Builder
	if c.step(&errs, "restack", t.Path) != 0 {
		rest, why := splitRefusal(errs.String())
		fmt.Fprint(os.Stderr, rest)
		news.heldBack(p.Name, "%s: %s; the next tick tries again", t.ID(), why)
		return
	}
	news.did(p.Name, "%s: PR retargeted to %s (%s)", t.ID(), t.Base(), reason)
}

// restackWaits is empty when a restack or a retarget, what, that's due for t
// can go now, and otherwise says why it can't: crew sends one only once t is
// pr-open, and one before t's first hand-over is its own worker's to run.
func restackWaits(t Task, what string) string {
	if st := t.Status(); st != PROpen {
		switch handedOver, err := t.HandedOver(); {
		case err != nil:
			return fmt.Sprintf("%s held back: crew can't tell whether the task has been handed over: %v", what, err)
		case !handedOver:
			return fmt.Sprintf("%s isn't crew's to send: %s", what, movesBeforeHandOver)
		}
		return fmt.Sprintf("%s waits until the task is %s; it's %s", what, PROpen, st)
	}
	return ""
}

// forWorker is the first of these that a task's worker, a (nil when claude
// agents doesn't list it), hasn't had: unsent review rounds, word that a pause
// cut its last turn short, a nudge when its turn ended mid-task, or a rebase,
// with its PR's retarget if it needs one. Nothing goes out twice:
// last_round_sent, interrupted and restack_sent record what was sent, and the
// nudge's Log line records a nudge. A rebase that's due but can't go yet is
// held back instead, and held says why.
func (c *Crew) forWorker(p *Project, idx Branches, t Task, a *Agent) (send *workerSend, held string) {
	if atoiOr0(t.Get("review_rounds")) > atoiOr0(t.Get("last_round_sent")) {
		unsent := unsentRounds(t)
		return &workerSend{command: "followup", what: unsent, sent: unsent + " sent to its worker"}, ""
	}
	if t.Get("interrupted") != "" {
		return &workerSend{command: "followup", what: "word that the pause is over", sent: "its worker carries on after the pause"}, ""
	}
	if stalled(t, a) {
		return &workerSend{command: "nudge", what: "a nudge", sent: "its worker's turn ended mid-task; nudged it",
			asked: "its worker stalled and can't be nudged, for the lead"}, ""
	}
	repo := p.Repo()
	// As in crew restack: a retarget goes with a rebase when there is one, so a
	// rebase that has to wait (for its parent's, say) holds its retarget back
	// with it. One with nothing to rebase is crew's own (tickRetarget).
	if reason := idx.restackReason(t, repo); reason != "" {
		parent, _ := idx.parentOf(t)
		target := idx.restackTarget(t, repo)
		switch {
		case parent.Status() == Abandoned: // before sent already: a restack sent onto it can't help now
			return nil, fmt.Sprintf("restack held back: %s was abandoned; give it another base with 'crew set %s base <branch>'", parent.ID(), t.ID())
		case target != "" && t.Get("restack_sent") == target:
			return nil, "" // sent already
		case idx.parentNeedsRestack(t, repo):
			return nil, fmt.Sprintf("restack (%s) waits for %s's own restack", reason, parent.ID())
		case target == "":
			return nil, fmt.Sprintf("restack (%s) waits: origin has no branch %s", reason, idx.effectiveBase(t))
		}
		what := "restack (" + reason + ")"
		if held := restackWaits(t, what); held != "" {
			return nil, held
		}
		return &workerSend{command: "restack", what: what, sent: "restack sent to its worker (" + reason + ")",
			itself: "restacked by crew (" + reason + ")"}, ""
	}
	return nil, ""
}

// dispatchReady dispatches the ready tasks tick dispatches (tickDispatches),
// across the scope's projects ("" for every one) but the paused ones, highest
// priority first and then in ledger order. It's the tick's last step, so
// workers made busy by this tick's review rounds and restacks count against
// MAX_WORKERS. A task waiting on other
// tasks is skipped without running crew dispatch, which saves a process; one
// that dispatch holds back (exit 4), by a cap say, is left for the next tick.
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

// prMayHaveNewComments: GitHub moves a PR's updatedAt (recorded as pr_updated by
// crew sync) whenever a comment is posted or a review submitted. A PR that hasn't
// changed since crew feedback last read it has no new comments, and reading them
// costs three API calls. Without either time, assume it may have some.
func prMayHaveNewComments(t Task) bool {
	updated, since := t.Get("pr_updated"), t.Get("feedback_since")
	return updated == "" || since == "" || updated > since
}

// movedHere: a task in progress that moved here from another machine. crew records
// a worktree for it that isn't here, and this machine's claude agents doesn't know
// its worker, whose session stayed behind. The fresh worker crew tick then starts
// is recorded, and listed by the next tick, so this holds once.
func movedHere(t Task, as Agents) bool {
	st, wt := t.Status(), t.Worktree()
	return st.WorkersTurn() && wt != "" && !isDir(wt) && !as.jobListed(t.WorkerJob())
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
	if !gitOK(c.Home, "fetch", "-q", "origin") {
		return "", false
	}
	holder, ok := c.originHolder()
	if !ok || holder == c.Host {
		return "", false
	}
	return holder, c.holder() == c.Host || exists(c.leaseLost())
}

// standDown: another machine has claimed the lease, so this one steps back: its
// sessions stopped, what origin lacks kept on lost/<host>-<time>, its home reset
// to origin, and its services off. Run with the tick lock held. The services go
// off last, so a stand-down that fails on the way leaves the tick on to try
// again.
func (c *Crew) standDown(holder string, news *tickNews) error {
	if holder == "" {
		holder = "no machine"
	}
	news.did("", "crew now runs on %s; standing down here", holder)
	news.save() // this machine holds nothing back now
	// It stands down all the same: another machine runs the crew now.
	if as, err := c.listAgents(); err != nil {
		warn("crew stopped none of its sessions here, so stop them in claude agents: %v", err)
	} else {
		c.stopCrewJobs(as)
		fmt.Println("crew sessions stopped")
	}
	if err := c.takeLock(); err != nil {
		return err
	}
	defer c.unlock()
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
	disableServices()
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
