package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Decided, a decided record, is a decision about a task, made on the day of its
// record, and whose call it was. crew decide writes it. crew doesn't decide
// from it yet: hand-over and the automated review still read the lines typed
// under Decisions.
type Decided struct {
	Text string `json:"text"`
	Call string `json:"call"` // one of decisionCalls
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
	if !slices.Contains(decisionCalls, d.Call) {
		return fmt.Errorf("a decided record's call is %s, not %q", orList(decisionCalls), d.Call)
	}
	return nil
}

const decisionsHeading = "## Decisions"

// decisionLines are the decisions among records as Markdown, one item each:
// "- <date> — <text> (<whose call>)", with any further lines of its text
// indented under it.
func decisionLines(records []Record) []string {
	var out []string
	for _, r := range records {
		d := r.Decided()
		if d == nil {
			continue
		}
		lines := strings.Split(d.Text+" ("+d.Call+")", "\n")
		out = append(out, "- "+r.At.Local().Format("2006-01-02")+" — "+lines[0])
		for _, l := range lines[1:] {
			out = append(out, strings.TrimRight("  "+l, " "))
		}
	}
	return out
}

// withDecisions is the task file's lines with its recorded decisions after
// what's typed under Decisions, saying crew doesn't count them yet: hand-over
// and the automated review still read the typed lines alone. When crew can't
// read the records, the section says why. A project not yet migrated has no
// decisions recorded.
func withDecisions(t Task, ls []string) []string {
	records, unread := t.Records()
	lines := decisionLines(records)
	if errors.Is(unread, errNotMigrated) || (unread == nil && len(lines) == 0) {
		return ls
	}
	ls, _, end := placeSection(ls, decisionsHeading)
	if unread != nil {
		lines = []string{"crew can't read the decisions recorded: " + unread.Error()}
	} else {
		lines = slices.Insert(lines, 0, "", "Recorded with crew decide, which crew doesn't count yet:")
	}
	return slices.Concat(trimBlankEnd(ls[:end]), lines, []string{""}, ls[end:])
}
