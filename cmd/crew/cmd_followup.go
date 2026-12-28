package main

// Commands that act on a task's worker session: crew followup resumes it,
// crew attach opens it in this terminal, and crew restack starts a fresh one with a
// rebase to run (or retargets a PR itself).

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
)

func init() {
	addCommand("followup", cmdFollowup)
	addHelp(helpEntry{
		section: helpTasks,
		order:   110,
		usage:   `crew followup TASK [--fresh] [--note TEXT]`,
		text:    `Resume the task's worker on the latest round/note`,
	})
}

// crew followup TASK [--fresh] [--note TEXT]
func cmdFollowup(c *Crew, args []string) error {
	if err := c.tools.need("claude"); err != nil {
		return err
	}
	var arg, note string
	fresh := false
	for len(args) > 0 {
		switch {
		case args[0] == "--fresh":
			fresh, args = true, args[1:]
		case args[0] == "--note" && len(args) > 1:
			note, args = args[1], args[2:]
		default:
			arg, args = args[0], args[1:]
		}
	}
	if arg == "" {
		return usage("crew followup TASK [--fresh] [--note TEXT]")
	}
	t, err := c.resolveTask(arg)
	if err != nil {
		return err
	}
	_, err = c.followup(t, "crew followup", followupWith{fresh: fresh, note: note})
	return err
}

// followupWith is what a followup's caller adds to what the task itself holds
// (review rounds not yet sent, word of a pause).
type followupWith struct {
	fresh   bool   // start a fresh worker rather than resume the last one
	stalled bool   // tell the worker its turn ended mid-task (crew nudge)
	note    string // a note from the lead
}

// followup resumes a task's worker with the review rounds it hasn't been sent, a
// note from the lead, word that a pause cut its last turn short (interrupted), or
// word that its turn ended mid-task (stalled), or several of these; or starts a
// fresh worker when with.fresh is set, when the resume would cost more than a
// fresh start (coldResume), or when relaunch finds it must. Any change of status
// it makes is recorded as by, the crew command that sent it.
//
// It's an operation (operation.go). A session claude started that crew couldn't
// record ends in an unrecordedSession, and a worktree followup couldn't bring
// back to this machine in a worktreeError.
func (c *Crew) followup(t Task, by string, with followupWith) (followupSent, error) {
	p, err := c.loadProject(t.Project())
	if err != nil {
		return followupSent{}, err
	}
	// Taken before the checks, so they see what a cleanup that just finished left.
	held, err := c.worktreeLock(p, t)
	if err != nil {
		return followupSent{}, err
	}
	defer held.Close()
	return c.followupInWorktree(p, t, by, with)
}

// followupInWorktree is followup for a caller that holds t's worktree lock
// already.
func (c *Crew) followupInWorktree(p *Project, t Task, by string, with followupWith) (followupSent, error) {
	// Building the launcher reads the worker settings, so a bad one stops here,
	// before anything changes.
	start, err := c.launchWorker(p, t.Model(), t.Effort())
	if err != nil {
		return followupSent{}, err
	}
	// A restack session ran one restack and nothing else, so the worker after it
	// starts fresh, on the task's own model.
	restack, err := c.launchRestack(p)
	if err != nil {
		return followupSent{}, err
	}
	afterRestack := t.Get("worker_fingerprint") == restack.fingerprint
	// A bad mcp.json would stop the launch; stop here instead, before anything changes.
	if _, err := c.projectMCPServers(p.Name, p.Settings); err != nil {
		return followupSent{}, err
	}
	workers := c.listWorkers()
	noted := with.note != ""
	if err := c.followupRefusal(p, t, workers, noted); err != nil {
		return followupSent{}, err
	}
	rounds, sent := atoiOr0(t.Get("review_rounds")), atoiOr0(t.Get("last_round_sent"))
	newRound, interrupted := rounds > sent, t.Get("interrupted") != ""
	if !newRound && with.note == "" && !interrupted && !with.stalled {
		return followupSent{}, fail("nothing new for %s: no new review round (run 'crew feedback %s') and no --note", t.ID(), t.ID())
	}
	c.warnManyRounds(p, t)
	// The worktree may not be on this machine: the task moved here, say.
	rebuilt, err := c.ensureWorktree(p, t)
	if err != nil {
		return followupSent{}, err
	}
	wt := t.Worktree()

	prompt := fmt.Sprintf("New input for task %s (task file: %s).", t.ID(), t.Path)
	if newRound {
		prompt += fmt.Sprintf(" New review feedback is in %s under '## Review rounds'; follow your review-round workflow.", unsentRounds(t))
		if p.Settings["REPLY_TO_THREADS"] == "yes" {
			prompt += " Reply to each GitHub comment in those rounds with `crew reply`."
		} else {
			prompt += " Don't reply to the comments on the PR: this project has REPLY_TO_THREADS off."
		}
	}
	if interrupted {
		prompt += " " + carryOn
	}
	if with.stalled {
		prompt += " " + stalledNote
	}
	if with.note != "" {
		prompt += " Note from the lead (also check Decisions, in crew show " + t.ID() + "): " + with.note
	}
	// The branch here and origin's can differ: after a rebase a restack
	// session didn't push, or a suggestion applied on GitHub, say.
	if line := disagreement(t, p.Repo()); line != "" {
		prompt += " " + line
	}
	if err := c.lock(); err != nil {
		return followupSent{}, err
	}
	// Again under the lock: a task merged or abandoned since the caller read
	// it, by another crew command, keeps its worker stopped, and
	// so does a pause. It reads the workers from the same listing, since listing
	// them again would cost another claude agents call.
	if err := c.followupRefusal(p, t, workers, noted); err != nil {
		return followupSent{}, err
	}
	next, err := followupStatus(t, noted)
	if err != nil {
		return followupSent{}, err
	}
	// Why crew starts a fresh worker where the caller didn't ask for one: after
	// a restack, or when resuming would cost more. A fresh start the caller
	// asked for, or one a changed model, effort or settings needs, keeps the
	// label relaunch gives it.
	why := ""
	switch {
	case afterRestack:
		why = "its last session only ran a restack"
	case !with.fresh && start.changedSince(t.Doc) == "":
		why = coldResume(t.Get("worker_session"), time.Now())
	}
	l, err := c.relaunch(start, t.Doc, wt, prompt, pickUpPrompt(t, p.Name, wt, newRound), with.fresh || why != "")
	if err != nil {
		return followupSent{}, err
	}
	if why != "" {
		l.mode = "fresh: " + why
	}
	l.record(t.Doc)
	t.Set("last_round_sent", fmt.Sprint(rounds))
	t.Set("interrupted", "")
	if err := t.SetStatus(next, by); err != nil {
		c.warn("%s's worker has it, but crew couldn't record that the task is %s: %v", t.ID(), next, err)
	}
	if err := t.recordFollowup(by); err != nil {
		c.warn("%s's worker has it, but crew couldn't record the followup: %v", t.ID(), err)
	}
	t.Touch()
	msg := fmt.Sprintf("followup (%s): worker %s", l.mode, l.job)
	if interrupted {
		msg += ", carrying on after a pause"
	}
	if with.stalled {
		msg += ", as its turn ended mid-task"
	}
	if with.note != "" {
		msg += " — note: " + with.note
	}
	t.Log(msg)
	c.commit("followup " + p.Name + "/" + t.ID())
	c.printf("followup sent to %s → worker %s (%s)\n", t.ID(), l.job, l.mode)
	return followupSent{job: l.job, mode: l.mode, worktree: rebuilt}, nil
}

