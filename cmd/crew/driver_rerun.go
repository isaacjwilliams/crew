package main

import (
	"fmt"
	"slices"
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
// that crew cut short on purpose says nothing against the step, so it doesn't
// count. An outage at the agent's end does count: the agent reports it as it
// does any other error.
type tries struct {
	count    int
	refused  string // every reason crew refused the last return it refused
	failed   string // why the last call to fail did
	died     string // how the last call to die did
	cutShort bool   // whether a call died or crew cut one short, since crew last refused a return
}

// triesAt are the tries of the step entered at the record at.
func triesAt(records []Record, at Record) tries {
	calls := callsOn(records, func(c *Called) bool { return c.Step == at.ID })
	var tried tries
	for _, r := range records {
		e := r.CallEnded()
		if e == nil || !calls[e.Call] {
			continue
		}
		switch e.Outcome {
		case callRefused:
			tried.count++
			tried.refused = e.Why
			// A call that returned has carried on from any cut short before it.
			tried.cutShort = false
		case callFailed:
			tried.count++
			tried.failed = e.Why
		case callDied:
			tried.count++
			tried.died = e.Why
			tried.cutShort = true
		case callCutShort:
			tried.cutShort = true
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
// tries. The question goes to whoever its worker's own would.
func (d driver) askAtLimit(step worker.Caller, tried tries) error {
	q := workersQuestion(d.task)
	q.Kind, q.Asker, q.Text = QuestionRetryLimit, "crew", tried.question(step.Name())
	if err := d.leave(step, nil, &q, blockedOn(step)); err != nil {
		return fail("%s goes no further: crew couldn't record its question about %s: %v", d.task.ID(), step.Name(), err)
	}
	return nil
}

// The moves back into a step: its question was answered, or a call settled the
// conflict its base check had sent to Resolving.
const (
	moveAnswered   = "Answered"
	moveConflicted = "Conflicted"
	moveResolved   = "Resolved"
)

// answered is the move out of a step that waits on the question with the ID
// question, once it's answered: to back(answer), the step it was asked from.
// It's nil while the question is open.
func (d driver) answered(question string, back func(answer string) worker.Step) (*stepMove, error) {
	records, err := d.task.Records()
	if err != nil {
		return nil, fail("%v", err)
	}
	_, answer, ok := answerTo(records, question)
	if !ok {
		return nil, nil
	}
	// The step doesn't hold the answer: callPrompt reads it from the records.
	return &stepMove{moveAnswered, back(answer)}, nil
}

// answerTo is the text of the question on record with the ID id, and its latest
// answer. ok is false while it has none.
func answerTo(records []Record, id string) (question, answer string, ok bool) {
	for _, q := range items(records, kindQuestion) {
		if q.ID == id && !q.Open() {
			settled := q.Settled()
			return q.Question().Text, settled[len(settled)-1].Answered().Text, true
		}
	}
	return "", "", false
}

// callPrompt is the prompt of step's next call, in session: the step's own, then
// what its earlier calls leave the next one to know. When the session's last
// call returned, the session holds all but the newest part, so the call is told
// that part alone. The step's own prompt would have it do the step again.
//
// Every answer it tells is to a question from a step that has had a call. One
// asked before a step's first call would need the step's prompt sent with its
// answer.
func (d driver) callPrompt(records []Record, step worker.Caller, session string, tried tries) (string, error) {
	left, err := answersTold(records)
	if err != nil {
		return "", err
	}
	if tried.refused != "" {
		left = append(left, refusalTold(tried.refused))
	}
	if tried.cutShort {
		left = append(left, cutShortTold)
	}
	if len(left) > 0 && lastReturned(records, session) {
		return left[len(left)-1], nil
	}
	return strings.Join(append([]string{d.prompt(step)}, left...), "\n\n"), nil
}

// lastReturned says whether the session's last call returned, refused or not. A
// fresh session has none, and a call that ended otherwise may not have taken its
// prompt in.
func lastReturned(records []Record, session string) bool {
	last, ok := newest(records, func(r Record) bool { c := r.Called(); return c != nil && c.Session == session })
	if !ok {
		return false
	}
	ended, ok := endOf(records, last.ID)
	return ok && (ended.CallEnded().Outcome == callReturned || ended.CallEnded().Outcome == callRefused)
}

// refusalTold tells a call why crew refused the return before it.
func refusalTold(why string) string {
	return "crew refused this step's last return:\n" + why + "\n\nPut that right, then return again."
}

// cutShortTold tells a call that one before it was cut short, by its death or by
// crew, so what that one did may be there already.
const cutShortTold = "A call of this step was cut short. Carry on from the branch and the task file, then return."

// answerTold tells a call what was asked at its step, and the answer to act on.
func answerTold(question, answer string) string {
	return "A question was asked at this step:\n" + question + "\n\nThe answer:\n" + answer + "\n\nCarry on with the step, then return."
}

// answersTold are the questions asked from the step the task is in, each with
// its answer, oldest first. Each answer entered the step again, from the Blocked
// entry before it. Two other ways back into the step are passed over, so the
// answers before them still count:
//   - a question about the task's base: what its answer means for the step is in
//     the base the lead set, not in its text;
//   - a conflict its base check sent to Resolving, with whatever was asked there.
//
// A new way back, through Stopped say, has to be passed over here too, or the
// answers before it are lost.
func answersTold(records []Record) ([]string, error) {
	var entries []Record
	for _, r := range records {
		if r.Stepped() != nil {
			entries = append(entries, r)
		}
	}
	var told []string
	for i := len(entries) - 1; i > 0; i-- {
		if entries[i].Stepped().Move == moveResolved {
			for i > 0 && entries[i].Stepped().Move != moveConflicted {
				i--
			}
			continue // at the entry the conflict left
		}
		if entries[i].Stepped().Move != moveAnswered {
			break
		}
		step, err := entries[i-1].Stepped().Load()
		if err != nil {
			return nil, err
		}
		switch waited := step.(type) {
		case worker.Blocked:
			question, answer, _ := answerTo(records, waited.Question) // the move answered it
			told = append(told, answerTold(question, answer))
		case worker.BaseQuestion:
			// Nothing to tell.
		default:
			return nil, fmt.Errorf("its record %s was answered out of %s, which asked nothing", entries[i].ID, step.Name())
		}
		i-- // past the entry that waited, to the one that asked
	}
	slices.Reverse(told)
	return told, nil
}
