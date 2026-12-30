package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// maxTries is how many of a step's calls may be refused, fail or die before
// crew asks what to do, rather than start another.
const maxTries = 3

// tries are what the calls made since the task last entered its step, which an
// answer enters again, leave the next one: how many count toward maxTries, and
// what to tell it. A call counts when crew refused its return, or it failed or
// died. One that reached a usage limit, whose session couldn't be resumed, or
// that crew or the user ended on purpose says nothing against the step, so it
// doesn't count. An outage at the agent's end does count: the agent reports it
// as it does any other error.
type tries struct {
	count    int
	noReturn int    // how many of those failed or died
	refused  string // every reason crew refused the last return it refused
	failed   string // why the last call to fail did
	died     string // how the last call to die did
	// carryOnTold is what to tell of the last call that died, or that crew or the
	// user ended, since crew last refused a return.
	carryOnTold string
}

// callsSince are the IDs of the calls made since the task entered its step at
// the record at.
func callsSince(records []Record, at Record) map[string]bool {
	_, since := stepBefore(records, at)
	return callsOn(records, func(c *Called) bool {
		return slices.ContainsFunc(since, func(r Record) bool { return r.ID == c.Step })
	})
}

// stepBefore is the entry the task came from when it entered its step at the
// record at, the zero Record when there's none, and its entries since. It passes
// over Committed entries, which don't start the step afresh.
func stepBefore(records []Record, at Record) (before Record, since []Record) {
	entries := entriesInOrder(records)
	i := slices.IndexFunc(entries, func(r Record) bool { return r.ID == at.ID })
	first := i
	for first > 0 && entries[first].Stepped().Move == moveCommitted {
		first--
	}
	if first > 0 {
		before = entries[first-1]
	}
	return before, entries[first : i+1]
}

// triesAt are the tries of the step entered at the record at. A reviewer's count
// only for the range it was asked to read, reads, which is zero at other steps.
func triesAt(records []Record, at Record, reads reviewRange) tries {
	calls := callsSince(records, at)
	var tried tries
	for _, r := range inOrder(records) {
		e := r.CallEnded()
		if e == nil || !calls[e.Call] || rangeOfCall(records, e.Call) != reads {
			continue
		}
		switch e.Outcome {
		case callRefused:
			tried.count++
			tried.refused = e.Why
			// A call that returned has carried on from any cut short before it.
			tried.carryOnTold = ""
		case callFailed:
			tried.count++
			tried.noReturn++
			tried.failed = e.Why
		case callDied:
			tried.count++
			tried.noReturn++
			tried.died = e.Why
			tried.carryOnTold = cutShortTold
		case callCutShort:
			tried.carryOnTold = cutShortTold
		case callStopped:
			tried.carryOnTold = stoppedTold
		}
	}
	return tried
}

// question asks what the step named should do past maxTries. Its text reaches
// the step's next call too, with the answer.
func (tried tries) question(step string) string {
	parts := []string{fmt.Sprintf("%d calls of the step %s ended with no return crew could take, so crew starts no more. What should the next one do?", tried.count, step)}
	if tried.refused != "" {
		parts = append(parts, "crew refused the last return it got:\n"+tried.refused)
	}
	if tried.failed != "" {
		parts = append(parts, "The last call to fail ended with:\n"+tried.failed)
	}
	if tried.died != "" {
		parts = append(parts, "The last call to die ended like this:\n"+tried.died)
	}
	return strings.Join(parts, "\n")
}

// askAtLimit leaves step blocked on crew's own question once it has had its
// tries. The question goes to whoever the step's own would.
func (d driver) askAtLimit(step worker.Caller, tried tries) error {
	q, err := d.stepsQuestion(step, tried.question(step.Name()))
	if err == nil {
		q.Kind, q.Asker = QuestionRetryLimit, "crew"
		err = d.leave(step, nil, &q, blockedOn(step))
	}
	if err != nil {
		return fail("%s goes no further: crew couldn't record its question about %s: %v", d.task.ID(), step.Name(), err)
	}
	return nil
}