// followupSent is what followup sent: the worker it went to and how ("resume",
// "fresh" or "fresh: <why>"), as the task's Log says, and, when the task's
// worktree wasn't on this machine, how followup brought it back.
type followupSent struct {
	job      string
	mode     string
	worktree string // "" when it was here
}

// followupRefusal is why followup would send t's worker nothing now, with a
// note from the lead or without (noted), or nil when it would send. It checks,
// in this order, that:
//   - the task has a worker, and isn't finished;
//   - crew can tell and record the status it would move to;
//   - its project isn't paused;
//   - claude agents listed the workers, and t's isn't busy;
//   - this machine runs the crew.
//
// followup asks it before it sends and again under the ledger lock, and
// noteRefusal for a caller that asks first.
func (c *Crew) followupRefusal(p *Project, t Task, workers *workerList, noted bool) error {
	if !t.Dispatched() {
		return fail("%s has no worker yet; dispatch it first", t.ID())
	}
	// Before the pause and busy checks: crew never resumes a finished task's
	// worker, so "resume the project" or "wait for it" would be bad advice.
	if st := t.Status(); st.Finished() {
		return fail("%s is %s; not resuming its worker", t.ID(), st)
	}
	// A followup may move the task to its worker's turn, which it records. One
	// that leaves the status as it is records nothing.
	next, err := followupStatus(t, noted)
	if err != nil {
		return fail("not sending %s's worker anything, since crew can't tell which status it moves to: %v", t.ID(), err)
	}
	if next != t.Status() {
		if err := t.canRecordStatus(); err != nil {
			return fail("not sending %s's worker anything, since crew can't record the status it moves to: %v", t.ID(), err)
		}
	}
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	if workers.err != nil {
		return fail("not sending %s's worker anything, since crew can't tell whether it's busy: %v", t.ID(), workers.err)
	}
	if as, job := workers.agents, t.WorkerJob(); as.jobBusy(job) {
		// A round sent any other way would go out again: only crew records last_round_sent.
		if atoiOr0(t.Get("review_rounds")) > atoiOr0(t.Get("last_round_sent")) {
			return fail("worker %s is busy (%s). 'crew followup %s' sends %s once it's free", job, as.jobState(job), c.taskArg(t), unsentRounds(t))
		}
		return fail("worker %s is busy (%s). Wait for it, answer it in your terminal with crew attach %s, or SendMessage %s a note", job, as.jobState(job), c.taskArg(t), t.Get("worker_name"))
	}
	return c.requireHost()
}

// noteRefusal is why followup would refuse a note for t now, or nil when it
// would send one, for a caller that asks before the user writes the note. It
// gives followup's own reasons, with the workers as claude agents lists them
// now. What only sending can find, such as claude starting no session, is
// still followup's to report.
func (c *Crew) noteRefusal(t Task) error {
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	return c.followupRefusal(p, t, c.listWorkers(), true)
}

// unsentRounds names the review rounds the task's worker hasn't been sent yet:
// "round 3", or "rounds 2 to 4" when several piled up while it was busy, or "" when
// there are none. For a task with a driver, those are the rounds no step has taken up.
func unsentRounds(t Task) string {
	from, to := atoiOr0(t.Get("last_round_sent"))+1, atoiOr0(t.Get("review_rounds"))
	if t.stepStatus().driven {
		records, _ := t.Records() // when crew can't read them, the task's status says so
		from, to = roundsNotTakenUp(records)
	}
	switch {
	case from > to:
		return ""
	case from == to:
		return fmt.Sprintf("round %d", to)
	}
	return fmt.Sprintf("rounds %d to %d", from, to)
}

