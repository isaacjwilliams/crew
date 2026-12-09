package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestRestackRecordRefusals(t *testing.T) {
	fields := []string{"reason", "branch", "from", "base", "cut", "onto", "new_base", "commit"}
	cases := map[string]string{}
	for _, blank := range fields {
		var kv []string
		for _, f := range fields {
			if f != blank {
				kv = append(kv, fmt.Sprintf("%q:%q", f, f+"-value"))
			}
		}
		cases[`"restack":{`+strings.Join(kv, ",")+`}`] = "a restack record needs its reason, its branch, the bases and the commits it moves from, onto and to"
	}
	checkPayloadRefusals(t, cases)
}

func TestRestackEndedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"restack_ended":{"restack":""}`:                                      "a restack_ended record needs its restack",
		`"restack_ended":{"restack":"aaaaaaaa","pushed":true,"refused":"no"}`: "a restack_ended record says the push went through or was refused, not both",
		`"restack_ended":{"restack":"aaaaaaaa","pushed":true}`:                "it ends aaaaaaaa, which no line adds as a restack",
	})
}

// A run of refusals counts the ticks since its first refusal, and starts over
// at a refusal after a push went through or onto another commit. A restack
// crew gave up says nothing about the push, so it neither ends a run nor
// starts one.
func TestRefusedPushesCountTicksFromTheFirstRefusalOntoACommit(t *testing.T) {
	var records []Record
	add := func(p Payload) string {
		r := newRecord("test", records)
		r.Payload = p
		records = append(records, r)
		return r.ID
	}
	restack := func(onto string) string { return add(&Restack{Onto: onto}) }
	refused := func(onto, said string) { add(&RestackEnded{Restack: restack(onto), Refused: said}) }
	tick := func() { add(&RestackTick{}) }
	check := func(when string, want refusedPush, wantOK bool) {
		t.Helper()
		if run, ok := refusedPushes(records); run != want || ok != wantOK {
			t.Errorf("%s: refusedPushes = %+v, %v; want %+v, %v", when, run, ok, want, wantOK)
		}
	}

	tick()
	check("with no refusal", refusedPush{}, false)
	refused("A", "hook said no")
	tick()
	add(&RestackEnded{Restack: restack("A")}) // given up
	tick()
	refused("A", "hook said no again")
	tick()
	check("after three ticks onto A", refusedPush{onto: "A", said: "hook said no again", ticks: 3}, true)
	refused("B", "B refused")
	tick()
	check("after a refusal onto B", refusedPush{onto: "B", said: "B refused", ticks: 1}, true)
	add(&RestackEnded{Restack: restack("B"), Pushed: true})
	tick()
	check("after a push went through", refusedPush{}, false)
	refused("B", "B refused once more")
	check("at a refusal after a push went through", refusedPush{onto: "B", said: "B refused once more"}, true)
}
