package main

// The driver takes a task through the steps of the worker's machine (package
// worker), one after another, until the task waits on someone. It makes every
// move: a step's call only returns what the move is decided from. crew drive runs
// it, and crew tick starts that for each task with something to do (driver_due.go).

import (
	"cmp"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A driver runs one task. It holds the task's driver lock throughout, and the
// ledger lock only while it writes (write).
type driver struct {
	*Crew
	task   Task
	agent  agent.Agent
	prompt prompter
	reads  reviewRange // what a reviewer's call is asked to read, set by claudeReport
	// inbox holds what commands ask of the driver as it runs (steer). A command
	// that carries out its own order has none.
	inbox *inbox
	// forCommand is set when a command carries out its own order. The command's reply
	// says what was done, so printf prints nothing.
	forCommand bool
	// by is the command a person ran that does this driver's work itself, for its records
	// to name. It's "" for a driver, whose records name byCrewDrive.
	by string
	// onStop, unless it's nil, ends what runs beside the task's calls as soon as an order
	// ends what runs (heedOrders): a review's Codex (runReviewers), or the judging of
	// evidence (judgeDue).
	onStop func()
	// workersCall is the call of the worker's that runs now, or nil while none does or
	// a side call runs. run and awaitCall each set it in their own copy of the driver,
	// so it's gone once they return.
	workersCall *workersCall
	// running is the call this driver runs now, the worker's or a side call, or nil while
	// it runs none, as while it waits for a call that another driver left: that one's
	// input closed with its driver, so nothing can be sent into it. run sets it in its own
	// copy, as it does workersCall.
	running *runningCall
	// quittingLeftCall says that crew stops running on this host, so the driver ends the
	// call it picks up. Only endLeftCall sets it, in its own copy: a driver that runs hears
	// of an order to quit from its inbox (toldToQuit).
	quittingLeftCall bool
	// waitsOn is what the task waits on, or "" when crew doesn't know. drive sets it
	// once no step can be run, and a stop once it has picked up a call. Only a stop
	// that's refused reads it, for its reply (notHeld).
	waitsOn string
}

// printf says what the driver does as it goes, which crew keeps in drive.log.
func (d driver) printf(format string, a ...any) {
	if !d.forCommand {
		d.Crew.printf(format, a...)
	}
}

// A prompter gives what a step's call is asked to do: stepPrompt, outside
// tests, but for a reviewer's call, which claudeReport gives its own.
type prompter func(*Project, Task, worker.Caller) (string, error)

// byCrewDrive is who a driver's records say wrote them.
const byCrewDrive = "crew drive"

// drive runs t's steps until t waits on someone, has ended, or has to wait: for
// origin or GitHub, for a pause to end, for a usage limit to lift, or for a
// restack of t that opened just before a call to be settled. It first picks up a
// call that a driver before it left. Once the user has merged or abandoned t, it
// makes t's last move, and no call. An abandon the user takes back before that
// move has it carry on with t's step. A call that's refused, fails or dies runs
// again, up to maxTries. One that couldn't resume its session runs again too,
// and doesn't count. The driver fails before it does anything when it can't close
// the session t worked in before it had steps (closeOldSession). It also fails when
// it can't end what a call started, when it can't tell whether a usage limit holds
// the project, and when it can't record what it did. A wait is no failure: it goes
// in drive.log, and the next driver tries again. A worktree it can't make here is
// such a wait. Whatever holds the task, a stop included, the driver still brings its
// commits to origin.
//
// While it runs, it carries out what commands ask of it (steer), between calls. A
// stop doesn't wait for that: it ends the call that runs (heedOrders). The driver exits
// only once it has answered them all.
func (c *Crew) drive(t Task, a agent.Agent, prompt prompter) error {
	held, err := flock(c.driverLockPath(t), driverStartWait, c.tools.sleep)
	if errors.Is(err, errLocked) {
		return notYet("another driver is running %s already", t.ID())
	}
	if err != nil {
		return err
	}
	defer held.Close()
	d := driver{Crew: c, task: t, agent: a, prompt: prompt}
	// Before anything that works in the worktree or moves the branch, taking orders
	// included. A command sent meanwhile is told that the driver doesn't answer.
	if err := d.closeOldSession(); err != nil {
		return err
	}
	if d.inbox, err = d.listen(); err != nil {
		return fail("%s's driver can't listen for commands: %v", t.ID(), err)
	}
	d.writeRounds() // any that the driver before it couldn't
	// Before the first step, so its work starts from what origin has; and on
	// every way out, so no finished step's work stays only on this machine.
	d.syncWithOrigin()
	for {
		d.waitsOn, err = d.takeSteps()
		// Orders come before the push, which a command needn't wait for, and again when one
		// came during it. One that's refused has nothing run again.
		for !d.carryOutOrders() {
			d.syncWithOrigin()
			if d.inbox.closeIfEmpty() {
				return err
			}
		}
		// An order may change what's to be done, so what failed before it is noted, and
		// the next pass finds out whether it still does.
		d.noteWait("a command had the driver go on after an error", err)
	}
}

// takeSteps runs the task's steps until none can be run, for now or for good, as
// drive says. waitsOn is what the task then waits on, when it's a wait that
// stopped the driver. It runs no more of them once a command told the driver to quit.
func (d driver) takeSteps() (waitsOn string, err error) {
	for {
		if d.inbox.toldToQuit() {
			return "", nil
		}
		p, err := d.current()
		if err != nil {
			return "", err
		}
		rests, err := d.advance(p)
		if err != nil {
			// When the user ended the task during this step, even if they've taken that
			// back, whatever failed may no longer be what's to be done. The next pass does
			// what is, and drive returns any error from that.
			if since := d.endChanged(p); since != "" {
				d.noteWait(p.step.Name()+" "+since, err)
				continue
			}
		}
		d.keepStepTry(err)
		if w, waits := onlyWaits(err); waits {
			d.noteWait(p.step.Name()+" waits on "+w.on, err)
			return w.on, nil
		}
		if err != nil || rests {
			return "", err
		}
		d.pushNewWork()
	}
}

// closeOldSession closes the background session that a task worked in before crew
// migrate put it on a step. It refuses while that's in the middle of a turn, since the
// two would work beside each other.
//
// crew pause and crew upgrade don't look for such a session. The upgrade that put the
// task on a step ended the session's turn first, and crew has sent it nothing since.
//
// crew stopped starting these sessions in v0.39.0. Once no task that still has a
// worktree has a worker_session, remove this, and the worker_session checks in
// cmdDispatch and cleanUp.
func (d driver) closeOldSession() error {
	records, err := d.task.Records()
	if err != nil {
		return fail("%v", err)
	}
	if !migratedOntoStep(records) {
		return nil
	}
	return d.closeRecorded(d.task.Get("worker_session"), false)
}

// advance does what the task's place calls for next (nextWork). rests is whether that's
// nothing. It fails with a wait when something holds that back (whatHolds). A worktree
// that's missing here comes before it, but for an open call: picking that up is what finds
// out where it ran.
func (d driver) advance(at taskPlace) (rests bool, err error) {
	if at.open == nil {
		if made, err := d.makeLackingWorktree(at); err != nil || made {
			return false, err
		}
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return false, err
	}
	// The head is read before the move is chosen, as in leave: a commit made after this is
	// new to the next step.
	head, _ := branchHead(d.task)
	next, err := d.nextWork(p, d.branches(p.Name), at)
	if err != nil {
		return false, err
	}
	if held := d.whatHolds(p, at, next); held != nil {
		return false, heldBack{held}
	}
	d.noteWait("the move to the task's base waits", next.baseWait)
	switch next.kind {
	case pickUpCall:
		if err := d.pickUp(at); err != nil {
			return false, err
		}
		d.syncWithOrigin() // drive's first sync left the branch alone, with the call open
		return false, nil
	case endTask:
		// A reviewer's or an observer's call cut short leaves its copy for the next
		// call to replace, and none comes now.
		if err := d.dropReviewCopies(); err != nil {
			return false, err
		}
		return false, d.lastMove(at)
	case settleRestack:
		return false, d.lockAndSettleRestack()
	case recordBase:
		return false, d.recordItsBase(p)
	case moveToBase, makeMove:
		return false, d.makeOwnMove(head, at, next)
	case workStep:
		return false, d.workOn(at)
	}
	d.printf("%s is at %s, where crew has nothing to run\n", d.task.ID(), at.step.Name())
	return true, nil
}

// makeOwnMove makes next's move, and what goes with it. head is where the task's branch
// was before the move was chosen, or empty when there was no worktree here to read it in.
func (d driver) makeOwnMove(head string, at taskPlace, next driverWork) error {
	// A task that rested until now may have no worktree here yet.
	if err := d.needWorktree(); err != nil {
		return err
	}
	// The choice to split has crew ask the lead to open the pieces.
	if s, waits := at.step.(worker.SizeQuestion); waits {
		return d.takeChoice(at.records, s, *next.move)
	}
	if head == "" {
		var err error
		if head, err = branchHead(d.task); err != nil {
			return d.moveNotRecorded(at.step, err)
		}
	}
	// The lead's notes get their round with this move.
	if _, answers := next.move.to.(worker.Answering); at.withUser() && answers {
		return d.answerCommentsAndNotes(head, at.step, *next.move)
	}
	return d.ownMoveAt(head, at.step, *next.move, next.why, nil)
}

// workOn does the work of the step the task is at: crew's own, or its call. It takes a
// kept return first, and carries out what commands have asked.
func (d driver) workOn(p taskPlace) error {
	if s, judges := p.step.(worker.JudgingResolution); judges && !p.returnWaits() {
		if moved, err := d.reviewWhatCantBeJudged(p, s); err != nil || moved {
			return err
		}
	}
	// Before the base check, which may ask a question of its own: the task would
	// wait on that one, and the lead wouldn't hear of the refusals.
	if caller, calls := p.step.(worker.Caller); calls {
		if asked, err := d.askAboutRefusedHandOver(p, caller); err != nil || asked {
			return err
		}
	}
	if s, fixes := p.step.(worker.FixingEvidence); fixes {
		if asked, err := d.askAboutFailedChecks(p.records, s); err != nil || asked {
			return err
		}
	}
	if s, checks := p.step.(worker.BaseChecked); checks {
		if leftStep, err := d.checkBase(p, s); err != nil || leftStep {
			return err
		}
	}
	switch s := p.step.(type) {
	case worker.HandingOver:
		return d.handOver(s)
	case worker.Restacking:
		return d.restackStep(s)
	case worker.Retargeting:
		return d.retargetStep(s)
	case worker.MergingBase:
		return d.mergeBase(s)
	case worker.Settling:
		// What the steps before did, a rebase say, goes to origin now: once the call has
		// moved the branch, crew can't always tell whether it may replace origin's.
		d.syncWithOrigin()
	}
	step, read, err := d.callOf(p.step)
	if err != nil {
		return err
	}
	if p.returnWaits() {
		if asked, err := d.askAboutLostResolution(p, step); err != nil || asked {
			return err
		}
		return d.retake(step, *p.kept, read)
	}
	if err := d.offBranchSinceRelease(p); err != nil {
		return err
	}
	// Last, so a stop holds the task at the call it was about to make.
	if d.inbox.hasOrders() {
		d.carryOutOrders()
		return nil // even a refused one may have found the task elsewhere
	}
	switch s := p.step.(type) {
	case worker.Reviewing:
		return d.review(p, s)
	case worker.GatheringEvidence:
		if done, err := d.beforeGathering(p, s); err != nil || done {
			return err
		}
	}
	return d.call(p, step, read)
}

// callOf is step as one that makes a call, and how crew reads what it returns.
func (d driver) callOf(step worker.Step) (worker.Caller, reading, error) {
	caller, calls := step.(worker.Caller)
	read := readingOf(step)
	if !calls || read == nil {
		return nil, nil, fail("crew can't run %s's step %s yet", d.task.ID(), step.Name())
	}
	return caller, read, nil
}

// driverLock takes t's driver lock, without waiting: one driver runs a task at
// a time. It fails with errLocked while another holds it. Close the file to let
// it go.
func (c *Crew) driverLock(t Task) (*os.File, error) {
	return flock(c.driverLockPath(t), 0, time.Sleep)
}

func (c *Crew) driverLockPath(t Task) string {
	return c.path(".crew-drive-" + t.Project() + "-" + t.ID() + ".lock")
}

// driverStartWait is how long a driver that starts waits for its lock. A command
// that asks whether a driver runs, as crew status does every few seconds, holds the
// lock for a moment, which mustn't make a driver exit.
const driverStartWait = time.Second

// A taskPlace is where the task's records say it is.
type taskPlace struct {
	records []Record // all the task's
	step    worker.Step
	// entry is the stepped record that put the task at step. While the user has
	// the task stopped, it's the one that put it at the step they stopped it in.
	entry Record
	// open is the task's last call while it has no end on record. The driver
	// that made it is gone: this one holds the lock. Something the call started
	// may still run, and no other call can start beside it.
	open *Record
	// kept is the end of the step's call when it returned but its move wasn't
	// made, since its work waited, or the review it's part of isn't done.
	kept *CallEnded
	// over is how the user ended the task, or nil while they haven't.
	over *taskEnd
}

// returnWaits says whether crew still has to do the work of what the step's call
// returned. A reviewer's return that's kept makes no move, so review goes on from
// it.
func (p taskPlace) returnWaits() bool {
	_, reviews := p.step.(worker.Reviewing)
	return p.kept != nil && !reviews
}

// withUser says whether the task is handed over, and waits on the user.
func (p taskPlace) withUser() bool {
	_, withUser := p.step.(worker.WithUser)
	return withUser
}

// current is the task's place now. It refuses a task in a step crew can't load.
func (d driver) current() (taskPlace, error) {
	records, err := d.task.Records()
	if err != nil {
		return taskPlace{}, fail("%v", err)
	}
	_, step, err := stepIn(records)
	switch {
	case err != nil:
		return taskPlace{}, fail("%s goes no further: %v", d.task.ID(), err)
	case step == nil:
		return taskPlace{}, fail("%s is in no step", d.task.ID())
	}
	entry, _ := lastDriverRecord(records, isEntry)
	p := taskPlace{records: records, step: step, entry: entry, over: endOfTask(records)}
	last, end := lastCall(records)
	if last != nil && end == nil {
		p.open = last
	}
	// A call that returned and made its move recorded its end in the move's
	// commit, so a returned end with no move after it was kept: its step's
	// work waited (take), or it's a reviewer's report (finishReviewer). The PR is
	// still to open from one whose work needed an answer first (needsAnswer).
	if end != nil && last.Called().Step == entryBeforeOpeningQuestions(records, entry).ID && end.Outcome == callReturned {
		p.kept = end
	}
	return p, nil
}

// lastCall is the task's last call, and how it ended. end is nil while it has no end
// on record, and both are when the task has had no call.
func lastCall(records []Record) (call *Record, end *CallEnded) {
	last, called := lastDriverRecord(records, func(r Record) bool { return r.Called() != nil })
	if !called {
		return nil, nil
	}
	if ended, ok := endOf(records, last.ID); ok {
		end = ended.CallEnded()
	}
	return &last, end
}

// entryBeforeOpeningQuestions is the entry whose call wrote the text of the PR to
// open, given the entry the task is at now. The answer to a question about opening
// the PR enters the step again, with a new entry and no new call: this goes back
// over those. It's the entry at itself when there are none.
func entryBeforeOpeningQuestions(records []Record, at Record) Record {
	for at.Stepped() != nil && at.Stepped().Move == moveAnswered {
		asked, _ := stepBefore(records, at)
		if asked.Stepped() == nil {
			break
		}
		if q, waits := questionOf(records, asked); !waits || q.Question().Kind != QuestionOpening {
			break
		}
		at, _ = stepBefore(records, asked)
	}
	return at
}

// crewsMove is the move crew makes itself out of the step place is at, with no
// call and no work of the step's own, or nil when it has none to make. A move to
// the task's base is baseMove's. It only reads.
func (d driver) crewsMove(place taskPlace) (*stepMove, error) {
	if s, ok := place.step.(worker.Raisable); ok && d.owesSkippedPasses(place.records) {
		return &stepMove{moveRiskRaised, s.RiskRaised()}, nil
	}
	switch s := place.step.(type) {
	case worker.Exhaling:
		if d.task.PrePRReviewOff() {
			return &stepMove{moveSkipped, s.Skipped()}, nil
		}
	case worker.Observing:
		if d.task.PrePRReviewOff() {
			return &stepMove{moveSkipped, s.Skipped()}, nil
		}
	case worker.SecurityReviewing:
		if !s.ReviewOwed && d.committedAtStep(place.records) {
			return &stepMove{moveCommitted, s.Committed()}, nil
		}
		// Findings still open are dealt with before anything is reviewed again.
		// They're on record already, so the result here only picks the move.
		if open, ok := openSecurityFindings(place.records); ok {
			return &stepMove{"Found", s.Found(worker.SecurityReviewed{Findings: open.SecurityFindings().Findings})}, nil
		}
		// A review on record is the task's, even one somebody ran while this step
		// waited on a question: another would only take its place.
		if _, reviewed := securityReviewRecord(place.records); reviewed || d.task.Risk() != RiskHigh {
			return &stepMove{moveSkipped, s.Skipped()}, nil
		}
	case worker.GatheringEvidence:
		// First, so a review owed for a commit made here is owed after the
		// security review too.
		if !s.ReviewOwed && d.committedAtStep(place.records) {
			return &stepMove{moveCommitted, s.Committed()}, nil
		}
		if d.owesSecurity(place.records) {
			return &stepMove{moveSecurityOwed, s.SecurityOwed()}, nil
		}
	case worker.OpeningPR:
		// The text its call returned is about the work as it was then.
		if place.kept != nil && d.workChangedSince(place.kept.Head) {
			return &stepMove{moveWorkChanged, s.WorkChanged()}, nil
		}
		if d.owesSecurity(place.records) {
			return &stepMove{moveSecurityOwed, s.SecurityOwed()}, nil
		}
		p, err := d.ledgerProject(d.task.Project())
		if err != nil {
			return nil, err
		}
		fit, err := evidenceFitNow(p, d.task, place.records)
		if err != nil {
			return nil, err
		}
		if fit.tooLong() {
			return &stepMove{moveEvidenceTooLong, s.EvidenceTooLong()}, nil
		}
	case worker.CheckingSize:
		next, err := d.checkSize(s)
		return &next, err
	case worker.SizeQuestion:
		return choiceMove(place.records, s), nil
	case worker.Blocked:
		return d.answered(s.Question, func(answer string) worker.Step { return s.Answered(answer) })
	case worker.BaseQuestion:
		return d.answered(s.Question, func(string) worker.Step { return s.Answered() })
	case worker.WithUser:
		// A conflict first, so the later rounds' work starts from the merge. A stacked
		// task's waits for its restack: its parent is never merged in.
		if len(pendingRounds(place.records, worker.MergingBase{})) > 0 {
			if _, stacked := d.branches(d.task.Project()).parentOf(d.task); !stacked {
				return &stepMove{"Conflict", s.Conflict()}, nil
			}
		}
		// Red CI before comments, so they're answered on a branch that's green.
		if len(pendingRounds(place.records, worker.FixingCI{})) > 0 {
			return &stepMove{"CIRed", s.CIRed()}, nil
		}
		if len(pendingRounds(place.records, worker.Answering{})) > 0 || len(waitingNotes(place.records)) > 0 {
			return &stepMove{"Comments", s.Comments()}, nil
		}
		// The reviews the user asked for come last, to read what the other rounds changed.
		if len(pendingRounds(place.records, worker.Reviewing{})) > 0 {
			return &stepMove{moveReviewAsked, s.ReviewAsked()}, nil
		}
	}
	return nil, nil
}

// ownMove records next, the move crew made itself out of step, which makes no
// call, in a commit of its own. A driver stopped before that commit has moved
// nothing, so the next one makes the move again from git and the records. why
// goes on record as Stepped.Why, and may be "". also is what else the move puts
// on record. The move is made at the branch's head as it is now, after the step's
// own work: when next was picked by what the branch holds, use ownMoveAt.
func (d driver) ownMove(step worker.Step, next stepMove, why string, also ...Payload) error {
	head, err := branchHead(d.task)
	if err != nil {
		return d.moveNotRecorded(step, err)
	}
	return d.ownMoveAt(head, step, next, why, adding(also))
}

// adding has a write add each of payloads, for a move to put them on record with it.
func adding(payloads []Payload) func(add func(Payload) Record) error {
	return func(add func(Payload) Record) error {
		for _, p := range payloads {
			add(p)
		}
		return nil
	}
}

// ownMoveAt is ownMove at head, which the caller read before it picked next, with
// what alongside adds, if it isn't nil, in the same commit before the move.
func (d driver) ownMoveAt(head string, step worker.Step, next stepMove, why string, alongside func(add func(Payload) Record) error) error {
	if err := d.writeMove(head, step, next, why, alongside); err != nil {
		return d.moveNotRecorded(step, err)
	}
	return nil
}

// moveNotRecorded is the failure of a move of crew's own out of step.
func (d driver) moveNotRecorded(step worker.Step, err error) error {
	return fail("%s goes no further: crew couldn't record its move from %s: %v", d.task.ID(), step.Name(), err)
}

// writeMove is ownMoveAt for a caller that says itself what a move crew couldn't
// record leads to.
func (d driver) writeMove(head string, step worker.Step, next stepMove, why string, alongside func(add func(Payload) Record) error) error {
	err := d.write("from "+step.Name(), func(add func(Payload) Record) error {
		// stepped can't read these from the file yet, and the move may name a round
		// among them.
		var added []Record
		if alongside != nil {
			err := alongside(func(p Payload) Record {
				r := add(p)
				added = append(added, r)
				return r
			})
			if err != nil {
				return err
			}
		}
		stepped, err := d.stepped(head, step, next, added...)
		if err != nil {
			return err
		}
		stepped.Why = why
		add(stepped)
		return nil
	})
	if err != nil {
		return err
	}
	d.printf("%s: %s, now %s\n", d.task.ID(), next.name, next.to.Name())
	return nil
}

// write records what change adds to the task, and commits it, under the
// ledger lock (record).
func (d driver) write(msg string, change func(add func(Payload) Record) error) error {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return err
	}
	return d.record(msg, change)
}

