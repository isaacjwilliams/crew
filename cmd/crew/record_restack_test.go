package main

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestRestackRecordRefusals(t *testing.T) {
	fields := []string{"reason", "branch", "from", "base", "cut", "onto", "new_base"}
	cases := map[string]string{}
	for _, blank := range fields {
		var kv []string
		for _, f := range fields {
			if f != blank {
				kv = append(kv, fmt.Sprintf("%q:%q", f, f+"-value"))
			}
		}
		cases[`"restack":{`+strings.Join(kv, ",")+`}`] = "a restack record needs its reason, its branch, the bases it moves from and to, and the commits it moves from and onto"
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

// A rebase that put the branch on its new base settles the last base the task was given
// before it, if that's still to be followed.
func TestWhatEndsARestack(t *testing.T) {
	const given, restack, next = "aaaaaaaa", "bbbbbbbb", "cccccccc"
	since := func(id string, p Payload) Record {
		return Record{ID: id, By: "crew test", At: localTime(t, "2026-12-24 10:00"), Payload: p}
	}
	base := since(given, &BaseGiven{From: "agent/a", To: "agent/b", Start: "s"})
	rebase := since(restack, &Restack{Reason: "r", Branch: "agent/task", From: "agent/a", Base: "s", Cut: "s", Onto: "o", NewBase: "agent/b"})
	ended, followed := &RestackEnded{Restack: restack, Pushed: true}, &BaseFollowed{Given: given}
	for _, c := range []struct {
		name      string
		records   []Record
		branch    string
		onNewBase bool
		want      []Payload
	}{
		{"on the given base", []Record{base, rebase}, "agent/task", true, []Payload{followed, ended}},
		{"not on its new base", []Record{base, rebase}, "agent/task", false, []Payload{ended}},
		{"with no base given", []Record{rebase}, "agent/task", true, []Payload{ended}},
		{"with that base settled already", []Record{base, since(next, followed), rebase}, "agent/task", true, []Payload{ended}},
		{"with another base given since", []Record{base, rebase, since(next, &BaseGiven{From: "agent/b", To: "main", Start: "o"})}, "agent/task", true, []Payload{followed, ended}},
		{"with its first base given since", []Record{rebase, base}, "agent/task", true, []Payload{ended}},
		{"with the task on another branch now", []Record{base, rebase}, "agent/another", true, []Payload{ended}},
	} {
		task := learnTask(t, "---\nbranch: "+c.branch+"\n---\n")
		if err := task.AddRecords(c.records...); err != nil {
			t.Fatal(err)
		}
		got, err := task.endOfRestack(rebase, RestackEnded{Pushed: true}, c.onNewBase)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: it ends with %+v, %v; want %+v", c.name, got, err, c.want)
		}
	}
}
