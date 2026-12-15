package main

import (
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestCalledRecordRefusals(t *testing.T) {
	const missing = "a called record needs its step, its role, its session, its model and its host"
	checkPayloadRefusals(t, map[string]string{
		`"called":{"step":"","role":"implementer","session":"s1","fresh":true,"worker":true,"model":"opus","host":"tower"}`:                missing,
		`"called":{"step":"aaaaaaaa","role":"","session":"s1","fresh":true,"worker":true,"model":"opus","host":"tower"}`:                   missing,
		`"called":{"step":"aaaaaaaa","role":"implementer","session":"","fresh":true,"worker":true,"model":"opus","host":"tower"}`:          missing,
		`"called":{"step":"aaaaaaaa","role":"implementer","session":"s1","fresh":true,"worker":true,"model":"","host":"tower"}`:            missing,
		`"called":{"step":"aaaaaaaa","role":"implementer","session":"s1","fresh":true,"worker":true,"model":"opus","host":""}`:             missing,
		`"called":{"step":"aaaaaaaa","role":"casual-observer","session":"s1","fresh":false,"worker":false,"model":"light","host":"tower"}`: "a called record resumes only the worker session: a side call's is always fresh",
		`"called":{"step":"aaaaaaaa","role":"implementer","session":"s1","fresh":true,"worker":true,"model":"opus","host":"tower"}`:        "it names aaaaaaaa, which no line adds as a step",
	})
}

// Each call a step made is a called record naming the step's stepped record,
// with its session, its model, its host and whether the session was fresh.
func TestTheCalledRecordsNamingAStepAreTheCallsItMade(t *testing.T) {
	task := learnTask(t, "## Log\n")
	implementing := add(t, task, Record{Payload: stepped(t, worker.Implementing{}, "dispatch")})
	first := Called{Step: implementing.ID, Role: agent.Implementer, Session: "7f3a", Fresh: true, Worker: true, Model: "opus", Host: "tower"}
	again := Called{Step: implementing.ID, Role: agent.Implementer, Session: "7f3a", Worker: true, Model: "opus", Host: "tower"}
	add(t, task, Record{Payload: &first})
	add(t, task, Record{Payload: &again})
	observing := add(t, task, Record{Payload: stepped(t, worker.Observing{}, "Under")})
	add(t, task, Record{Payload: &Called{Step: observing.ID, Role: agent.Observer, Session: "a91c", Fresh: true, Model: agent.Light, Host: "laptop"}})

	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	var calls []Called
	for _, r := range records {
		if c := r.Called(); c != nil && c.Step == implementing.ID {
			calls = append(calls, *c)
		}
	}
	if want := []Called{first, again}; !slices.Equal(calls, want) {
		t.Errorf("implementing made the calls\n%+v\nwant\n%+v", calls, want)
	}
}
