package main

import (
	"testing"
	"time"
)

// user-decisions gives the pr-review skill's briefing the user's recorded
// decisions alone, with their dates: not a lead's or a worker's, and not what's
// typed under Decisions.
func TestUserDecisionsListsTheUsersRecordedDecisions(t *testing.T) {
	r := newRecorder(t, ledgerFormat)
	for _, d := range [][2]string{{"lead", "Use Redis"}, {"user", "Keep the cache"}, {"worker", "Split the reader out"}, {"user", "Ship it\nbehind no flag"}} {
		if _, err := r.run(t, cmdDecide, testTask, d[0], d[1]); err != nil {
			t.Fatal(err)
		}
	}
	today := time.Now().Format("2006-01-02")
	want := "- " + today + " — Keep the cache (user)\n- " + today + " — Ship it\n  behind no flag (user)\n"
	if out, err := r.run(t, cmdUserDecisions, testTask); err != nil || out != want {
		t.Errorf("user-decisions = %q, %v; want %q", out, err, want)
	}
}

func TestUserDecisionsRefusesBeforeMigrate(t *testing.T) {
	refusesBeforeMigrate(t, "user-decisions", cmdUserDecisions)
}
