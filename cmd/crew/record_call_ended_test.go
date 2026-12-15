package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestCallEndedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"call_ended":{"call":"","outcome":"returned","turns":3,"usage":{"models":null,"context":0}}`:                    "a call_ended record needs its call",
		`"call_ended":{"call":"aaaaaaaa","outcome":"crashed","turns":3,"usage":{"models":null,"context":0}}`:             "'crashed' isn't how a call ends: give one of returned, refused, cut_short, failed, timed_out or stopped",
		`"call_ended":{"call":"aaaaaaaa","outcome":"refused","turns":3,"usage":{"models":null,"context":0},"result":{}}`: "a call_ended record keeps a result only for a call that returned, not for one refused",
		`"call_ended":{"call":"aaaaaaaa","outcome":"returned","turns":3,"usage":{"models":null,"context":0}}`:            "it ends aaaaaaaa, which no line adds as a call",
	})
}

// A call_ended record names its call, and says how it ended and what it cost,
// each model's spend apart.
func TestACallEndedRecordSaysHowItsCallEndedAndWhatItCost(t *testing.T) {
	task := learnTask(t, "## Log\n")
	step := add(t, task, Record{Payload: stepped(t, worker.Exhaling{}, "Implemented")})
	call := add(t, task, Record{Payload: &Called{Step: step.ID, Role: agent.Implementer, Session: "7f3a", Worker: true, Model: "opus", Host: "tower"}})
	usage := agent.Usage{Context: 131000, Models: map[string]agent.Spend{
		"claude-opus-4-1":   {Input: 12, CacheWrite: 4000, CacheRead: 90000, Output: 2100, Dollars: 0.58},
		"claude-sonnet-4-5": {Input: 30, CacheRead: 8000, Output: 900, Dollars: 0.03},
	}}
	want := CallEnded{Call: call.ID, Outcome: callReturned, Turns: 9, Usage: usage, Exited: true, Result: json.RawMessage(`{"raised":2,"taken":1}`)}
	add(t, task, Record{Payload: &want})

	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	got := records[len(records)-1].CallEnded()
	if got == nil || !reflect.DeepEqual(*got, want) {
		t.Errorf("the call ended %+v, want %+v", got, want)
	}
}
