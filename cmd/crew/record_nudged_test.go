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
// NudgedWithoutProgress goes by when each record was made.
func TestNudgedWithoutProgressGoesByTime(t *testing.T) {
	resumed := learnTask(t, "## Log\n")
	recordAt(t, resumed, 30, &Nudged{Head: "aaa1111", Resumed: true})
	recordAt(t, resumed, 20, &StatusChanged{To: AddressingFeedback})
	if again, err := resumed.NudgedWithoutProgress("aaa1111"); err != nil || !again {
		t.Errorf("NudgedWithoutProgress after a change of status made before the nudge = %v, %v; want true", again, err)
	}
}
