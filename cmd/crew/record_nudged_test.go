package main

import (
	"testing"
	"time"
)

func TestNudgedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"nudged":{"resumed":true}`: "a nudged record that resumed the worker needs the head of its branch",
	})
}

// recordAt adds a record holding payload to the task, made at the minute
// given, as a record merged in from another clone may be.
func recordAt(t *testing.T, task Task, minute int, payload Payload) {
	t.Helper()
	add(t, task, Record{At: time.Date(2026, 11, 24, 16, minute, 0, 0, time.UTC), Payload: payload})
}

// A merge of two clones' records may put a later one first in the file, so the
// nudge readers go by when each record was made.
func TestNudgeReadersGoByTime(t *testing.T) {
	resumed := learnTask(t, "## Log\n")
	recordAt(t, resumed, 30, &Nudged{Head: "aaa1111", Resumed: true})
	recordAt(t, resumed, 20, &StatusChanged{To: AddressingFeedback})
	if again, err := resumed.NudgedWithoutProgress("aaa1111"); err != nil || !again {
		t.Errorf("NudgedWithoutProgress after a change of status made before the nudge = %v, %v; want true", again, err)
	}

	asked := learnTask(t, "## Log\n")
	recordAt(t, asked, 30, &Nudged{Head: "aaa1111"})
	recordAt(t, asked, 20, &StatusChanged{To: AddressingFeedback})
	recordAt(t, asked, 25, &FollowedUp{})
	if by, err := asked.WorkerMovedOn("aaa1111"); err != nil || by != "" {
		t.Errorf("WorkerMovedOn after a change of status and a followup made before the question = %q, %v; want none", by, err)
	}
}

// When the branch isn't in the repo, crew settle knows no head, so it finds no
// new commit.
func TestWorkerMovedOnWithNoKnownHead(t *testing.T) {
	task := learnTask(t, "## Log\n")
	add(t, task, Record{Payload: &Nudged{Head: "aaa1111"}})
	if by, err := task.WorkerMovedOn(""); err != nil || by != "" {
		t.Errorf("WorkerMovedOn with no known head = %q, %v; want none", by, err)
	}
}

// A note that waits for a call hasn't reached the worker. Once a call has taken
// it in, it has.
func TestWorkerMovedOnOnlyOnceItsNoteArrives(t *testing.T) {
	task := learnTask(t, "## Log\n")
	recordAt(t, task, 10, &Nudged{})
	recordAt(t, task, 20, &FollowedUp{Note: "Go on."})
	if by, err := task.WorkerMovedOn(""); err != nil || by != "" {
		t.Errorf("WorkerMovedOn while a note waits = %q, %v; want none", by, err)
	}
	records := recordsAfter(t, task, 0)
	step := newRecord("test", records)
	step.Payload = &Stepped{Step: "implementing", Move: "dispatch"}
	call := newRecord("test", append(records, step))
	call.Payload = &Called{Step: step.ID, Session: "s1", Host: "tower"}
	if err := task.AddRecords(step, call); err != nil {
		t.Fatal(err)
	}
	recordAt(t, task, 30, &FollowedUp{Delivers: records[1].ID, Call: call.ID})
	if by, err := task.WorkerMovedOn(""); err != nil || by != "a followup to its worker" {
		t.Errorf("WorkerMovedOn once a call took the note in = %q, %v; want a followup", by, err)
	}
}