// stepsQuestion is the question that asks text at step, for a call or for crew itself at
// the step's limit. Evidence that can't be made to fit the PR is the lead's to settle, so
// a question at ShorteningEvidence goes to them, and opens with how much too long it is.
// Any other goes to whoever the task's worker reports to.
func (d driver) stepsQuestion(step worker.Caller, text string) (Question, error) {
	q := workersQuestion(d.task)
	q.Text = text
	if _, ok := step.(worker.ShorteningEvidence); !ok {
		return q, nil
	}
	records, err := d.task.Records()
	if err != nil {
		return Question{}, err
	}
	fit, err := d.evidenceFit(records)
	if err != nil {
		return Question{}, err
	}
	q.For = leadOf(d.task)
	q.Text = "crew can't put all the task's evidence on its PR: " + fit.why() + ".\n\n" + text
	return q, nil
}

// The moves back into a step whose question was answered, and those into and out of a
// conflict's settling, with or without a judge's say.
const (
	moveAnswered            = "Answered"
	moveConflicted          = "Conflicted"
	moveResolved            = "Resolved"
	moveResolvedAfterReview = "ResolvedAfterReview"
	moveNoReview            = "NoReview"
	moveNeedsReview         = "NeedsReview"
)

// moveCommitted enters a step that changes no code again, to owe a review for a
// commit made there (committedAtStep).
const moveCommitted = "Committed"

// The moves the user makes when they stop a task and release it. The task is
// back at the step it was stopped in, but that's no new entry (isEntry). isEntry
// goes by these names alone, so no move that does enter a step may share one.
const (
	moveStop     = "Stop"
	moveReleased = "Released"
)

// answered is the move out of a step that waits on the question with the ID
// question, once it's answered: to back(answer), the step it was asked from.
// It's nil while that question is open, or another the task has waited on at the
// step: crew migrate can leave a task on several, and the next call needs every answer.
func (d driver) answered(question string, back func(answer string) worker.Step) (*stepMove, error) {
	records, err := d.task.Records()
	if err != nil {
		return nil, fail("%v", err)
	}
	_, answer := answerTo(records, question)
	if answer == nil || len(openSinceItCame(records)) > 0 {
		return nil, nil
	}
	// The step doesn't hold the answer: callPrompt reads it from the records.
	return &stepMove{moveAnswered, back(answer.Text)}, nil
}

// answerTo is the question on record with the ID id, and its latest answer.
// Both are nil while it has none.
func answerTo(records []Record, id string) (*Question, *Answered) {
	for _, q := range items(records, kindQuestion) {
		if q.ID == id && !q.Open() {
			settled := q.Settled()
			return q.Question(), settled[len(settled)-1].Answered()
		}
	}
	return nil, nil
}

// askedSinceItCame are the questions the task has waited on since it came to its
// step, in the order it came to wait on them.
func askedSinceItCame(records []Record) []Item {
	questions := items(records, kindQuestion)
	var asked []Item
	for _, r := range sinceItCame(records) {
		waitsOn, _ := questionOf(records, r) // with no ID when it waits on none
		is := func(q Item) bool { return q.ID == waitsOn.ID }
		// A repair may wait on the same question as the step it stands in for.
		if i := slices.IndexFunc(questions, is); i >= 0 && !slices.ContainsFunc(asked, is) {
			asked = append(asked, questions[i])
		}
	}
	return asked
}

// openSinceItCame are those of askedSinceItCame that have no answer yet.
func openSinceItCame(records []Record) []Item {
	return slices.DeleteFunc(askedSinceItCame(records), func(q Item) bool { return !q.Open() })
}

