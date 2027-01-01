package main

// Format 13 of the ledger: the worker state machine (package worker) runs every
// task. crew migrate puts each task in flight, and each done spike whose report
// still waits on its reader, on the step its work was at, and drops the
// front-matter keys that only the sessions before the machine used.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// moveMigrated is crew migrate's move, which enters the machine as a dispatch
// does.
const moveMigrated = "migrate"

// retiredKeys are the task keys nothing reads once the machine runs every task.
// A goal's file keeps its own interrupted.
var retiredKeys = []string{"worker_job", "restack_sent", "retarget_sent", "last_round_sent", "interrupted"}

// taskMigration is what migrateTaskSteps found or did for a task.
type taskMigration struct {
	onStep       bool // crew migrate put the task on a step, in this run or an earlier one
	byEarlierRun bool // it was an earlier run
	// noteMayBeLost: the task was at work after its hand-over, and may have been on a
	// lead's note. The driver takes up a restack or a round again from its records, but
	// no record holds a note's text.
	noteMayBeLost bool
}

// migrateProjectSteps migrates each task of project p, and says what the user has
// to know of it: how many tasks are on a step now, and which may have lost a note.
//
// A run cut short may not have said it. So the next says it all, with word of the
// one before.
func (c *Crew) migrateProjectSteps(p string) error {
	onStep, again := 0, false
	var mayHaveLostNote []string
	for _, t := range c.tasks(p) {
		did, err := c.migrateTaskSteps(t)
		if err != nil {
			return fail("%s: %v", t.ID(), err)
		}
		if did.onStep {
			onStep++
		}
		again = again || did.onStep && did.byEarlierRun
		if did.noteMayBeLost {
			mayHaveLostNote = append(mayHaveLostNote, c.taskArg(t))
		}
	}
	fmt.Printf("%s: put %d task(s) on the step their work was at\n", p, onStep)
	if again {
		fmt.Printf("%s: an earlier crew migrate was stopped partway, so it may have told you of some of these already\n", p)
	}
	if len(mayHaveLostNote) > 0 {
		fmt.Printf("%s: at work after their hand-over, and perhaps on a note from their lead: %s. crew goes on with a restack or a review round by itself, but doesn't send a note again. A note crew followup sent is in the task's Log (crew show <task>), but one sent with SendMessage or typed in its session isn't. Send any that came since its hand-over again: crew followup <task> --note \"…\"\n",
			p, strings.Join(mayHaveLostNote, ", "))
	}
	return nil
}

// migrateTaskSteps records the steps that bring the task to where its work was
// (stepsFor), when it has no step yet, and drops its retiredKeys.
//
// The steps are worked out from some of those keys, so they're recorded first,
// all in one write. A run cut short has recorded all of a task's steps or none:
// the next one leaves a task that has steps where it is, and drops its keys.
func (c *Crew) migrateTaskSteps(t Task) (taskMigration, error) {
	records, err := t.readRecords()
	if err != nil {
		return taskMigration{}, err
	}
	did := taskMigration{byEarlierRun: isDriven(records)}
	if !did.byEarlierRun {
		steps, err := c.stepsFor(t, records)
		if err != nil {
			return taskMigration{}, err
		}
		if len(steps) > 0 {
			if err := t.AddRecords(steps...); err != nil {
				return taskMigration{}, err
			}
		}
		records = append(records, steps...)
	}
	did.onStep = migratedOntoStep(records)
	did.noteMayBeLost = did.onStep && noteMayBeCutShort(t, records)
	if err := c.recordOldSession(t); err != nil {
		return taskMigration{}, err
	}
	return did, t.Drop(retiredKeys...)
}

// recordOldSession records the session that the task's worker_job runs, when the file
// has none or another: that job was slow to report it at its launch. Once the job is
// dropped, the session is all that the driver and crew cleanup find the old worker by.
// A job's ID is the start of its session's, so most tasks need no listing. A running
// job that hasn't reported that session yet, or only a passing one (waitForLaunch), is
// refused, and keeps its place in the file.
func (c *Crew) recordOldSession(t Task) error {
	job, session := t.Get("worker_job"), t.Get("worker_session")
	if job == "" || strings.HasPrefix(session, job) {
		return nil
	}
	as, err := c.listAgents()
	if err != nil {
		return fail("crew can't tell which session job %s runs: %v", job, err)
	}
	switch a := as.find(job); {
	case a == nil:
		return nil
	case strings.HasPrefix(a.SessionID, job):
		return t.Set("worker_session", a.SessionID)
	case a.open():
		return fail("job %s is running but hasn't reported its session, which crew needs to find it by later. Stop it in claude agents, or wait until it has, then run crew migrate again", job)
	}
	return nil
}