// followupStatus is the status a followup moves the task to: addressing-feedback
// when it sends a review round, its worker's turn when a note from the lead
// (noted) answers a task that waits on you (backToWorker), and otherwise the
// status the task has. Word of a pause alone leaves the status as the worker
// last set it: a pause can land after it set pr-open.
func followupStatus(t Task, noted bool) (Status, error) {
	switch st := t.Status(); {
	case atoiOr0(t.Get("review_rounds")) > atoiOr0(t.Get("last_round_sent")):
		return AddressingFeedback, nil
	case noted && !st.WorkersTurn():
		return backToWorker(t)
	default:
		return st, nil
	}
}

// backToWorker is the status a note gives a task that waits on you. A question
// goes back to the worker's turn it was asked in, which the status history
// tells, so one asked in a review round goes back to addressing-feedback.
// Anything else goes to working.
func backToWorker(t Task) (Status, error) {
	if t.Status() != NeedsInput {
		return Working, nil
	}
	s, err := statusBeforeNeedsInput(t)
	if err != nil {
		return "", err
	}
	if !s.WorkersTurn() {
		return Working, nil
	}
	return s, nil
}

// statusBeforeNeedsInput is the last status in the task's status history that
// isn't needs-input, or working when it has none.
func statusBeforeNeedsInput(t Task) (Status, error) {
	history, err := t.StatusHistory()
	if err != nil {
		return "", err
	}
	before, _ := lastBesidesNeedsInput(history)
	return before, nil
}

// lastBesidesNeedsInput is the last status in history that isn't needs-input, and
// when the task came to it, or working when it has none.
func lastBesidesNeedsInput(history []Record) (Status, time.Time) {
	for _, r := range slices.Backward(history) {
		if s := r.StatusChanged().To; s != NeedsInput {
			return s, r.At
		}
	}
	return Working, time.Time{}
}

func init() {
	addCommand("attach", cmdAttach)
	addHelp(helpEntry{
		section: helpTasks,
		order:   120,
		usage:   `crew attach TASK`,
		text: `Attach this terminal to the task's worker; a
followup or tick that resumes the worker ends it`,
	})
}

// crew attach TASK: attaches this terminal to the task's worker, as `claude
// attach <job>` does. crew holds no lock while attached: a followup or a tick that
// resumes the worker stops its idle process first, and that ends the attach.
func cmdAttach(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage("crew attach TASK")
	}
	// A session's Bash has no terminal to hand over, so a lead that follows a
	// hint would get a claude that can't be used.
	if os.Getenv("CLAUDECODE") != "" {
		return fail("crew attach needs your own terminal, not a Claude Code session; run 'crew attach %s' in one", args[0])
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	if t.WorkerJob() == "" {
		return fail("no worker has run for %s yet", t.ID())
	}
	return c.tools.execClaude(c.claude("attach", t.WorkerJob()))
}

func init() {
	addCommand("restack", cmdRestack)
	addHelp(helpEntry{
		section: helpTasks,
		order:   130,
		usage:   `crew restack TASK [--again | --tick]`,
		text: `Rebase a stacked task after its parent moved or
merged (bottom of the stack first), push it, and point
its PR at its base, with no session; a fresh worker on
Sonnet does a rebase that needs judgment (a conflict,
a merge commit's change the rebase would drop,
uncommitted changes, a worktree off its branch, branches
that disagree); only for a pr-open task; --again sends a
rebase, or makes a retarget, crew has already sent or
made; --tick only finishes a restack crew was stopped in,
and counts a tick while git refuses crew's push of one`,
	})
}