// callPrompt is the prompt of called, step's next call: for a fresh worker call,
// the work it picks up; then the notes it's told; then the step's own; then why crew
// sent the task there, if crew did, and what the step's earlier calls leave the next
// one to know. When the session's last call returned, the session holds all but the
// newest part, so the call is told that part alone, after any notes. The step's own
// prompt would have it do the step again. ShorteningEvidence is the exception: its
// prompt holds the evidence, which may have been recorded again since the last call, so
// each of its calls gets it all. A call that settles red CI is told of it
// after its own prompt, as GitHub has it: it's a wait while GitHub is out of reach.
// One that addresses the last review a pass may run is told there to say why review
// didn't settle. A worker call whose session hasn't been told what was said with the
// choice to review the branch as it is gets that next (choiceTold).
func (d driver) callPrompt(records []Record, step worker.Caller, called Called, tried tries) (string, error) {
	var left []string
	if why := sinceItCame(records)[0].Stepped().Why; why != "" {
		left = append(left, reasonTold(why))
	}
	left = append(left, answersTold(records)...)
	if tried.refused != "" {
		left = append(left, refusalTold(tried.refused))
	}
	// A call that worked in a copy of the branch left nothing to carry on from.
	if tried.carryOnTold != "" && !worksInCopy(called) {
		left = append(left, tried.carryOnTold)
	}
	notes := notesTold(records, called.Notes)
	// That last call, or an earlier one of the session, was told what choiceTold gives.
	_, shortening := step.(worker.ShorteningEvidence)
	if len(left) > 0 && !shortening && lastReturned(records, called.Session, step.Name()) {
		return strings.Join(append(notes, left[len(left)-1]), "\n\n"), nil
	}
	var told []string
	if called.Worker && called.Fresh {
		pickingUp, err := d.pickingUpTold(records, step, called.Head)
		if err != nil {
			return "", err
		}
		if pickingUp != "" {
			told = append(told, pickingUp)
		}
	}
	told = append(told, notes...)
	p, err := d.ledgerProject(d.task.Project())
	if err != nil {
		return "", err
	}
	own, err := d.prompt(p, d.task, step)
	if err != nil {
		return "", err
	}
	told = append(told, own)
	switch step.(type) {
	case worker.FixingCI:
		red, err := d.redCITold(records)
		if err != nil {
			return "", err
		}
		told = append(told, red)
	case worker.AddressingReview:
		diagnose, err := d.diagnosisTold(records)
		if err != nil {
			return "", err
		}
		if diagnose != "" {
			told = append(told, diagnose)
		}
	}
	if called.Worker {
		if choice := choiceTold(records, called.Session); choice != "" {
			told = append(told, choice)
		}
	}
	return strings.Join(append(told, left...), "\n\n"), nil
}

// lastReturned says whether the session's last call was the step's, made since
// the task came to it, and returned, refused or not. A fresh session has none,
// and a call that ended otherwise may not have taken its prompt in. Its last
// call was another step's when it settled a conflict of this one, or when a
// repair (stepIn) put the task at a new one. It was an earlier stay's when a
// refused hand-over has the step done again.
func lastReturned(records []Record, session, step string) bool {
	last, ok := lastDriverRecord(records, func(r Record) bool { c := r.Called(); return c != nil && c.Session == session })
	if !ok || !slices.ContainsFunc(sinceItCame(records), func(r Record) bool {
		return r.ID == last.Called().Step && r.Stepped().Step == step
	}) {
		return false
	}
	ended, ok := endOf(records, last.ID)
	return ok && ended.CallEnded().gaveReturn()
}

// reasonTold tells a call why crew sent the task to its step: what it refused a
// hand-over for, or the conflict to settle.
func reasonTold(why string) string { return "Why crew sent the task to this step:\n" + why }

// refusalTold tells a call why crew refused the return before it.
func refusalTold(why string) string {
	return "crew refused this step's last return:\n" + why + "\n\nPut that right, then return again."
}

// cutShortTold tells a call that one before it was cut short, by its death or by
// crew.
const cutShortTold = "A call of this step was cut short. " + carryOnFromWhatItLeft

// stoppedTold tells a call the same of one that the user stopped.
const stoppedTold = "The user stopped a call of this step. " + carryOnFromWhatItLeft

// carryOnFromWhatItLeft has a call look for the work of the one before it, which
// its own session may know nothing of.
const carryOnFromWhatItLeft = "Its work may be there already, committed or not: check git status and git log --oneline -5. Carry on from what it left, then return."

// answerTold tells a call what was asked at its step, and the answer to act on.
func answerTold(question, answer string) string {
	return "A question was asked at this step:\n" + question + "\n\nThe answer:\n" + answer + "\n\nCarry on with the step, then return."
}

// answersTold are the questions asked from the step since the task came to it,
// each with its answer, oldest first. One about the task's base is left out:
// what its answer means for the step is in the base the lead set, not in its
// text.
func answersTold(records []Record) []string {
	var told []string
	for _, q := range askedSinceItCame(records) {
		question, answer := answerTo(records, q.ID)
		if answer != nil && question.Kind != QuestionBase {
			told = append(told, answerTold(question.Text, answer.Text))
		}
	}
	return told
}

