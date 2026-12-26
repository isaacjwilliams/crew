package main

import (
	"testing"
	"time"
)

func TestCIRerunRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"ci_rerun":{"run":0,"head":"abc"}`: "a ci_rerun record needs its run",
		`"ci_rerun":{"run":7}`:              "a ci_rerun record needs the commit its run is on (head)",
	})
}

// Each run has a request of its own, and what GitHub lists is known only once a
// record says so.
func TestRerunOf(t *testing.T) {
	asked := time.Date(2026, 12, 25, 7, 0, 0, 0, time.UTC)
	found := asked.Add(time.Hour)
	records := []Record{
		{At: asked, Payload: &CIRerun{Run: 7}},
		{At: asked, Payload: &CIRerun{Run: 8}},
		{At: found, Payload: &CIRerun{Run: 7, Unlisted: true}},
	}
	for run, want := range map[int]struct {
		asked    bool
		unlisted time.Time
	}{7: {true, found}, 8: {true, time.Time{}}, 9: {}} {
		if asked, unlisted := rerunOf(records, run); asked != want.asked || !unlisted.Equal(want.unlisted) {
			t.Errorf("rerunOf gave %v and %v for run %d, want %v and %v", asked, unlisted, run, want.asked, want.unlisted)
		}
	}
}

// Each commit's runs are listed by its own full SHA, once crew has asked for a
// rerun there.
func TestRerunHead(t *testing.T) {
	records := []Record{{Payload: &CIRerun{Run: 7, Head: "aaa111"}}, {Payload: &CIRerun{Run: 8, Head: "bbb222"}}}
	for commit, want := range map[string]string{"aaa": "aaa111", "bbb": "bbb222", "ccc": ""} {
		if got := rerunHead(records, commit); got != want {
			t.Errorf("rerunHead gave %q for %s, want %q", got, commit, want)
		}
	}
}