// migratedOntoStep: crew migrate put the task with these records on a step.
func migratedOntoStep(records []Record) bool {
	return slices.ContainsFunc(records, func(r Record) bool { return r.Stepped() != nil && r.Stepped().Move == moveMigrated })
}

// noteMayBeCutShort: the task was at work after its hand-over. That may have been on a
// lead's note, alone or with a round, and no record says whether a followup had one.
func noteMayBeCutShort(t Task, records []Record) bool {
	before, _ := statusBeforeSteps(t, records)
	return before == AddressingFeedback || before == Working && handedOverIn(records)
}

// statusBeforeSteps is the status of the task's work before it had steps: the one
// in its file, or, when that's needs-input, the one it had when it asked. since is
// when the records last have it come to a status other than needs-input, which is
// when its last session's turn began.
func statusBeforeSteps(t Task, records []Record) (status Status, since time.Time) {
	status, since = lastBesidesNeedsInput(statusRecords(records))
	if inFile := Status(t.Get("status")); inFile != NeedsInput {
		status = inFile
	}
	return status, since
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

// stepsFor are the stepped records that bring the task to the step its work was
// at, or none for a task that isn't in flight. A done spike whose reader hasn't
// dismissed it waits with its reader.
//
// A task that waited on questions gets a record for each it still has to hear the
// answer of. So its next call waits for every answer, and is told them all.
func (c *Crew) stepsFor(t Task, records []Record) ([]Record, error) {
	head, _ := branchHead(t) // a head crew can't read counts as one that has changed
	m := &stepsWriter{records: records, head: head}
	status := Status(t.Get("status"))
	before, since := statusBeforeSteps(t, records)
	questions := questionsToHear(records, since)
	switch {
	case status == Done && t.Kind() == KindSpike:
		if _, dismissed := dismissal(records); !dismissed {
			m.enter(worker.WithReader{Reader: reportsTo(t)}, 0, "")
		}
	case !status.InFlight():
	case before == PROpen:
		m.enter(worker.WithUser{}, atoiOr0(t.Get("last_round_sent")), "")
	case handedOverIn(records):
		// What was sent since the hand-over was cut short, so it's taken up again.
		m.enter(worker.WithUser{}, lastHandedOver(t, records), "")
		if len(questions) > 0 {
			then := c.enterForAnswers(m, t)
			m.waitOn(questions, then)
		}
	case t.Kind() == KindSpike:
		m.enter(worker.Trying{}, 0, "")
		m.waitOn(questions, worker.Trying{})
	case t.PR() != "" && len(questions) == 0:
		m.enter(worker.HandingOver{}, 0, "")
	default:
		// With a PR open too: the hand-over makes no call to hear an answer, and
		// the work comes back to it.
		m.enter(worker.Implementing{}, 0, "")
		m.waitOn(questions, worker.Implementing{})
	}
	return m.records[len(records):], m.err
}

// questionsToHear are the questions no session has heard the answer to: those
// answered since then, when the last session's turn began, and those still open.
// The open ones go last, since waitOn goes by the last to say whether the task
// still waits. A collaborator's comment isn't among them: the work never waits on
// one.
func questionsToHear(records []Record, since time.Time) []Record {
	var answered, open []Record
	for _, q := range items(records, kindQuestion) {
		settled := q.Settled()
		switch {
		case q.Question().Kind == QuestionCollaborator:
		case len(settled) == 0:
			open = append(open, q.Record)
		case !settled[len(settled)-1].At.Before(since):
			answered = append(answered, q.Record)
		}
	}
	return append(answered, open...)
}

// What the first call of a step is told about why it's there, when crew migrate
// chose the step for the answer to a question.
const (
	migratedAnswering = "An earlier session of this task asked the question below, and stopped before it had the answer. Act on the answer. " +
		"No record says what else the session was on: if the answer and the comments leave nothing to do, return with no change."
	migratedResolving = "The PR conflicts with its base. An earlier session of this task was settling that when it asked the question below. " +
		"It may have left a merge half done."
)

// enterForAnswers puts a task that asked something after its hand-over on the
// step whose call hears the answers, and gives the step that call is made at. It's
// the first of its rounds' steps that has work, or Answering with no round: a
// review it was asked for, or a restack of a stacked task, waits until it's
// handed over again.
func (c *Crew) enterForAnswers(m *stepsWriter, t Task) worker.Caller {
	for _, step := range []worker.Caller{worker.Answering{}, worker.FixingCI{}} {
		if last := lastPending(m.records, step); last > 0 {
			m.enter(step, last, "")
			return step
		}
	}
	_, stacked := c.branches(taskProjectDir(t)).parentOf(t)
	if last := lastPending(m.records, worker.MergingBase{}); last > 0 && !stacked {
		// With no clone to read the commits from, the answer goes to Answering
		// below, and the conflict's round waits for the next hand-over.
		if conflict, err := conflictWithBase(t); err == nil {
			m.enter(worker.MergingBase{}, last, migratedResolving)
			// crew's own merge makes no call. The one that settles its conflict does.
			return worker.MergingBase{}.Conflicted(conflict)
		}
	}
	m.enter(worker.Answering{}, 0, migratedAnswering)
	return worker.Answering{}
}

// conflictWithBase is the merge of the task's base into its branch that a call
// has to settle, from the commits its clone has.
func conflictWithBase(t Task) (worker.Conflict, error) {
	wt := t.Worktree()
	here, there, err := tips(wt, t.Branch())
	if err != nil {
		return worker.Conflict{}, err
	}
	tip, err := git(wt, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/"+t.Base())
	if err != nil {
		return worker.Conflict{}, err
	}
	return mergeConflict(wt, here, there, tip), nil
}

// lastHandedOver is the last review round the task's last hand-over covered, or 0.
// A followup that sends a round puts the task on its feedback. A task that hasn't
// been there since its hand-over was sent all its rounds before it.
func lastHandedOver(t Task, records []Record) int {
	if onFeedbackSinceHandOver(records) {
		return sentBeforeHandOver(records)
	}
	return atoiOr0(t.Get("last_round_sent"))
}

// onFeedbackSinceHandOver: the task has been addressing feedback since it was last
// handed over.
func onFeedbackSinceHandOver(records []Record) bool {
	for _, r := range slices.Backward(records) {
		if handsOver(r) {
			return false
		}
		if change := r.StatusChanged(); change != nil && change.To == AddressingFeedback {
			return true
		}
	}
	return false
}

// sentBeforeHandOver is the last review round that a worker was surely sent before
// the task was last handed over, or 0. No record says which rounds a followup
// sent, so it goes by the order the records were written in.
func sentBeforeHandOver(records []Record) int {
	var recorded int       // the last round on record
	var pickable int       // the last one that the next followup was sure to find
	var surelySent int     // the last one a followup was sure to send
	var sentByHandOver int // surelySent, at the last hand-over
	for i, r := range records {
		switch {
		case r.Round() != nil:
			recorded = max(recorded, r.Round().Number)
		case r.FollowedUp() != nil:
			// It put the task on its feedback for at least one round that none before it
			// had sent.
			if startsFeedback(records[:i], r.By) {
				surelySent++
			}
			surelySent = max(surelySent, pickable)
			// A followup picks its rounds first and writes this record last. A round
			// recorded in between wasn't sent, but the next followup finds it.
			pickable = recorded
		case handsOver(r):
			sentByHandOver = surelySent
			// crew settle, when crew had it, could put a task back to pr-open too, while
			// a followup that had picked its rounds was still sending them.
			if r.By == "crew hand-over" {
				pickable = recorded
			}
		}
	}
	return sentByHandOver
}

// startsFeedback: the last of records is the command by's change to addressing feedback,
// of a task that wasn't on its feedback already. One that asked a question while on
// its feedback comes back to it with the answer, and maybe no new round.
func startsFeedback(records []Record, by string) bool {
	if len(records) == 0 {
		return false
	}
	last := records[len(records)-1]
	change := last.StatusChanged()
	if change == nil || change.To != AddressingFeedback || last.By != by {
		return false
	}
	before, _ := lastBesidesNeedsInput(statusRecords(records[:len(records)-1]))
	return before != AddressingFeedback
}

// stepsWriter makes a task's first stepped records, each after the ones before.
type stepsWriter struct {
	records []Record // the task's, with those it made after them
	head    string   // the branch's, for each record
	err     error    // why any of them couldn't be made
}

// enter puts the task on step, which takes up its rounds up to round.
func (m *stepsWriter) enter(step worker.Step, round int, why string) {
	m.move(moveMigrated, step, round, why)
}

// waitOn has the task wait on each question in turn, and go on to then once the
// last is answered. When every one is answered already, it has gone on.
func (m *stepsWriter) waitOn(questions []Record, then worker.Caller) {
	for _, q := range questions {
		m.enter(worker.Asked(then, q.ID), 0, "")
	}
	if len(questions) == 0 {
		return
	}
	if _, answer := answerTo(m.records, questions[len(questions)-1].ID); answer != nil {
		m.move(moveAnswered, then, 0, "")
	}
}

func (m *stepsWriter) move(name string, to worker.Step, round int, why string) {
	stepped, err := steppedTo(stepMove{name, to}, m.head)
	if err != nil {
		m.err = errors.Join(m.err, err)
		return
	}
	stepped.Round, stepped.Why = round, why
	r := newRecord("crew migrate", m.records)
	r.Payload = stepped
	m.records = append(m.records, r)
}
