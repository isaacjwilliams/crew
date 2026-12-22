package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestSteppedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"stepped":{"step":"","move":"Implemented"}`: "a stepped record needs its step and its move",
		`"stepped":{"step":"exhaling","move":""}`:    "a stepped record needs its step and its move",
	})
}

// stepsCrewLacks are stepped records of steps this crew can't load, by what
// Load says of each.
var stepsCrewLacks = map[string]Stepped{
	`no step is named "waiting"`:                  {Step: "waiting", Move: "Implemented"},
	`step reviewing: json: unknown field "round"`: {Step: "reviewing", Move: "Opened", Data: json.RawMessage(`{"review":1,"round":1}`)},
	`step resolving: no step is named "waiting"`:  {Step: "resolving", Move: "Conflicted", Data: json.RawMessage(`{"then":{"step":"waiting"}}`)},
}

// crew writes no stepped record it couldn't go on from.
func TestWritingASteppedRecordRefusals(t *testing.T) {
	cases := map[string]Stepped{`no move is named "Raised"`: {Step: "observing", Move: "Raised"}}
	for want, s := range stepsCrewLacks {
		cases[want] = s
	}
	for want, s := range cases {
		task := learnTask(t, "## Log\n")
		n := newRecord("test", nil)
		n.Payload = &s
		if err := task.AddRecords(n); err == nil || err.Error() != want {
			t.Errorf("writing %+v = %v, want %s", s, err, want)
		}
		if records, err := task.Records(); err != nil || len(records) != 0 {
			t.Errorf("after refusing %+v the task has the records %v, %v; want none", s, records, err)
		}
	}
}

// writtenBefore puts a stepped record on the task's file as an earlier or a
// newer crew wrote it: this one may refuse to.
func writtenBefore(t *testing.T, task Task, s Stepped) Record {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord("test", records)
	r.Payload = &s
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(task.RecordsPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		t.Fatal(err)
	}
	return r
}

// crew show and crew status say why a task can go no further, and stop saying
// so once a step crew has is on record. A step the task has left is no trouble.
func TestShowAndStatusSayWhenCrewCantLoadATasksStep(t *testing.T) {
	for says, s := range stepsCrewLacks {
		c, task := nowLedger(t)
		note := "crew can't load the step it's in: " + says
		shows := func(want bool) {
			t.Helper()
			text, _ := taskWithRecords(task.Path)
			if got := strings.Contains(text, "## Step\n001-task goes no further: "+note+"\n"); got != want {
				t.Errorf("crew show says so: %v, want %v, in\n%s", got, want, text)
			}
			if row := rowText(t, reportOn(c), "001-task"); strings.Contains(row, note) != want {
				t.Errorf("001's row = %q, want %q in it: %v", row, note, want)
			}
		}
		writtenBefore(t, task, s)
		shows(true)
		add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
		shows(false)
	}
}

// A stepped record gives back the step it was written for, with the step that
// one goes back to.
func TestASteppedRecordLoadsTheStepItWasWrittenFor(t *testing.T) {
	want := worker.Blocked{Question: "q1", Then: worker.Resolving{Then: worker.Reviewing{Review: 2}}}
	data, err := worker.Data(want)
	if err != nil {
		t.Fatal(err)
	}
	task := learnTask(t, "## Log\n")
	add(t, task, Record{Payload: &Stepped{Step: want.Name(), Move: "Asked", Data: data}})

	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := records[0].Stepped().Load(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the record loads as %#v, %v; want %#v", got, err, want)
	}
}