// crew restack TASK [--again | --tick]: rebases a task's branch after its
// parent moved or merged, or points its PR at the task's base when GitHub has
// it targeting another branch, or both. crew does a rebase itself when nothing needs
// judgment (cleanRestack), and otherwise has a fresh worker (startRestack) do
// the rebase, the push and any retarget. Either records a new base only once
// the push has succeeded, so a failed restack still shows as one that's needed.
// A retarget with nothing to rebase crew makes itself (retarget). restack_sent
// records the commit the last rebase was asked onto, and retarget_sent the base
// the last retarget asked or made for, so neither is sent or made twice unless
// --again.
//
// A restack waits until the task is pr-open. Before its
// first hand-over, the task's own worker moves it (refuseOffBase).
//
// One crew restack of a task runs at a time, holding the task's restack lock,
// since a clean restack lets go of the ledger lock while it pushes. Each first
// finishes a restack crew was stopped in (finishCutShort). With --tick, that's
// all it does, besides counting a tick while a refused push holds the restack
// up (countRefusedTick). crew tick no longer runs crew restack, with --tick or
// without: a task's driver does its restacks.
func cmdRestack(c *Crew, args []string) error {
	if err := c.tools.need("git"); err != nil {
		return err
	}
	arg, again, tick := "", false, false
	for _, a := range args {
		switch a {
		case "--again":
			again = true
		case "--tick":
			tick = true
		default:
			arg = a
		}
	}
	if arg == "" || again && tick {
		return usage("crew restack TASK [--again | --tick]")
	}
	t, err := c.resolveTask(arg)
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	repo, idx := p.Repo(), c.branches(p.Name)
	if !t.Dispatched() {
		return fail("%s has no branch yet; dispatch it first", t.ID())
	}
	// Refuse a task there's nothing to send for before making its worktree.
	if st := t.Status(); st.Finished() {
		return fail("%s is %s; not restacking it", t.ID(), st)
	}
	held, err := c.worktreeLock(p, t)
	if err != nil {
		return err
	}
	defer held.Close()
	// Records crew can't read hold no restack it could finish, and a clean
	// restack can't start one in them either (cleanRestack).
	records, _ := t.Records()
	if stopped, open := openRestack(records); open {
		if err := c.finishCutShort(p, t, stopped); err != nil {
			return err
		}
		// It returns holding the ledger lock. What follows takes it once it
		// has made the worktree, which runs without it.
		c.unlock()
	}
	if tick {
		return c.countRefusedTick(p, idx, t)
	}
	parent, stacked := idx.parentOf(t)
	if !stacked && !idx.prOffBase(t) {
		return fail("%s has nothing to restack: it isn't stacked (its base '%s' isn't another task's branch), and no open PR of its targets another branch", t.ID(), t.Base())
	}
	if st := t.Status(); st != PROpen {
		switch handedOver, err := t.HandedOver(); {
		case err != nil:
			return fail("not restacking %s, since crew can't tell whether it has been handed over: %v", t.ID(), err)
		case !handedOver:
			return notYet("%s hasn't been handed over: %s", t.ID(), movesBeforeHandOver)
		}
		return notYet("%s is %s; a restack waits until it's %s", t.ID(), st, PROpen)
	}
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	if err := t.canRecordStatus(); err != nil {
		return fail("not restacking %s, since crew can't record that it's working: %v", t.ID(), err)
	}
	// On a machine the task moved to, its branch may be on origin only, and
	// its worktree missing: make it, so crew can tell whether the branch is on
	// its base. A retarget goes ahead while the worker is busy in one that's here.
	if err := c.makeMissingWorktree(p, t); err != nil {
		return err
	}
	if !gitOK(repo, "fetch", "--quiet", "origin") {
		warn("git fetch failed; using local refs")
	}
	if stacked {
		if err := c.lock(); err != nil {
			return err
		}
		moved, err := noteBaseSHA(t, parent, repo)
		if moved {
			c.commit("base_sha " + p.Name + "/" + t.ID())
		}
		c.unlock()
		if err != nil {
			return fmt.Errorf("%s: can't record base_sha: %w", t.ID(), err)
		}
	}
	// With nothing to rebase, a retarget goes on its own, whatever the parent's
	// state. Otherwise it goes in the rebase note, and waits with it.
	retarget := idx.retargetReason(t, repo)
	if retarget != "" && idx.onBase(t, repo) {
		return c.retarget(p, t, retarget, again)
	}
	if stacked {
		// A rebase's worker gets its worktree set up as any worker's is,
		// WORKTREE_COPY files and all.
		if _, err := c.ensureWorktree(p, t); err != nil {
			return err
		}
		return c.sendRebase(p, idx, t, parent, retarget, again)
	}
	if retarget == "" {
		return fail("origin has no branch %s yet, so %s's PR can't target it", t.Base(), t.ID())
	}
	return fail("%s's branch doesn't start on %s (base_sha %s isn't on it), so its PR would bring other commits there. crew restack rebases only stacked tasks; tell its worker what to do with 'crew followup %s --note'", t.ID(), t.Base(), cut(t.Get("base_sha"), 12), t.ID())
}

// retarget points the task's PR at its base, with nothing to rebase. crew does
// it itself, with no session: it changes no branch and no worktree, so it waits
// for no worker, and the worker stays the one on record, whose session the next
// round resumes. When GitHub refuses the edit, or can't be reached, the
// retarget is still due.
//
// crew restack holds the task's worktree lock, so no other retarget of the PR
// runs while GitHub answers without the ledger lock (retargetAndRecord).
func (c *Crew) retarget(p *Project, t Task, reason string, again bool) error {
	base := t.Base()
	if err := c.lock(); err != nil {
		return err
	}
	defer c.unlock()
	due, err := retargetDue(p, t, base, again)
	if err != nil || !due {
		return err
	}
	recorded, refused, err := c.retargetAndRecord(p, t, reason, base)
	switch {
	case refused != nil:
		return fail("couldn't retarget %s's PR to %s: %v", t.ID(), base, refused)
	case err != nil:
		return fail("retargeted %s's PR to %s, but couldn't record it: %v", t.ID(), base, err)
	case !recorded:
		fmt.Printf("%s's PR targets %s now; the task changed meanwhile, so crew recorded nothing of it\n", t.ID(), base)
		return nil
	}
	t.Touch()
	c.commit("retarget " + p.Name + "/" + t.ID())
	fmt.Printf("%s's PR targets %s now\n", t.ID(), base)
	return nil
}

// retargetAndRecord points t's PR at base, and records it: as pr_base, since
// that's GitHub's base now, and as retarget_sent. retarget_sent is the task's
// base, not the PR's: moving the task to yet another branch, even while GitHub
// answered, is a new retarget. When gh fails, it records nothing, and refused is
// what gh said. It also records nothing when the task's status or PR changed
// meanwhile. Which statuses a task may be retargeted in is the caller's to say.
//
// Call it with the ledger lock held. It lets go of the lock while GitHub
// answers, and returns holding it again, unless err says it couldn't take it
// back.
func (c *Crew) retargetAndRecord(p *Project, t Task, reason, base string) (recorded bool, refused, err error) {
	status, pr := t.Status(), t.PR()
	c.unlock()
	refused = p.retargetPR(pr, base)
	if err := c.lock(); err != nil {
		return false, refused, err
	}
	if refused != nil || t.Status() != status || t.PR() != pr {
		return false, refused, nil
	}
	t.Set("retarget_sent", base)
	t.Set("pr_base", base)
	t.Log(fmt.Sprintf("retarget (%s): the PR targets %s now", reason, base))
	return true, nil, nil
}