// writeEnd is write for the end of what a driver ran, with no move beside it. A driver may
// record that once another host has the lease, since a stand-down ends calls after that:
// that host's own records of the task stay true, as the task moves nowhere.
func (d driver) writeEnd(msg string, change func(add func(Payload) Record) error) error {
	defer d.unlock()
	if err := d.takeLock(); err != nil {
		return err
	}
	return d.record(msg, change)
}

// record records what change adds to the task, and commits it. Call it with
// the ledger lock held. When it can't, it puts the records back as they were,
// so nothing of them is left to land with another command's commit. Records it
// can't put back stand, since all of crew reads them: record warns, and gives no
// error. It writes nothing else itself. change may set a front-matter key that
// code outside the driver reads (setKey). Lines for people come after the commit
// (list), and so does what leads hear of it (newsOf).
func (d driver) record(msg string, change func(add func(Payload) Record) error) error {
	records, err := d.task.Records()
	if err != nil {
		return err
	}
	var added []Record
	err = change(func(p Payload) Record {
		r := newRecord(cmp.Or(d.by, byCrewDrive), append(records, added...))
		r.Payload = p
		added = append(added, r)
		return r
	})
	if err != nil {
		return err
	}
	recordID, news := newsOf(d.task, records, added)
	if news == "" {
		return d.commitRecords(msg, added)
	}
	d.oweNews(d.task, recordID, news)
	err = d.commitRecords(msg, added)
	d.tellOwedNews(recordID)
	return err
}

