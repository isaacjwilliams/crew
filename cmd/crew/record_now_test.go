package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestNowRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"now":{"line":""}`: "a now record needs its line",
	})
}

// recordNow records a line on what the task's worker is doing at the time
// given, as crew now does.
func recordNow(t *testing.T, task Task, line string, at time.Time) {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord("crew now", records)
	r.At, r.Payload = at, &NowLine{Line: line}
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
}

// The latest line stands until the task's status changes. A line and a change
// made in the same second go by their order in the file, and a driven task's
// always do.
func TestCurrentNowLineIsTheLatestSinceTheStatusChanged(t *testing.T) {
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	line := func(text string, at time.Time) Record {
		return Record{At: at, Payload: &NowLine{Line: text}}
	}
	change := Record{ID: "s", At: at, Payload: &StatusChanged{To: PROpen}}
	working := Record{ID: "a", At: at, Payload: &Stepped{Step: "implementing", Move: "dispatch"}}
	exhaling := Record{ID: "b", At: at.Add(5 * time.Minute), Payload: &Stepped{Step: "exhaling", Move: "Implemented"}}
	handedOver := Record{ID: "c", At: at.Add(5 * time.Minute), Payload: &Stepped{Step: "with-user", Move: "HandedOver"}}
	clockSetBack := Record{ID: "d", At: at.Add(-50 * time.Minute), Payload: &Stepped{Step: "answering", Move: "Comments"}}
	for _, c := range []struct {
		name    string
		records []Record
		want    string
	}{
		{"no line", []Record{change}, ""},
		{"two lines", []Record{line("first", at), line("second", at.Add(time.Minute))}, "second"},
		{"a later line merged in first", []Record{line("second", at.Add(time.Minute)), line("first", at)}, "second"},
		{"a line, then a change", []Record{line("running the gates", at.Add(-time.Minute)), change}, ""},
		{"a change, then a line", []Record{change, line("answering round 2", at.Add(time.Minute))}, "answering round 2"},
		{"a change, then a line in the same second", []Record{change, line("answering round 2", at)}, "answering round 2"},
		{"a line, then a driven task's hand-over", []Record{working, line("running the gates", at.Add(time.Minute)), handedOver}, ""},
		{"a line, then a driven task's move to a step of the same status", []Record{working, line("running the gates", at.Add(time.Minute)), exhaling}, "running the gates"},
		{"a line, then a change, then a driven task's on a clock set back", []Record{line("running the gates", at.Add(-time.Minute)), change, clockSetBack}, ""},
		{"a line, then a driven task's hand-over on a clock set back", []Record{working, line("running the gates", at.Add(time.Hour)), handedOver}, ""},
		{"a driven task's hand-over, then a line on a clock set back", []Record{working, handedOver, line("waiting for CI", at)}, "waiting for CI"},
		{"a driven task's hand-over, then a line", []Record{working, handedOver, line("waiting for CI", at.Add(6*time.Minute))}, "waiting for CI"},
	} {
		r, ok := currentNowLine(c.records)
		got := ""
		if ok {
			got = r.NowLine().Line
		}
		if got != c.want {
			t.Errorf("%s: the current line is %q, want %q", c.name, got, c.want)
		}
	}
}

// crew show lists every line the worker recorded, oldest first, each with
// when, under ## Now before the Log.
func TestTaskWithRecordsNowLines(t *testing.T) {
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.Local)
	file := "# A\n\n## Log\n- x\n"
	task := learnTask(t, file)
	if got, _ := taskWithRecords(task.Path); got != file {
		t.Errorf("taskWithRecords with no lines = %q; want the file as it is", got)
	}
	recordNow(t, task, "timing master again for a fair comparison", at.Add(4*time.Minute))
	recordNow(t, task, "running the gates on a59f8f5", at)
	want := "# A\n\n## Now\n" +
		"- running the gates on a59f8f5 (2026-12-02 10:00 by crew now)\n" +
		"- timing master again for a fair comparison (2026-12-02 10:04 by crew now)\n\n" +
		"## Log\n- x\n"
	if got, err := taskWithRecords(task.Path); err != nil || got != want {
		t.Errorf("taskWithRecords =\n%s\nwant\n%s", got, want)
	}

	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	want = "## Now\ncrew can't read what the worker said it was doing: 001-a.records.jsonl:1: not a record crew can read"
	if got, _ := taskWithRecords(task.Path); !strings.Contains(got, want) {
		t.Errorf("taskWithRecords with an unreadable records file =\n%s\nwant it to hold\n%s", got, want)
	}
}
