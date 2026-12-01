package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Decided, a decided record, is a decision about a task, made on the day of its
// record, and whose call it was. crew decide writes it, and crew migrate wrote
// one for each item typed under Decisions before. The user's decisions brief
// the automated review's reviewers (crew user-decisions, crew review-eval).
type Decided struct {
	Text string `json:"text"`
	// One of decisionCalls, or "" on a decision crew migrate moved from a
	// line that didn't say whose call it was. crew decide always gives one.
	Call string `json:"call"`
}

// decisionCalls are who can make a decision: the user, a lead (a goal lead
// among them) or the task's worker.
var decisionCalls = []string{"user", "lead", "worker"}

func init() {
	registerPayload("decided", &Decided{})
	registerView(decisionsHeading, withDecisions)
}

func (r Record) Decided() *Decided { p, _ := r.Payload.(*Decided); return p }

func (d *Decided) check() error {
	if strings.TrimSpace(d.Text) == "" {
		return errors.New("a decided record needs its text")
	}
	if d.Call != "" && !slices.Contains(decisionCalls, d.Call) {
		return fmt.Errorf("a decided record's call is %s, or none, not %q", orList(decisionCalls), d.Call)
	}
	return nil
}

// UserDecisions are the decisions recorded as the user's call, in the order
// they were recorded.
func (t Task) UserDecisions() ([]Record, error) {
	records, err := t.Records()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(records, func(r Record) bool {
		d := r.Decided()
		return d == nil || d.Call != "user"
	}), nil
}

const decisionsHeading = "## Decisions"

// decisionLines are the decisions among records as Markdown, one item each:
// "- <date> — <text> (<whose call>)", with any further lines of its text
// indented under it. A decision crew migrate found no mark of whose call it
// was on has none.
func decisionLines(records []Record) []string {
	var out []string
	for _, r := range records {
		d := r.Decided()
		if d == nil {
			continue
		}
		text := d.Text
		if d.Call != "" {
			text += " (" + d.Call + ")"
		}
		lines := strings.Split(text, "\n")
		out = append(out, "- "+r.At.Local().Format("2006-01-02")+" — "+lines[0])
		for _, l := range lines[1:] {
			out = append(out, strings.TrimRight("  "+l, " "))
		}
	}
	return out
}

// withDecisions is the task file's lines with its recorded decisions under
// Decisions (withRecorded).
func withDecisions(t Task, ls []string) []string {
	records, unread := t.Records()
	items := decisionLines(records)
	if unread != nil {
		items = []string{"crew can't read the decisions recorded: " + unread.Error()}
	}
	return withRecorded(ls, decisionsHeading, items, typedNote(unread, "decisions crew counts (crew decide records one)"))
}