// retargetDue says whether the task's PR is still to be retargeted to base, as
// the ledger has it now. The task may have moved on since crew restack looked
// at it, another crew restack may have retargeted its PR since, and the
// project may have paused. When the PR targets base already, it says so and
// gives false. Call it with the ledger lock held.
func retargetDue(p *Project, t Task, base string, again bool) (bool, error) {
	if st := t.Status(); st != PROpen {
		return false, fail("%s is %s now; not retargeting its PR", t.ID(), st)
	}
	if t.Get("pr_base") == base {
		fmt.Printf("%s's PR targets %s already\n", t.ID(), base)
		return false, nil
	}
	// crew has retargeted the PR to this base before, or asked a rebase's
	// worker to (startRestack), yet it targets another branch: someone or
	// GitHub moved it back, or the worker didn't make it.
	if !again && t.Get("retarget_sent") == base {
		return false, fail("crew has already retargeted %s's PR to %s, or asked its worker to, yet it targets %s; retarget it again with --again", t.ID(), base, t.Get("pr_base"))
	}
	if err := refuseIfPaused(p); err != nil {
		return false, err
	}
	return true, nil
}

// sendRebase rebases a stacked task's branch onto its parent's latest commit,
// or onto what the parent merged into, and retargets its PR when that's needed
// too. retarget is retargetReason's answer for t. crew does it itself when it
// can (cleanRestack), and has a fresh worker do it when it can't.
func (c *Crew) sendRebase(p *Project, idx Branches, t Task, parent Task, retarget string, again bool) error {
	repo := p.Repo()
	// plan works out the rebase onto parent from the ledger and git as they
	// are: the tasks in idx read their files afresh.
	plan := func() (rebase, error) {
		pid := parent.ID()
		if idx.parentNeedsRestack(t, repo) {
			return rebase{}, fail("%s needs a restack itself (%s); restack it first, a stack goes bottom-up", pid, idx.restackReason(parent, repo))
		}
		if parent.Status() == Abandoned {
			return rebase{}, fail("%s is abandoned; give %s another base with 'crew set %s base <branch>' and tell its worker", pid, t.ID(), t.ID())
		}
		return idx.rebaseFor(t, parent, repo)
	}
	r, err := plan()
	if err != nil {
		return err
	}
	if r.reason == "" {
		fmt.Printf("%s already sits on %s's latest commit; nothing to restack\n", t.ID(), parent.ID())
		return nil
	}
	// Building the launcher reads the worker settings, and a bad mcp.json would
	// stop the launch: either stops here, before anything changes.
	start, err := c.launchRestack(p)
	if err != nil {
		return err
	}
	if _, err := c.projectMCPServers(p.Name, p.Settings); err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	// Check again under the lock: another command may have changed what the
	// rebase was planned from. The task may have moved on, or to another base
	// or branch, its parent may have merged, the same rebase may have been
	// sent, the project may have paused, and the worker may have been resumed.
	// The index's keys are the branches as they were, so build it again to find
	// the parent: a branch renamed meanwhile would still lead to it.
	changed := fail("%s's restack onto %s changed since crew worked it out; not sending it, and 'crew restack %s' works it out again", t.ID(), cut(r.onto, 12), c.taskArg(t))
	stillPlanned := func() error {
		if st := t.Status(); st != PROpen {
			return fail("%s is %s now; not restacking it", t.ID(), st)
		}
		idx = c.branches(p.Name)
		var stacked bool
		if parent, stacked = idx.parentOf(t); !stacked {
			return changed
		}
		if now, err := plan(); err != nil {
			return err
		} else if now != r {
			return changed
		}
		if !again && t.Get("restack_sent") == r.onto {
			return fail("%s's worker was already asked to restack onto %s; check its questions (crew show) and log, or send it again with --again", t.ID(), cut(r.onto, 12))
		}
		return refuseIfPaused(p)
	}
	// A busy worker would be working in the same worktree.
	idle := func() (Agents, error) {
		if err := stillPlanned(); err != nil {
			return nil, err
		}
		as, err := c.listAgents()
		if err != nil {
			return nil, fail("not restacking %s, since crew can't tell whether its worker is busy: %v", t.ID(), err)
		}
		if job := t.WorkerJob(); as.jobBusy(job) {
			return nil, fail("worker %s is busy (%s). Run 'crew restack %s' once it's free", job, as.jobState(job), c.taskArg(t))
		}
		return as, nil
	}
	as, err := idle()
	if err != nil {
		return err
	}
	// An idle worker's process stays open for a while after its turn, and could
	// take a prompt while crew rewrites its worktree: close it, as a resume
	// would. The session stays the one on record, for the next round to resume.
	// A process can take seconds to close, so crew waits without the lock, then
	// checks again that nothing has resumed the worker meanwhile.
	if session := t.Get("worker_session"); as.sessionOpen(session) {
		c.unlock()
		if job := c.closeSession(as, session); job != "" {
			return fail("job %s is still running, so crew didn't restack %s: it would work beside the rebase. Stop it in claude agents, then try again", job, t.ID())
		}
		if err := c.lock(); err != nil {
			return err
		}
		if as, err = idle(); err != nil {
			return err
		}
		// Something resumed the worker while its process closed.
		if as.sessionOpen(t.Get("worker_session")) {
			return changed
		}
	}
	then, retargetTo := r.afterPush(t, retarget)
	wt := t.Worktree()
	// Nothing for a session to face means crew made the restack itself.
	faces, err := c.cleanRestack(p, t, r, retargetTo)
	if err != nil || faces == "" {
		return err
	}
	// cleanRestack may have let go of the lock to push: check again before a
	// session gets the restack, and that the task's worktree is still the one
	// cleanRestack looked at, since the session starts there.
	if err := stillPlanned(); err != nil {
		return err
	}
	if t.Worktree() != wt {
		return changed
	}
	return c.startRestack(p, t, start, faces+" Restack ("+r.reason+"): "+r.steps("follow your restack workflow")+then, r.onto, retargetTo)
}

