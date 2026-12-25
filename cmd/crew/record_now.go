package main

import (
	"errors"
	"fmt"
	"slices"
	"time"
)

// NowLine, a now record, is a worker's own line saying what it's doing on its
// task now, or what it waits for. crew now writes it, and the last one stands.
// It's a best-effort aid for the user, so crew decides nothing from it: only
// crew status and crew show read it.
type NowLine struct {
	Line string `json:"line"`
}

func init() {
	registerPayload("now", &NowLine{})
	registerView(nowLinesHeading, withNowLines)
}

func (r Record) NowLine() *NowLine { p, _ := r.Payload.(*NowLine); return p }

// check refuses only an empty line. crew now refuses a line over nowLineCap
// too, but a cap checked here would hold on every read as well, so lowering it
// would leave each task with a longer line unreadable.
func (n *NowLine) check() error {
	if n.Line == "" {
		return errors.New("a now record needs its line")
	}
	return nil
}

func nowLine(r Record) bool { return r.NowLine() != nil }

// currentNowLine is the line a task's worker last recorded, unless the task's
// status changed after it: a line from an earlier stage would be out of date.
func currentNowLine(records []Record) (Record, bool) {
	history := statusHistory(records)
	// By its ID, since a driven task's change is made by a step's record.
	changesStatus := func(r Record) bool {
		return slices.ContainsFunc(history, func(change Record) bool { return change.ID == r.ID })
	}
	said := slices.DeleteFunc(slices.Clone(records), func(r Record) bool { return !nowLine(r) && !changesStatus(r) })
	if len(said) == 0 {
		return Record{}, false
	}
	// A merge of two clones' records may put a later one first. A driven task's
	// go by the lines of the file even so, as its history does (statusesAndSteps),
	// since a clock may be wrong.
	if !isDriven(records) {
		slices.SortStableFunc(said, func(a, b Record) int { return a.At.Compare(b.At) })
	}
	last := said[len(said)-1]
	return last, nowLine(last)
}

// nowNote is a note on what the task's worker said it's doing, with how long
// ago it said it. The live view shows it in the strip under the table, not on
// the task's row. A task whose records crew can't read has none: its other
// notes say why. Checking the status first only saves reading the records: a
// task not in flight got there by a status change, so currentNowLine would
// drop its line anyway.
func nowNote(t Task) []wording {
	if !t.Status().InFlight() {
		return nil
	}
	records, err := t.Records()
	if err != nil {
		return nil
	}
	r, ok := currentNowLine(records)
	if !ok {
		return nil
	}
	return []wording{stripOnly(fmt.Sprintf("now: %s (%s)", r.NowLine().Line, ago(time.Since(r.At))))}
}

const nowLinesHeading = "## Now"

// withNowLines lists every line the task's worker recorded, oldest first, each
// with when, under ## Now, just before the Log. When crew can't read the
// records, the section says why. A task with no line has no section.
func withNowLines(t Task, ls []string) []string {
	records, unread := t.Records()
	var lines []string
	switch {
	case errors.Is(unread, errNotMigrated):
		return ls
	case unread != nil:
		lines = []string{"crew can't read what the worker said it was doing: " + unread.Error()}
	}
	said := slices.DeleteFunc(records, func(r Record) bool { return !nowLine(r) })
	// A merge of two clones' records may put a later line first.
	slices.SortStableFunc(said, func(a, b Record) int { return a.At.Compare(b.At) })
	for _, r := range said {
		lines = append(lines, fmt.Sprintf("- %s (%s)", r.NowLine().Line, stamp(r)))
	}
	return withRecorded(ls, nowLinesHeading, lines, "")
}
