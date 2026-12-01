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
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord("test", records)
	r.At, r.Payload = time.Date(2026, 11, 24, 16, minute, 0, 0, time.UTC), payload
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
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
