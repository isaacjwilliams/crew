package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Answered, an answered record, settles a question, with what settled it: its
// answer, from crew answer, or what crew migrate found had settled it in an older
// task file. An older ledger may also hold one from crew settle, a command crew no
// longer has, saying the worker moved on from a nudge question.
type Answered struct {
	Question string `json:"question"` // the Question record's ID
	Text     string `json:"text"`
	// Choice is what the answer to the driver's split question chose, and crew
	// moves the task from it alone. Text is then what was said with it, if
	// anything. No other answer has one.
	Choice worker.SplitChoice `json:"choice,omitempty"`
}

func init() { registerPayload("answered", &Answered{}) }

func (r Record) Answered() *Answered { p, _ := r.Payload.(*Answered); return p }

func (a *Answered) check() error {
	switch a.Choice {
	case "", worker.ChoseSplit, worker.ChoseReview:
	default:
		return fmt.Errorf("an answer's choice is %s or %s, not %q", worker.ChoseSplit, worker.ChoseReview, a.Choice)
	}
	if a.Question == "" || a.said() == "" {
		return errors.New("an answered record needs its question, and its text or a choice")
	}
	return nil
}

// said is the answer as crew shows it: the choice, if it gives one, then its
// words.
func (a *Answered) said() string {
	words := strings.TrimSpace(a.Text)
	switch {
	case a.Choice == "":
		return words
	case words == "":
		return string(a.Choice)
	}
	return string(a.Choice) + ": " + words
}

func (a *Answered) names() link             { return link{a.Question, kindQuestion, "names"} }
func (*Answered) settles() bool             { return true }
func (a *Answered) lines(r Record) []string { return settledLines(r, a.said()) }