// commitRecords adds the records to the task and commits them, or puts the
// records back as they were.
func (d driver) commitRecords(msg string, added []Record) error {
	path := d.task.RecordsPath()
	before, err := os.ReadFile(path)
	none := errors.Is(err, fs.ErrNotExist) // a draft dispatched with --force may have no records
	if err != nil && !none {
		return err
	}
	restore := func() error {
		if none {
			return os.Remove(path)
		}
		return replaceFile(path, before)
	}
	if err := d.task.AddRecords(added...); err != nil {
		return err // AddRecords leaves the file as it was
	}
	if err := d.commitWrite(msg); err != nil {
		if putBack := restore(); putBack != nil {
			d.warn("%s's records %q stand, and land with the ledger's next commit: crew couldn't commit them (%v), nor put %s back as it was (%v)",
				d.task.ID(), msg, err, path, putBack)
			return nil
		}
		return err
	}
	return nil
}

// commitWrite commits the ledger for one of the driver's writes, which holds
// the ledger lock.
func (d driver) commitWrite(msg string) error {
	msg = "drive " + d.task.ID() + ": " + msg
	head := d.head()
	err := d.commitLedger(msg)
	if err != nil && d.head() != head {
		// git made the commit, then failed: a post-commit hook ran too long, say.
		d.warn("git failed after it committed %q: %v", msg, err)
		return nil
	}
	return err
}

// head is the commit the home's HEAD names, or "" before the first. crew's
// commands commit there only under the ledger lock, which the driver holds
// while it commits, so a HEAD that moved during its commit is that commit.
func (d driver) head() string {
	head, _ := git(d.Home, "rev-parse", "-q", "--verify", "HEAD")
	return head
}
