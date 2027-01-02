package main

import "testing"

// crew catch-up's caller learns from what it returns which round it recorded, if any.
func TestCatchUpReturnsTheRoundItRecorded(t *testing.T) {
	h := newRoundsHistory(t)
	h.pr.Mergeable = "CONFLICTING"
	catchUp := func(wantExit int) *Round {
		t.Helper()
		round, err := h.catchUp(h.projectOf(t, h.task), h.task)
		h.unlock()
		if exitCode(err) != wantExit {
			t.Fatalf("catchUp gave %v, want exit %d", err, wantExit)
		}
		return round
	}

	want := BaseConflict{Base: "main", At: h.originMain(t)}
	if got := catchUp(0); got == nil || got.Number != 1 || got.Conflict != want {
		t.Errorf("for a new conflict catchUp returned %+v, want round 1 on %+v", got, want)
	}
	if got := catchUp(3); got != nil {
		t.Errorf("for a conflict reported already catchUp returned %+v, want no round", got)
	}
}
