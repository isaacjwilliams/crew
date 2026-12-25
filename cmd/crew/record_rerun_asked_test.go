package main

import (
	"testing"
	"time"
)

func TestRerunAskedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"rerun_asked":{"run":0}`: "a rerun_asked record needs its run",
	})
}

func TestRerunAskedIsWhenCrewAskedForThatRun(t *testing.T) {
	first := time.Date(2026, 12, 25, 7, 0, 0, 0, time.UTC)
	second := first.Add(time.Hour)
	records := []Record{
		{At: first, Payload: &RerunAsked{Run: 7}},
		{At: second, Payload: &RerunAsked{Run: 8}},
	}
	for run, want := range map[int]time.Time{7: first, 8: second, 9: {}} {
		if got := rerunAsked(records, run); !got.Equal(want) {
			t.Errorf("crew asked for a rerun of run %d at %v, want %v", run, got, want)
		}
	}
}
