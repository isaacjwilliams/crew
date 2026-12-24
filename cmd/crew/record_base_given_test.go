package main

import (
	"testing"
)

func TestBaseGivenRecordRefusals(t *testing.T) {
	const refusal = "a base_given record needs another base than the task had, and the commit its own work starts at"
	const starts = "a base_followed record has the commit the task's own work started at when a call was sent, and only then"
	checkPayloadRefusals(t, map[string]string{
		`"base_given":{"from":"agent/a","to":"main"}`:                           refusal,
		`"base_given":{"from":"main","to":"main","start":"1111111"}`:            refusal,
		`"base_followed":{"given":"aaaaaaaa","by_call":true}`:                   starts,
		`"base_followed":{"given":"aaaaaaaa","start":"1111111"}`:                starts,
		`"base_followed":{"given":"aaaaaaaa","stopped":true}`:                   "a base_followed record says crew's rebase stopped only when a call was sent",
		`"base_followed":{"given":""}`:                                          "a base_followed record needs its base_given",
		`"base_followed":{"given":"aaaaaaaa","by_call":true,"start":"1111111"}`: "it follows aaaaaaaa, which no line adds as a given base",
	})
}

// crew set records another base only once the task has a branch, whose commits
// the base may lack: crew dispatch cuts a draft's from the base it has then.
func TestCrewSetRecordsABaseGivenToABranch(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	start := task.Get("base_sha")
	given := func() (bases []BaseGiven) {
		for _, i := range items(recordsAfter(t, task, 0), kindBaseGiven) {
			if i.By != "crew set" {
				t.Errorf("%s recorded the base, want crew set", i.By)
			}
			bases = append(bases, *i.BaseGiven())
		}
		return bases
	}
	f.giveBase(t, task, parentBranch) // the one it has
	f.set(t, task, "base_sha", "")
	f.giveBase(t, task, "release")
	if bases := given(); bases != nil {
		t.Fatalf("crew recorded %+v, want no base given", bases)
	}
	f.set(t, task, "base_sha", start)
	f.giveBase(t, task, "main")
	if bases := given(); len(bases) != 1 || bases[0] != (BaseGiven{From: "release", To: "main", Start: start}) {
		t.Errorf("crew recorded %+v, want the move from release to main at %s", bases, start)
	}
	if task.Base() != "main" {
		t.Errorf("the task's base is %s, want main", task.Base())
	}
}