// sinceItCame are the task's entries since it came to the step it's in, oldest
// first. The task is still at the step while it waits on a question
// asked there, even when crew can't load the step the answer took it back to.
// So it is while a conflict the step's own base check found is settled, whether
// or not a judge says the resolution needs a review. The records made on the way
// are left out, since they're about settling the conflict.
//
// A new way back to a step has to be passed over here too, or what came before
// it is lost. One that changes nothing at the step is no entry (isEntry).
func sinceItCame(records []Record) []Record {
	entries := entriesInOrder(records)
	var since []Record
	for i := len(entries) - 1; i >= 0; i-- {
		since = append(since, entries[i])
		// OpeningPR has a NoReview too. It goes to HandingOver, which makes no
		// call, so matching it here changes nothing a call is told.
		//
		// NeedsReview goes to GatheringEvidence whichever step found the conflict.
		// When it was another step, the cameBack test below ends the walk.
		switch entries[i].Stepped().Move {
		case moveResolved, moveNoReview, moveNeedsReview:
			i = conflictSettledAt(entries, i)
		}
		if i == 0 {
			break
		}
		// The step's base check found a conflict, and the task has come back to it.
		cameBack := entries[i].Stepped().Move == moveConflicted &&
			entries[i-1].Stepped().Step == entries[len(entries)-1].Stepped().Step
		if !cameBack && !sameStep(records, entries[i-1], entries[i]) {
			break
		}
	}
	slices.Reverse(since)
	return since
}

// steppedInOrder are the task's stepped records, oldest first.
func steppedInOrder(records []Record) []Record {
	return slices.DeleteFunc(inOrder(records), func(r Record) bool { return r.Stepped() == nil })
}

// entriesInOrder are the task's entries into its steps, oldest first.
func entriesInOrder(records []Record) []Record {
	return slices.DeleteFunc(steppedInOrder(records), func(r Record) bool { return !isEntry(r) })
}

// isEntry says whether r is a stepped record that put the task at a step. The
// user stopping the task, then releasing it, doesn't: the step carries on from
// where it was, as if it had never left.
func isEntry(r Record) bool {
	s := r.Stepped()
	return s != nil && s.Move != moveStop && s.Move != moveReleased
}

// conflictSettledAt is the index of the entry that sent the task to settle the
// conflict it came back from at entries[i], or i when there's none: a repair may
// say any move.
func conflictSettledAt(entries []Record, i int) int {
	for c := i - 1; c >= 0; c-- {
		if entries[c].Stepped().Move == moveConflicted {
			return c
		}
	}
	return i
}

// sameStep says whether the task was still at the step it's in now before the
// second of two stepped records, one after the other: it asked a question from
// there, came back with the answer, entered it again to owe a review, or was
// repaired.
func sameStep(records []Record, first, second Record) bool {
	if second.Stepped().Move == moveCommitted {
		return true
	}
	// The step asked, and now waits.
	if _, waits := questionOf(records, second); waits {
		return true
	}
	// The step waited, and is back with its answer.
	if _, waited := questionOf(records, first); waited && second.Stepped().Move == moveAnswered {
		return true
	}
	// When crew can load both steps, the records above are all there is to go
	// by. When it can't, a repair may have lost one of them. The task was then
	// still at the step unless a call of the first returned, and so moved it on.
	_, err1 := first.Stepped().Load()
	_, err2 := second.Stepped().Load()
	return (err1 != nil || err2 != nil) && !aCallReturned(records, first)
}

// cameToStep is the entry that brought the task to the step it's at, whatever
// questions it has asked there since.
func cameToStep(records []Record) Record {
	entries := entriesInOrder(records)
	return entries[stayBegan(records, entries)]
}

// stayBegan is the index of the entry that brought the task to the step the last of
// entries has it at.
func stayBegan(records, entries []Record) int {
	i := len(entries) - 1
	for i > 0 && sameStep(records, entries[i-1], entries[i]) {
		i--
	}
	return i
}

// aCallReturned says whether a call of the step entered at the record at
// returned.
func aCallReturned(records []Record, at Record) bool {
	calls := callsOn(records, func(c *Called) bool { return c.Step == at.ID })
	return slices.ContainsFunc(records, func(r Record) bool {
		e := r.CallEnded()
		return e != nil && calls[e.Call] && e.Outcome == callReturned
	})
}

// questionOf is the question the step entered at the record at waits on, if it
// waits on one. It's the one whose ID the step's data holds, whatever the field,
// so crew needn't load the step. A step inside another one's data never waits on
// a question, so the ID found is always the outer step's.
func questionOf(records []Record, at Record) (Record, bool) {
	i := slices.IndexFunc(records, func(r Record) bool {
		return r.Question() != nil && strings.Contains(string(at.Stepped().Data), strconv.Quote(r.ID))
	})
	if i < 0 {
		return Record{}, false
	}
	return records[i], true
}
