package main

import (
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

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
func (d driver) callPrompt(records []Record, step worker.Caller) (string, error) {
	answers, err := answersTold(records)
	if err != nil {
		return "", err
	}
	return strings.Join(append([]string{d.prompt(step)}, answers...), "\n\n"), nil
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