// restackModel is the model a restack runs on, whatever the task's own: a
// rebase, with the exact commands to run, needs no more.
const restackModel = "sonnet"

// pickUpPrompt opens a fresh worker's first message, before its input: the
// task and project, the task file and the worktree, and where to start. One
// sent review rounds starts from them and the brief's bounds, as the
// implementer's exception for "You are picking up review rounds" says; any
// other reads the whole task file and the branch first. Either is led to
// changes an earlier session left uncommitted, which the branch doesn't show.
func pickUpPrompt(t Task, project, wt string, newRound bool) string {
	prompt := fmt.Sprintf("You are picking up task %s in project %s, which already has work on its branch.\nTask file: %s\nWorktree (your working directory): %s\nRead the whole task file with crew show %s (including Decisions, Review rounds and Log) and inspect the branch (git log, gh pr view) before acting.",
		t.ID(), project, t.Path, wt, t.Path)
	if newRound {
		prompt = fmt.Sprintf("You are picking up review rounds on task %s in project %s, which already has work on its branch.\nTask file: %s\nWorktree (your working directory): %s\nStart from the rounds named below and the task file's Goal, Acceptance criteria, Out of scope and Decisions: you judge the rounds against them. crew show %s prints the file with its decisions. Don't read the whole task file or review the branch first; read the rest only as far as the rounds, or the rest of this message, need.",
			t.ID(), project, t.Path, wt, t.Path)
	}
	if out, _ := uncommitted(wt); out != "" {
		prompt += "\n" + uncommittedChanges
	}
	return prompt
}

// disagreement tells t's worker that its branch here and origin's, as last
// fetched, are different commits, or nothing when they're the same, or
// either is missing. It says how to bring them together: push when the branch
// here builds on origin's, push over origin's when it holds every change
// origin's made since the two last shared a commit (a rebase not yet pushed,
// say), and otherwise bring those changes in. When git can't tell, the worker
// hears the safer advice: bring origin's changes in.
func disagreement(t Task, repo string) string {
	b := t.Branch()
	here, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+b+"^{commit}")
	there, _ := git(repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+b+"^{commit}")
	if here == "" || there == "" || here == there {
		return ""
	}
	h, o := cut(here, 12), cut(there, 12)
	line := fmt.Sprintf("Your branch %s and origin's disagree: it's at %s here and at %s on origin, as last fetched.", b, h, o)
	shared, _ := git(repo, "merge-base", here, there)
	switch {
	case shared == there:
		return line + " Yours builds on origin's, so once it's ready, push it with `git push`."
	case shared != "" && holdsEach(repo, here, shared, there):
		return line + fmt.Sprintf(" Yours holds every change origin's does (a rebase not yet pushed, say), so once it's ready, push it over origin's with `crew force-push %s %s`.", t.ID(), there)
	}
	return line + fmt.Sprintf(" Origin's holds changes yours doesn't: compare its commits (`git log --oneline %s..%s`) with yours, bring those changes in before you push, and push nothing whose lease would drop them.", h, o)
}

// holdsEach says whether here already has, for each of origin's commits since
// shared, everything origin's tip changed from just before that commit. It
// replays that change onto here and checks that here's tree stays the same.
// Checking from each commit means a revert still counts, rather than being
// cancelled out by the change it undid. Checking up to the tip means a commit
// whose lines a later one rewrote isn't asked for. A merge's change starts
// from its first parent, so it includes the base's commits. Comparing trees,
// not patches, means a rebase onto changes next to the branch's lines still
// holds them. It says no when git can't tell.
func holdsEach(repo, here, shared, there string) bool {
	commits, err := git(repo, "rev-list", shared+".."+there)
	if err != nil {
		return false
	}
	mine := branchWork{since: here, tip: here}
	for _, c := range strings.Fields(commits) {
		if held, err := mine.unchangedSince(repo, branchWork{since: c + "^", tip: there}); err != nil || !held {
			return false
		}
	}
	return true
}

// restackPrompt opens a restack session's first message, before the note: the
// task and project, then the task file and the worktree. implementer.md lets a
// session whose prompt opens this way skip reading the whole task file first.
const restackPrompt = "You are restacking task %s in project %s: this session takes over as its worker, for the restack below and nothing else.\nTask file: %s\nWorktree (your working directory): %s\nDon't read the whole task file or review the branch first; read only what a step of your restack workflow needs."

// launchRestack is the launcher of a restack session: a worker on restackModel,
// at the user's own effort whatever the task's, that restackPrompt tells to run
// one restack and nothing else. Its fingerprint takes in that prompt, since it's
// part of what the session loads. That sets a restack session's fingerprint apart from a
// worker's, so followup can tell one and start a fresh worker after it, even on
// a task whose model is restackModel.
func (c *Crew) launchRestack(p *Project) (launcher, error) {
	l, err := c.launchWorker(p, restackModel, "")
	if err != nil {
		return l, err
	}
	l.fingerprint = claudecode.Fingerprint([]string{l.fingerprint, restackPrompt})
	return l, nil
}

