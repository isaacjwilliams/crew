package main

import (
	"testing"
	"time"
)

func TestSplitRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"split":{"pieces":[]}`:        "a split record needs two pieces or more",
		`"split":{"pieces":["002-a"]}`: "a split record needs two pieces or more",
	})
}

// crew show lists each split of the task, oldest first, under Split into
// before the Log.
func TestTaskWithRecordsSplits(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 0, 0, 0, time.Local)
	task := learnTask(t, "# A\n\n## Log\n- x\n")
	add(t, task, Record{At: at.Add(time.Hour), Payload: &Split{Pieces: []string{"001-a", "003-c"}}})
	add(t, task, Record{At: at, Payload: &Split{Pieces: []string{"001-a", "002-b"}}})
	want := "# A\n\n## Split into\n" +
		"- 001-a, 002-b (2026-12-09 10:00 by test)\n" +
		"- 001-a, 003-c (2026-12-09 11:00 by test)\n\n" +
		"## Log\n- x\n"
	if got, err := taskWithRecords(task.Path); err != nil || got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}
}
