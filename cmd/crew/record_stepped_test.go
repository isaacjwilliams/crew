package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestSteppedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"stepped":{"step":"","move":"Implemented"}`:                        "a stepped record needs its step and its move",
		`"stepped":{"step":"exhaling","move":""}`:                           "a stepped record needs its step and its move",
		`"stepped":{"step":"waiting","move":"Implemented"}`:                 `no step is named "waiting"`,
		`"stepped":{"step":"reviewing","move":"Opened","data":{"round":1}}`: `step reviewing: json: unknown field "round"`,
	})
}

// The step a task is in is its newest stepped record's, with the step's data
// and the step it goes back to, and it's been there since that record's time.
func TestTheNewestSteppedRecordIsTheStepTheTaskIsIn(t *testing.T) {
	task := learnTask(t, "## Log\n")
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	add(t, task, Record{At: at, Payload: stepped(t, worker.Implementing{}, "dispatch")})
	blocked := worker.Blocked{Question: "q1", Then: worker.Resolving{Then: worker.Reviewing{Review: 2}}}
	add(t, task, Record{At: at.Add(time.Hour), Payload: stepped(t, blocked, "Asked")})

	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	newest := records[len(records)-1]
	step, err := newest.Stepped().Load()
	if err != nil || !reflect.DeepEqual(step, blocked) {
		t.Errorf("the task is in %#v, %v; want %#v", step, err, blocked)
	}
	if !newest.At.Equal(at.Add(time.Hour)) {
		t.Errorf("it's been there since %v, want %v", newest.At, at.Add(time.Hour))
	}
}

// stepped is the record of a move into s.
func stepped(t *testing.T, s worker.Step, move string) *Stepped {
	t.Helper()
	data, err := worker.Data(s)
	if err != nil {
		t.Fatal(err)
	}
	return &Stepped{Step: s.Name(), Move: move, Data: data}
}