// startRestack starts a fresh session on restackModel to run note, a rebase
// and any retarget that goes with it, and makes it the task's worker.
// Resuming the worker's own conversation would cost far more than the restack
// does, since it's long: a median of 491k weighted tokens, measured on
// workers' restacks in November 2026.
//
// It records what it sent as restack_sent (the commit to rebase onto) and
// retarget_sent (the PR's new base), leaving out an empty one. A retarget
// with nothing to rebase crew makes itself, and records it in retarget_sent
// too (retarget).
//
// The session gets the restack and nothing else. Review rounds and word of a
// pause wait for the next followup, which starts a fresh worker on the task's
// own model (launchRestack).
//
// start is the launcher it starts the session with. Call it with the lock
// held, once sendRebase has checked the rebase still holds and the worker is
// idle.
func (c *Crew) startRestack(p *Project, t Task, start launcher, note, onto, retargetTo string) error {
	wt := t.Worktree()
	// fresh: never resume the worker's conversation.
	l, err := c.relaunch(start, t.Doc, wt, note, fmt.Sprintf(restackPrompt, t.ID(), p.Name, t.Path, wt), true)
	if err != nil {
		return err
	}
	l.record(t.Doc)
	if onto != "" {
		t.Set("restack_sent", onto)
	}
	if retargetTo != "" {
		t.Set("retarget_sent", retargetTo)
	}
	if err := t.SetStatus(Working, "crew restack"); err != nil {
		warn("%s's restack is sent, but crew couldn't record that it's working: %v", t.ID(), err)
	}
	t.Touch()
	t.Log(fmt.Sprintf("restack: fresh worker %s on %s — %s", l.job, restackModel, note))
	c.commit("restack " + p.Name + "/" + t.ID())
	fmt.Printf("restack sent to %s → fresh worker %s on %s\n", t.ID(), l.job, restackModel)
	return nil
}

// stallAfter is how long a worker's transcript must have been quiet before its
// task counts as stalled. A session the user is talking to with crew attach ends
// its turn after every reply, and a nudge would end the attach, so a short quiet
// spell doesn't count.
const stallAfter = 8 * time.Minute

// stalledNote is what crew nudge tells a worker whose turn ended mid-task: a
// worker seen stalled had waited on a sub-agent, or just stopped after a step.
const stalledNote = "Your last turn ended while this task's status still says you're working on it. If you're waiting on an answer, ask it with crew ask and set the task's status to needs-input. If you started a sub-agent or a background command, check whether it has finished before you rely on its result. Then carry on from your last step."

// stalled reports whether a task's worker a (nil when claude agents doesn't list
// it) ended its turn by mistake. It did when:
//   - the task is working or addressing-feedback, with no open question, and
//     crew can read its questions: a worker waiting on an answer would have
//     asked one and set needs-input;
//   - a is listed and not stopped: a stopped worker was stopped on purpose, by
//     crew pause, say;
//   - a isn't mid-turn, whatever other state claude agents gives it;
//   - a isn't waiting on background work it started, however long that runs: a
//     command or subagent its transcript says still runs, which its status row
//     names for the user to judge, or a subagent crew can't tell has ended;
//   - its transcript has been quiet for stallAfter. A subagent's last notice is
//     written to it, so the quiet starts no sooner.
func stalled(t Task, a *Agent) bool {
	if !t.Status().WorkersTurn() || t.MayHaveOpenQuestions() {
		return false
	}
	if a == nil || a.State == "stopped" || a.busy() || a.Background.waiting() {
		return false
	}
	quiet, ok := a.quietFor()
	return ok && quiet >= stallAfter
}

// The Log lines crew nudge and crew settle write for people. crew decides
// from the records instead; only crew migrate parses the first four, once, to
// record the nudges a Log held from before (migrateNudges).
const (
	nudgedAt             = "nudged: turn ended mid-task at " // then the branch's head
	nudgeStalledAgain    = "nudge: stalled again at "        // then the branch's head, then nudgeForLead
	nudgeWorktreeMissing = "nudge: worktree missing"
	nudgeForLead         = "; for the lead"
	nudgeSettled         = "nudge question settled: " // then what settled it
)

