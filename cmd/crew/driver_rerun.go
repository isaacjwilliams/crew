package main

import (
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// maxTries is how many of a step's calls may end refused or failed before crew
// asks what to do, rather than start another.
const maxTries = 3

// tries are the calls that count toward maxTries: those made since the task
// last entered its step, which an answer enters again, that crew refused the
// return of or that failed. A call that reached a usage limit, or whose session
// couldn't be resumed, says nothing against the step, so it doesn't count.
type tries struct {
	count   int
	refused string // every reason crew refused the last return it refused
	failed  string // why the last call to fail did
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
		case callFailed:
			tried.count++
			tried.failed = e.Why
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
	return strings.Join(parts, "\n")
}

// askAtLimit leaves step blocked on crew's own question once it has had its
// tries. The question goes to whoever its worker's own would.
func (d driver) askAtLimit(step worker.Caller, tried tries) error {
	q := workersQuestion(d.task)
	q.Kind, q.Asker, q.Text = QuestionRetryLimit, "crew", tried.question(step.Name())
	if err := d.leave(step, nil, &q, stepMove{}); err != nil {
		return fail("%s goes no further: crew couldn't record its question about %s: %v", d.task.ID(), step.Name(), err)
	}
	return nil
}

// answered is the move out of s, which waits on a question, once the question
// is answered: s's step runs its call again. It's nil while the question is
// open.
func (d driver) answered(s worker.Blocked) (*stepMove, error) {
	records, err := d.task.Records()
	if err != nil {
		return nil, fail("%v", err)
	}
	answer, ok := answerTo(records, s.Question)
	if !ok {
		return nil, nil
	}
	return &stepMove{"Answered", s.Answered(answer)}, nil
}

// answerTo is the answer to a question on record, once it has one.
func answerTo(records []Record, question string) (string, bool) {
	r, ok := newest(records, func(r Record) bool { a := r.Answered(); return a != nil && a.Question == question })
	if !ok {
		return "", false
	}
	return r.Answered().Text, true
}

// callPrompt is the prompt of the next call of step, which the task is in: the
// step's own, then what its earlier calls leave the next one to know. Every
// call gets all of it, since a call in a fresh session remembers none of it.
func (d driver) callPrompt(records []Record, step worker.Caller, tried tries) (string, error) {
	answers, err := answersTold(records)
	if err != nil {
		return "", err
	}
	parts := append([]string{d.prompt(step)}, answers...)
	if tried.refused != "" {
		parts = append(parts, "crew refused this step's last return:\n"+tried.refused+"\n\nPut that right, then return again.")
	}
	return strings.Join(parts, "\n\n"), nil
}

// answersTold are the questions asked from the step the task is in, each with
// its answer, oldest first. An answer enters the step again, so going back from
// the last entry, every other one is Blocked on such a question.
func answersTold(records []Record) ([]string, error) {
	var entries []Record
	for _, r := range records {
		if r.Stepped() != nil {
			entries = append(entries, r)
		}
	}
	var told []string
	for i := len(entries) - 2; i > 0; i -= 2 {
		step, err := entries[i].Stepped().Load()
		if err != nil {
			return nil, err
		}
		blocked, _ := step.(worker.Blocked)
		answer, ok := answerTo(records, blocked.Question)
		if !ok {
			break
		}
		question, _ := newest(records, func(r Record) bool { return r.ID == blocked.Question })
		told = append([]string{"This step asked a question:\n" + question.Question().Text + "\n\nThe answer:\n" + answer}, told...)
	}
	return told, nil
}
