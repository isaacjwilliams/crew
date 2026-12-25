package main

import (
	"fmt"
	"slices"
)

// StatusChanged, a status record, says a task's status changed to To.
// Task.SetStatus writes one, under the name of the command that made the change.
// A change made by a step has none: once a driver runs a task, its status history
// (StatusHistory) comes from its steps as well as from these. crew migrate made
// the records of a task older than them from its Log.
type StatusChanged struct {
	To Status `json:"to"`
}

func init() {
	registerPayload("status", &StatusChanged{})
	registerView(statusHistoryHeading, withStatusHistory)
}

func (r Record) StatusChanged() *StatusChanged { p, _ := r.Payload.(*StatusChanged); return p }

func (s *StatusChanged) check() error {
	if !slices.Contains(taskStatuses, s.To) {
		return fmt.Errorf("a status record needs a task's status, not %q", s.To)
	}
	return nil
}

// lastChange is the newest change in a task's status history (StatusHistory)
// to a status that picks, if there is one.
func lastChange(history []Record, picks func(Status) bool) (Record, bool) {
	return newest(history, func(r Record) bool { return picks(r.StatusChanged().To) })
}
