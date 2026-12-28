package main

// Format 13 of the ledger: the worker state machine (package worker) runs every
// task. crew migrate puts each task in flight, and each done spike whose report
// still waits on its reader, on the step its work was at, and drops the
// front-matter keys that only the sessions before the machine used.

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// moveMigrated is crew migrate's move, which enters the machine as a dispatch
// does.
const moveMigrated = "migrate"

// retiredKeys are the task keys nothing reads once the machine runs every task.
// A goal's file keeps its own interrupted.
var retiredKeys = []string{"worker_job", "restack_sent", "retarget_sent", "last_round_sent", "interrupted"}

// migratedSteps is what migrateSteps found or did for a task.
type migratedSteps struct {
	onStep  bool // crew migrate put the task on a step, in this run or an earlier one
	earlier bool // it was an earlier run
	// noteMayBeLost: the task was at work after its hand-over with no round to
	// show for it, on a restack or a lead's note. A restack has a record of its
	// own to go on from, but no record holds a note's text.
	noteMayBeLost bool
}

// migrateProjectSteps migrates each task of project p, and says what the user has
// to know of it: how many tasks are on a step now, and which may have lost a note.
//
// A run cut short may not have said it. So the next says it all, with word of the
// one before.
func (c *Crew) migrateProjectSteps(p string) error {
	onStep, again := 0, false
	var mayHaveLostNote []Task
	for _, t := range c.tasks(p) {
		did, err := c.migrateSteps(t)
		if err != nil {
			return fail("%s: %v", t.ID(), err)
		}
		if did.onStep {
			onStep++
		}
		again = again || did.onStep && did.earlier
		if did.noteMayBeLost {
			mayHaveLostNote = append(mayHaveLostNote, t)
		}
	}
	fmt.Printf("%s: put %d task(s) on the step their work was at\n", p, onStep)
	if again {
		fmt.Printf("%s: an earlier crew migrate was stopped partway, so it may have told you of some of these already\n", p)
	}
	for _, t := range mayHaveLostNote {
		fmt.Printf("%s: %s was at work after its hand-over, on a restack or on a note from its lead. crew goes on with a restack by itself. If it was a note, send it again: crew followup %s --note \"…\"\n",
			p, t.ID(), c.taskArg(t))
	}
	return nil
}

// migrateSteps records the steps that bring the task to where its work was
// (stepsFor), when it has no step yet, and drops its retiredKeys.
//
// The steps are worked out from some of those keys, so they're recorded first,
// all in one write. A run cut short has recorded all of a task's steps or none:
// the next one leaves a task that has steps where it is, and drops its keys.
func (c *Crew) migrateSteps(t Task) (migratedSteps, error) {
	records, err := t.readRecords()
	if err != nil {
		return migratedSteps{}, err
	}
	did := migratedSteps{earlier: isDriven(records)}
	if !did.earlier {
		steps, err := c.stepsFor(t, records)
		if err != nil {
			return migratedSteps{}, err
		}
		if len(steps) > 0 {
			if err := t.AddRecords(steps...); err != nil {
				return migratedSteps{}, err
			}
		}
		records = append(records, steps...)
	}
	did.onStep = slices.ContainsFunc(records, func(r Record) bool { return r.Stepped() != nil && r.Stepped().Move == moveMigrated })
	turn, _ := turnBefore(t, records)
	did.noteMayBeLost = did.onStep && turn == Working && slices.ContainsFunc(records, handsOverByStatus)
	return did, t.Drop(retiredKeys...)
}

// handsOverByStatus says whether r handed a task over before it had steps.
func handsOverByStatus(r Record) bool {
	change := r.StatusChanged()
	return change != nil && change.To == PROpen
}

