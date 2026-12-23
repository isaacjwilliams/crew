package main

import (
	"bytes"
	"errors"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// maxRefusals is how many hand-overs of a task crew may refuse, since the last
// one that passed or the last answered question, before it asks the lead what to
// do rather than run the step the last refusal leads to.
const maxRefusals = 3

// The moves out of HandingOver that crew looks for in the task's records.
const (
	moveHandedOver      = "HandedOver"
	moveRefusedCriteria = "RefusedCriteria"
)

// isRefusal is whether the move is a refused hand-over's. Those are the methods
// of worker.HandingOver named Refused…, and no other step has one.
func isRefusal(move string) bool { return strings.HasPrefix(move, "Refused") }

// handOver is HandingOver's work, which makes no call: crew hand-over's checks,
// then the task's whole PR body written from the records. The task moves to
// WithUser, or to the step that settles what the checks refused. The base check
// comes first, so origin has the branch by now, and the PR targets its base.
//
// GitHub can be slow to take a body, so crew writes it without the ledger lock,
// then checks again. It hands the task over only once a check passes with the
// body it wrote last still the one the records give.
//
// It doesn't post the review summary or mark the PR ready yet.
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
	var written prBodyEdit // none yet, which is also what a task with no PR needs
	for {
		edit, moved, err := d.leaveHandingOver(p, step, written)
		if err != nil || moved {
			return err
		}
		var said bytes.Buffer
		if err := p.editPRBody(edit.url, edit.body, &said); err != nil {
			return waitOn(said.Bytes(), err)
		}
		written = edit
	}
}

// leaveHandingOver checks the task under the ledger lock, and makes the move
// that leads to. When the PR's body has to be written first, since written
// isn't what the records give now, it moves nothing and returns that body.
func (d driver) leaveHandingOver(p *Project, step worker.HandingOver, written prBodyEdit) (edit prBodyEdit, moved bool, err error) {
	defer d.unlock()
	if err := d.lock(); err != nil {
		return prBodyEdit{}, false, err
	}
	err = d.checkReadyForUser(p, d.task)
	if err == nil && d.task.PR() != "" {
		edit, err = prBodyFor(p, d.task)
	}
	if refused, ok := errors.AsType[handOverRefusal](err); ok {
		return prBodyEdit{}, true, d.ownMove(step, refused.next, refused.Error())
	}
	if err != nil {
		return prBodyEdit{}, false, err
	}
	// A task with no PR has no body to write: both are empty.
	if edit != written {
		return edit, false, nil
	}
	return prBodyEdit{}, true, d.ownMove(step, stepMove{moveHandedOver, step.HandedOver()}, "")
}

// askAboutRefusedHandOver asks the lead what to do when the hand-over crew just
// refused was the last of maxRefusals, or was refused for the brief, which only
// the lead changes. It asks from step, the one the refusal led to, before that
// step's base check and its call. asked is false when there's nothing to ask.
func (d driver) askAboutRefusedHandOver(p taskPlace, step worker.Caller) (asked bool, err error) {
	move := p.at.Stepped().Move
	if !isRefusal(move) {
		return false, nil
	}
	refused := refusedHandOvers(p.records)
	if len(refused) < maxRefusals && move != moveRefusedCriteria {
		return false, nil
	}
	q := Question{Kind: QuestionHandOver, Asker: "crew", For: "lead"}
	if d.task.Goal() != "" {
		q.For = "goal-lead"
	}
	q.Text = "crew refused to hand the task over, and won't start the step " + step.Name() + " until it has an answer. What should that step do?"
	for _, r := range refused {
		q.Text += "\nRefused: " + r.Stepped().Why
	}
	if err := d.leave(step, nil, &q, blockedOn(step)); err != nil {
		return false, fail("%s goes no further: crew couldn't record its question about the refused hand-over: %v", d.task.ID(), err)
	}
	return true, nil
}

// refusedHandOvers are the moves crew's refusals made since the last hand-over
// that passed or the last answered question, oldest first. Answering, the step
// for the user's comments, has a move named Answered too: it changes nothing
// here, since that step only follows a hand-over that passed.
func refusedHandOvers(records []Record) []Record {
	var refused []Record
	for _, r := range steppedInOrder(records) {
		switch move := r.Stepped().Move; {
		case isRefusal(move):
			refused = append(refused, r)
		case move == moveHandedOver || move == moveAnswered:
			refused = nil
		}
	}
	return refused
}
