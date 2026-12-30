package main

// crew followup sends a task's worker a note, through its driver. The rest of this file
// resumes a worker's background session, which only tests still do.

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

func init() {
	addCommand("followup", cmdFollowup)
	addHelp(helpEntry{
		section: helpTasks,
		order:   110,
		usage:   followupUsage,
		text: `Send the task's worker a note: into the call it
runs, or else with its next one. --now stops its
call and starts it again with the note, and has a
stopped task go on`,
	})
}

const followupUsage = "crew followup TASK [--now] --note TEXT"

// crew followup TASK [--now] --note TEXT: has the task's driver tell the worker a
// note (steer).
func cmdFollowup(c *Crew, args []string) error {
	var note string
	var now, fresh bool
	words, err := parseArgs(args, map[string]*string{"--note": &note}, map[string]*bool{"--now": &now, "--fresh": &fresh}, followupUsage)
	switch {
	case err != nil:
		return err
	case fresh:
		return fail("crew chooses when a worker starts a fresh session, so crew followup has no --fresh; usage: %s", followupUsage)
	case len(words) != 1:
		return usage(followupUsage)
	case strings.TrimSpace(note) == "":
		return fail("crew followup only sends a note: crew tick sends a task's review rounds; usage: %s", followupUsage)
	}
	do := doNote
	if now {
		do = doNow
	}
	return c.steerFrom(words[0], order{Do: do, Note: note})
}

// followupWith is what a followup's caller adds to what the task itself holds
// (review rounds not yet sent, word of a pause). This and the rest of this file's
// resume of a --bg worker aren't crew followup's: only tests reach them, until they go
// with the old worker path.
type followupWith struct {
	fresh   bool   // start a fresh worker rather than resume the last one (only tests)
	stalled bool   // tell the worker its turn ended mid-task (crew nudge)
	note    string // a note from the lead (only tests)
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
	// A bad mcp.json would stop the launch; stop here instead, before anything changes.
	if _, err := c.projectMCPServers(p.Name, p.Settings); err != nil {
		return followupSent{}, err
	}
	sessions := c.listSessions()
	noted := with.note != ""
	if err := c.followupRefusal(p, t, sessions, noted); err != nil {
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
	// The branch here and origin's can differ: after a suggestion applied on
	// GitHub, say.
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
	if err := c.followupRefusal(p, t, sessions, noted); err != nil {
		return followupSent{}, err
	}
	next, err := followupStatus(t, noted)
	if err != nil {
		return followupSent{}, err
	}
	// Why crew starts a fresh worker where the caller didn't ask for one: resuming
	// would cost more. A fresh start the caller asked for, or one a changed model,
	// effort or settings needs, keeps the label relaunch gives it.
	why := ""
	if !with.fresh && start.changedSince(t.Doc) == "" {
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
//   - claude agents listed the sessions, and t's isn't busy;
//   - this machine runs the crew.
//
// followup asks it before it sends and again under the ledger lock, and
// noteRefusal for a caller that asks first.
func (c *Crew) followupRefusal(p *Project, t Task, sessions *sessionList, noted bool) error {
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
	if sessions.err != nil {
		return fail("not sending %s's worker anything, since crew can't tell whether it's busy: %v", t.ID(), sessions.err)
	}
	if as, job := sessions.agents, t.WorkerJob(); as.jobBusy(job) {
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
	return c.followupRefusal(p, t, c.listSessions(), true)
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

// pickUpPrompt opens a fresh worker's first message, before its input: the
// task and project, the task file and the worktree, and where to start. One
// sent review rounds starts from them and the brief's bounds; any other reads
// the whole task file and the branch first. Either is led to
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

// The Log lines crew nudge writes for people. crew decides from the records
// instead; only crew migrate parses these, once, to record the nudges a Log held
// from before (migrateNudges).
const (
	nudgedAt             = "nudged: turn ended mid-task at " // then the branch's head
	nudgeStalledAgain    = "nudge: stalled again at "        // then the branch's head, then nudgeForLead
	nudgeWorktreeMissing = "nudge: worktree missing"
	nudgeForLead         = "; for the lead"
)

// cmdNudge was crew nudge TASK. No command runs it any more: a driver calls a step
// again when its call returns too little, so a task it runs needs no nudge. Only tests
// reach it, until it's deleted along with its stall check.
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
