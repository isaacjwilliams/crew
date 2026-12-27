package main

import (
	"bytes"
	"errors"
	"reflect"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// maxRefusals is how many hand-overs of a task crew may refuse, since the last
// one that passed or the last answered question, before it asks the lead what to
// do rather than run the step the last refusal leads to. A refusal that a
// review's fixes made inevitable isn't counted (staledByReview).
const maxRefusals = 3

// The moves out of HandingOver that crew looks for in the task's records.
const (
	moveHandedOver      = "HandedOver"
	moveRefusedEvidence = "RefusedEvidence"
	moveRefusedCriteria = "RefusedCriteria"
)

// moveAllHeld begins the name of each move out of GatheringEvidence once every
// criterion's check held. No other move's name begins with it.
const moveAllHeld = "AllHeld"

// isRefusal is whether the move is a refused hand-over's. Those are the methods
// of worker.HandingOver named Refused…, and no other step has one.
func isRefusal(move string) bool { return strings.HasPrefix(move, "Refused") }

// handOver is HandingOver's work, which makes no call: crew hand-over's checks,
// then the task's whole PR body written from the records, and word of the passes
// of automated review that ended and the fixes none of them read (tellOfPasses).
// The task moves to WithUser, or to the step that settles what the checks refused.
// The base check comes first, so origin has the branch by now, and the PR targets
// its base.
//
// GitHub can be slow, so crew writes there without the ledger lock, then checks
// again. It hands the task over only once a check passes with the body it wrote
// last still the one the records give, the passes and the unread commits it told of
// still as they are there, and the task on its base.
//
// The lead's news is written just before the move: a driver stopped between them
// leaves the lead to hear it twice, never not at all. When the second check refuses,
// the comments stay, and the next hand-over edits them and tells the lead.
//
// The first hand-over marks the PR ready when it should (marksReady), once
// nothing refuses it any more. That's the one write to GitHub it makes with the
// ledger lock held: if it let go of the lock, the records could change meanwhile,
// and the user would have a ready PR whose hand-over crew then refused. It's safe to
// repeat, so a driver stopped after it leaves the next one to make the move.
func (d driver) handOver(step worker.HandingOver) error {
	if err := d.evidenceOnOrigin(); err != nil {
		return err
	}
	p, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	// The worktree lock keeps any other command from editing the PR meanwhile.
	held, err := d.worktreeLock(p, d.task)
	if err != nil {
		return err
	}
	defer held.Close()
	defer d.unlock()
	var written prBodyEdit // none yet, which is also what a task with no PR needs
	var told reviewStanding
	var news []string // for the lead, of what it told
	for {
		if err := d.lock(); err != nil {
			return err
		}
		// Another command may have changed where the task belongs since the base
		// check. With no move made, the driver starts the step again from there.
		if off, err := d.offBase(p, d.task); err != nil || off != (offBase{}) {
			return err
		}
		edit, now, err := d.readyToHandOver(p)
		if refused, ok := errors.AsType[handOverRefusal](err); ok {
			return d.ownMove(step, refused.next, refused.why)
		}
		if err != nil {
			return err
		}
		if edit == written && reflect.DeepEqual(now, told) {
			marks, err := d.marksReady()
			if err != nil {
				return err
			}
			if marks {
				var said bytes.Buffer
				if err := p.markPRReady(edit.url, &said); err != nil {
					return waitOn(said.Bytes(), err)
				}
			}
			for _, line := range news {
				d.recordNews(taskProjectDir(d.task), line)
			}
			return d.ownMove(step, stepMove{moveHandedOver, step.HandedOver()}, "")
		}
		d.unlock()
		if edit != written {
			var said bytes.Buffer
			if err := p.editPRBody(edit.url, edit.body, &said); err != nil {
				return waitOn(said.Bytes(), err)
			}
			written = edit
		}
		if !reflect.DeepEqual(now, told) {
			if news, err = d.tellOfPasses(p, now.passes, now.unread); err != nil {
				return err
			}
			told = now
		}
	}
}

// marksReady says whether the hand-over about to be made marks the task's PR
// ready. Only the first one does, and only when pr_mode is ready: later ones leave
// the PR as the user has it. GitHub never marks a PR the user closed, so crew
// doesn't ask it to. The PR stays a draft, for the user to judge, when a review's
// fixes needed another (needsAnother) and the Claude reviewer never read them: the
// pass ran out of reviews, or that reviewer couldn't finish the ones after it. Call it
// with the ledger lock held.
func (d driver) marksReady() (bool, error) {
	records, err := d.task.Records()
	if err != nil {
		return false, err
	}
	if d.task.Get("pr_mode") != "ready" || !d.task.HasOpenPR() || handedOverIn(records) {
		return false, nil
	}
	for _, review := range slices.Backward(recordedReviews(records)) {
		if review.needsAnother() {
			return false, nil
		}
		if review.ClaudeReported() {
			break
		}
	}
	return true, nil
}

// reviewStanding is how automated review of a PR stands: its passes, and the commits
// no review has read.
type reviewStanding struct {
	passes []reviewPass
	unread unreadWork
}

// readyToHandOver makes crew hand-over's checks. It gives the body the records give the
// task's PR, or no edit for a task with none, and how the review of it stands. It also
// refuses evidence from before a conflict was settled in Resolving
// (gatheredSinceResolving). crew hand-over lets that through when the call left the
// branch's own work reading as it did. Call it with the ledger lock held.
func (d driver) readyToHandOver(p *Project) (edit prBodyEdit, standing reviewStanding, err error) {
	if err := d.checkReadyForUser(p, d.task); err != nil {
		return edit, standing, err
	}
	records, err := d.task.Records()
	if err != nil {
		return edit, standing, err
	}
	if !gatheredSinceResolving(records) {
		return edit, standing, refuseEvidence("a conflict was settled since the evidence was gathered", ". Gather it again")
	}
	standing.passes = reviewPasses(records)
	if standing.unread, err = unreadIn(d.task, records); err != nil || d.task.PR() == "" {
		return edit, standing, err
	}
	edit, err = prBodyFor(p, d.task, records, standing.unread)
	return edit, standing, err
}

// gatheredSinceResolving says whether every criterion's check has held since a call
// last settled a conflict in Resolving. It's true when none ever did. A restack that a
// call settled, in ResolvingRestack, has to end as a clean one does, so checkEvidence
// alone decides whether its evidence still counts.
func gatheredSinceResolving(records []Record) bool {
	for _, r := range slices.Backward(steppedInOrder(records)) {
		switch s := r.Stepped(); {
		case strings.HasPrefix(s.Move, moveAllHeld):
			return true
		case s.Step == worker.Resolving{}.Name():
			return false
		}
	}
	return true
}

// askAboutRefusedHandOver asks the lead what to do when the hand-over crew just
// refused was the last of maxRefusals, or was refused for the brief, which only
// the lead changes. It asks from step, the one the refusal led to, before that
// step's base check and its call. asked is false when there's nothing to ask.
func (d driver) askAboutRefusedHandOver(p taskPlace, step worker.Caller) (asked bool, err error) {
	// A commit made since the refusal has the task enter the step again.
	_, entered := stepBefore(p.records, p.entry)
	move := entered[0].Stepped().Move
	if !isRefusal(move) {
		return false, nil
	}
	refused := slices.DeleteFunc(movesSinceHandOverOrAnswer(p.records, isRefusal), func(r Record) bool {
		return staledByReview(p.records, r)
	})
	if len(refused) < maxRefusals && move != moveRefusedCriteria {
		return false, nil
	}
	q := Question{Kind: QuestionHandOver, Asker: "crew", For: leadOf(d.task)}
	q.Text = "crew refused to hand the task over, and won't start the step " + step.Name() + " until it has an answer. What should that step do?"
	for _, r := range refused {
		q.Text += "\nRefused: " + r.Stepped().Why
	}
	if err := d.leave(step, nil, &q, blockedOn(step)); err != nil {
		return false, fail("%s goes no further: crew couldn't record its question about the refused hand-over: %v", d.task.ID(), err)
	}
	return true, nil
}

// staledByReview says whether refusal, a move out of HandingOver, refused evidence
// that a review's fixes had staled: the task went through AddressingReview after it
// last gathered evidence or was last with the user. Nothing went wrong then, and the
// pass's budget bounds how often it happens.
func staledByReview(records []Record, refusal Record) bool {
	if refusal.Stepped().Move != moveRefusedEvidence {
		return false
	}
	entries := entriesInOrder(records)
	at := slices.IndexFunc(entries, func(r Record) bool { return r.ID == refusal.ID })
	for _, r := range slices.Backward(entries[:at]) {
		switch r.Stepped().Step {
		case worker.AddressingReview{}.Name():
			return true
		case worker.GatheringEvidence{}.Name(), worker.WithUser{}.Name():
			return false
		}
	}
	return false
}

// movesSinceHandOverOrAnswer are the moves that counted picks out since the last
// hand-over that passed or the last answered question, oldest first. Answering,
// the step for the user's comments, has a move named Answered too: it changes
// nothing here, since that step only follows a hand-over that passed.
func movesSinceHandOverOrAnswer(records []Record, counted func(move string) bool) []Record {
	var moves []Record
	for _, r := range steppedInOrder(records) {
		switch move := r.Stepped().Move; {
		case counted(move):
			moves = append(moves, r)
		case move == moveHandedOver || move == moveAnswered:
			moves = nil
		}
	}
	return moves
}