// cmdNudge was crew nudge TASK. No command runs it any more, nor cmdSettle: both go
// with the rest of what runs a background worker. A driver calls a step again when its
// call returns too little, so a task it runs needs no nudge.
//
// It resumes the worker of a stalled task (see stalled) with stalledNote, and
// records the nudge with its branch's head commit (Nudged). When the task stalls
// again with no new commit and no change of status since (NudgedWithoutProgress),
// or its worktree isn't on this machine, it asks the lead a question instead. Exits
// 3 when the task isn't stalled, and fails when crew can't read its questions.
func cmdNudge(c *Crew, args []string) error {
	for _, tool := range []string{"git", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	if len(args) != 1 {
		return usage("crew nudge TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	if !t.Dispatched() {
		return fail("%s has no worker yet; dispatch it first", t.ID())
	}
	if err := refuseIfPaused(p); err != nil {
		return err
	}
	// Held until this command exits, so two nudges, or a nudge and a followup,
	// can't both act, and no cleanup removes the worktree meanwhile.
	held, err := c.worktreeLock(p, t)
	if err != nil {
		return err
	}
	defer held.Close()
	if err := c.lock(); err != nil {
		return err
	}
	head, err := c.nudgeDue(p, t)
	if err != nil || head == "" {
		return err
	}
	// A worktree here at another path, as another machine's layout would leave
	// it, is made again at this machine's path. That fetches and runs the
	// repo's hooks, so without the ledger lock, and crew decides again after.
	if !p.worktreeHere(t) {
		c.unlock()
		if _, err := c.ensureWorktree(p, t); err != nil {
			return err
		}
		if err := c.lock(); err != nil {
			return err
		}
		if head, err = c.nudgeDue(p, t); err != nil || head == "" {
			return err
		}
	}
	// The ledger lock is held from the last decision until this command exits,
	// through the resume (followup takes it again at no cost) and the record.
	if _, err := c.followupInWorktree(p, t, "crew nudge", followupWith{stalled: true}); err != nil {
		return err
	}
	// Recorded after the followup, so NudgedWithoutProgress finds it only once
	// the worker was resumed.
	if err := t.recordNudge(Nudged{Head: head, Resumed: true}); err != nil {
		return fail("resumed %s's worker, but couldn't record the nudge: %v", t.ID(), err)
	}
	t.Log(nudgedAt + head)
	c.commit("nudge " + p.Name + "/" + t.ID())
	return nil
}

// nudgeDue decides whether crew nudge resumes t's worker, from the task and its
// worker as they are now, and gives the branch's head when it does. When the
// worker hasn't stalled, it gives nothingToDo's error. When the worktree isn't
// on this machine, or the worker stalled again after a nudge, it asks the lead
// instead, and gives no head. Call it with the ledger lock held.
func (c *Crew) nudgeDue(p *Project, t Task) (head string, err error) {
	// A worker waiting on an answer hasn't stalled, so crew doesn't nudge one
	// whose questions it can't read.
	if _, err := t.OpenQuestions(); err != nil {
		return "", fail("can't tell whether %s waits on a question: %v", t.ID(), err)
	}
	// Read here, so a worker resumed since crew tick looked isn't nudged.
	as, err := c.listAgents()
	if err != nil {
		return "", fail("can't tell whether %s's worker stalled: %v", t.ID(), err)
	}
	worker := as.find(t.WorkerJob())
	if !stalled(t, worker) {
		return "", nothingToDo("%s hasn't stalled", t.ID())
	}
	// The nudge is recorded before its question, so crew settle never finds a
	// question without the nudge that asked it.
	ask := func(nudge Nudged, question, log string) error {
		if err := t.recordNudge(nudge); err != nil {
			return fail("%v", err)
		}
		if _, err := t.ask("crew nudge", Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: question}); err != nil {
			return fail("%v", err)
		}
		t.Log(log)
		t.Touch()
		c.commit("nudge " + p.Name + "/" + t.ID())
		fmt.Printf("%s: %s; recorded under Open questions\n", t.ID(), log)
		return nil
	}
	// Making the worktree again can take minutes of a repo's hooks, and isn't
	// a tick's to do: it's left to the lead.
	if wt := t.Worktree(); !isDir(wt) {
		return "", ask(Nudged{}, fmt.Sprintf("Its worker's turn ended mid-task, but its worktree, %s, isn't on this machine, so crew didn't nudge it. To have a fresh worker carry on here, run `crew followup %s --fresh --note \"Carry on from where your Log says you stopped.\"`: it makes the worktree again.", wt, c.taskArg(t)),
			nudgeWorktreeMissing+nudgeForLead)
	}
	sha, err := git(p.Repo(), "rev-parse", "--verify", "--quiet", "refs/heads/"+t.Branch()+"^{commit}")
	if err != nil {
		return "", fail("%s's branch %s isn't in %s", t.ID(), t.Branch(), p.Repo())
	}
	head = shortSHA(sha)
	again, err := t.NudgedWithoutProgress(head)
	if err != nil {
		return "", fail("can't tell whether %s's worker stalled again: %v", t.ID(), err)
	}
	if again {
		return "", ask(Nudged{Head: head}, fmt.Sprintf("Its worker's turn ended mid-task again after a nudge, with no new commit (the branch is still at %s) and no change of status. Its last turn is in its transcript, %s. Answer it with `crew followup %s --note \"…\"`, or look into it yourself.", head, transcript(worker.SessionID), c.taskArg(t)),
			nudgeStalledAgain+head+nudgeForLead)
	}
	return head, nil
}

// cmdSettle was crew settle TASK (see cmdNudge): when the worker of a task with an
// open nudge question has moved on since crew nudge asked it (see
// Task.WorkerMovedOn), settles the question, saying what settled it. A task that
// waits on no other question goes back to the status it had before needs-input.
// Exits 3 when there's nothing to settle.
func cmdSettle(c *Crew, args []string) error {
	if err := c.tools.need("git"); err != nil {
		return err
	}
	if len(args) != 1 {
		return usage("crew settle TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	switch open, err := t.OpenQuestions(); {
	case err != nil:
		return fail("can't settle a nudge question on %s: %v", t.ID(), err)
	case len(ofKind(open, QuestionNudge)) == 0:
		return nothingToDo("%s has no open nudge question", t.ID())
	}
	// A branch that isn't in the repo has no new commit; the worker may still
	// have moved on by its status.
	head := ""
	if sha, err := git(p.Repo(), "rev-parse", "--verify", "--quiet", "refs/heads/"+t.Branch()+"^{commit}"); err == nil {
		head = shortSHA(sha)
	}
	by, err := t.WorkerMovedOn(head)
	if err != nil {
		return fail("can't tell whether %s's worker moved on: %v", t.ID(), err)
	}
	if by == "" {
		return nothingToDo("%s's worker hasn't moved on since its nudge question", t.ID())
	}
	if err := t.SettleNudgeQuestions(by); err != nil {
		return err
	}
	// The question was all the task waited on, so it goes back to the status it
	// had before: its worker's turn, or pr-open when tick marked a handed-over
	// task needs-input.
	if t.Status() == NeedsInput && !t.MayHaveOpenQuestions() {
		before, err := statusBeforeNeedsInput(t)
		if err == nil {
			err = t.SetStatus(before, "crew settle")
		}
		if err != nil {
			return err
		}
	}
	t.Log(nudgeSettled + by)
	t.Touch()
	c.commit("settle " + p.Name + "/" + t.ID())
	fmt.Printf("%s: nudge question settled: %s\n", t.ID(), by)
	return nil
}
