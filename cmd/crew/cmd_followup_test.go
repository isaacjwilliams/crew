package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// crew followup hands the note to the task's driver, and --now asks for it at once.
func TestFollowupHandsTheNoteToTheDriver(t *testing.T) {
	step := worker.Implementing{}
	for flag, says := range map[string]string{
		"":      "the note waits for the next call of 001-task's worker: the task is stopped",
		"--now": "001-task is released, and goes on at implementing, with the note",
	} {
		t.Run(flag, func(t *testing.T) {
			f := newTestCrew(t, "git")
			recordSteps(t)
			task := f.taskAt(t, worker.Stop(step))
			args := []string{"followup", testTask, "--note", testNote}
			if flag != "" {
				args = append(args, flag)
			}
			wantSaid(t, crewPrints(t, f.Crew, args...), says)
			if ids := waitingNotes(recordsAfter(t, task, 0)); len(ids) != 1 {
				t.Errorf("%d notes wait for the worker's call, want 1", len(ids))
			}
		})
	}
}

// What crew followup did without a note, or with --fresh, crew does by itself.
func TestFollowupSaysWhatSendsRoundsAndStartsFreshSessions(t *testing.T) {
	for want, args := range map[string][]string{
		"crew followup only sends a note: crew tick sends a task's review rounds":            {testTask},
		"crew chooses when a worker starts a fresh session, so crew followup has no --fresh": {testTask, "--fresh", "--note", testNote},
		"usage: crew followup TASK [--now] --note TEXT":                                      {testTask, "--note", "Use", "the", "flag."},
	} {
		f := newTestCrew(t, "git")
		refuses(t, f, f.taskAt(t, worker.WithUser{}), want, append([]string{"followup"}, args...)...)
	}
}