// turnBefore is what the task was doing before it had steps, and since when: the
// status in its file, or the one it had when it asked, once that's needs-input.
func turnBefore(t Task, records []Record) (turn Status, since time.Time) {
	turn = Working
	for _, r := range slices.Backward(statusRecords(records)) {
		if to := r.StatusChanged().To; to != NeedsInput {
			turn, since = to, r.At
			break
		}
	}
	if status := Status(t.Get("status")); status != NeedsInput {
		turn = status
	}
	return turn, since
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
	turn, since := turnBefore(t, records)
	questions := questionsToHear(records, since)
	switch {
	case status == Done && t.Kind() == KindSpike:
		if _, dismissed := dismissal(records); !dismissed {
			m.enter(worker.WithReader{Reader: reportsTo(t)}, 0, "")
		}
	case !status.InFlight():
	case turn == PROpen:
		m.enter(worker.WithUser{}, atoiOr0(t.Get("last_round_sent")), "")
	case slices.ContainsFunc(records, handsOverByStatus):
		// What was sent since the hand-over was cut short, so it's taken up again.
		m.enter(worker.WithUser{}, sentBeforeHandOver(records), "")
		if len(questions) > 0 {
			m.waitOn(questions, c.enterForAnswers(m, t))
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
	return m.added, m.err
}

// questionsToHear are the questions whose answers no session was sent, which had
// its last turn since then: the answered ones first, then the open ones. A
// collaborator's comment isn't among them, since the work never waits on one.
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
	if last := lastPending(m.records, worker.Answering{}); last > 0 {
		m.enter(worker.Answering{}, last, "")
		return worker.Answering{}
	}
	if last := lastPending(m.records, worker.FixingCI{}); last > 0 {
		m.enter(worker.FixingCI{}, last, "")
		return worker.FixingCI{}
	}
	_, stacked := c.branches(taskProjectDir(t)).parentOf(t)
	if last := lastPending(m.records, worker.MergingBase{}); last > 0 && !stacked {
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
	return worker.Conflict{Was: newestOf(wt, here, there), Onto: worker.Commit(tip), Merge: true}, nil
}

// sentBeforeHandOver is the last review round that a worker was surely sent before
// the task was last handed over, or 0. It goes by the order the records were
// written in. No record says which rounds a followup sent, but it sent every
// round recorded by the time the followup or the hand-over before it was over.
// And one that put the task back to addressing feedback sent at least one round
// that none before it had.
func sentBeforeHandOver(records []Record) int {
	var recorded, before, sent, done int
	for i, r := range records {
		switch {
		case r.Round() != nil:
			recorded = max(recorded, r.Round().Number)
		case r.FollowedUp() != nil:
			if i > 0 && resumesFeedback(records[i-1], r.By) {
				sent++
			}
			sent, before = max(sent, before), recorded
		case handsOverByStatus(r):
			done = sent
			if r.By == "crew hand-over" {
				before = recorded
			}
		}
	}
	return done
}

// resumesFeedback says whether r is the change to addressing feedback that the
// command by made as it followed the task up.
func resumesFeedback(r Record, by string) bool {
	change := r.StatusChanged()
	return change != nil && change.To == AddressingFeedback && r.By == by
}

// stepsWriter makes a task's first stepped records, each after the ones before.
type stepsWriter struct {
	records []Record // the task's, with those added
	added   []Record
	head    string // the branch's, for each record
	err     error  // why any of them couldn't be made
}

// enter puts the task on step, which takes up its rounds up to round.
func (m *stepsWriter) enter(step worker.Step, round int, why string) {
	m.move(moveMigrated, step, round, why)
}

// waitOn has the task wait on each question in turn, and go on to then once the
// last is answered. When every one is answered already, it has gone on.
func (m *stepsWriter) waitOn(questions []Record, then worker.Caller) {
	for _, q := range questions {
		m.enter(worker.Blocked{Question: q.ID, Then: then}, 0, "")
	}
	if len(questions) == 0 {
		return
	}
	if _, answer := answerTo(m.records, questions[len(questions)-1].ID); answer != nil {
		m.move(moveAnswered, then, 0, "")
	}
}

func (m *stepsWriter) move(name string, to worker.Step, round int, why string) {
	data, err := worker.Data(to)
	if err != nil {
		m.err = errors.Join(m.err, err)
		return
	}
	r := newRecord("crew migrate", m.records)
	r.Payload = &Stepped{Step: to.Name(), Move: name, Round: round, Head: m.head, Why: why, Data: data}
	m.records, m.added = append(m.records, r), append(m.added, r)
}
