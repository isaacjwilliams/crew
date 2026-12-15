package main

import (
	"reflect"
	"testing"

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
