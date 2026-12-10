package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Split, a split record, says a task was split into smaller tasks, its pieces,
// listed in the order they build on each other. crew split writes it in the
// split task's records, when it moves what waited on the task onto the pieces,
// and crew show lists it under Split into, so whoever reads the task finds
// where its work went.
type Split struct {
	Pieces []string `json:"pieces"` // the pieces' task IDs, in the split task's project
}

func init() {
	registerPayload("split", &Split{})
	registerView(splitHeading, withSplits)
}

func (r Record) Split() *Split { p, _ := r.Payload.(*Split); return p }

func (s *Split) check() error {
	if len(s.Pieces) < 2 {
		return errors.New("a split record needs two pieces or more")
	}
	return nil
}

const splitHeading = "## Split into"

// withSplits is the task file's lines with each split crew split recorded,
// oldest first, under Split into. A task that stays its own first piece can
// be split again, so there may be more than one. The other views say when the
// records can't be read.
func withSplits(t Task, ls []string) []string {
	records, _ := t.Records()
	splits := slices.DeleteFunc(records, func(r Record) bool { return r.Split() == nil })
	// A merge of two clones' records may put a later split first.
	slices.SortStableFunc(splits, func(a, b Record) int { return a.At.Compare(b.At) })
	var lines []string
	for _, r := range splits {
		lines = append(lines, fmt.Sprintf("- %s (%s)", strings.Join(r.Split().Pieces, ", "), stamp(r)))
	}
	return withRecorded(ls, splitHeading, lines, "")
}
