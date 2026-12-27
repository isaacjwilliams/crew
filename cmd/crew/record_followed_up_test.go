package main

import "testing"

func TestFollowedUpRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"followed_up":{"call":"aaaaaaaa"}`:                                       "a followed_up record that names a call needs its note",
		`"followed_up":{"delivers":"aaaaaaaa"}`:                                   "a followed_up record of a note taken in needs the call that took it in",
		`"followed_up":{"note":"Go on.","delivers":"aaaaaaaa","call":"aaaaaaaa"}`: "a followed_up record holds a note that waits, or names one a call took in, not both",
		`"followed_up":{"delivers":"aaaaaaaa","call":"aaaaaaaa"}`:                 "it delivers aaaaaaaa, which no line adds as a note",
	})
}

func TestANoteGoesOnlyToACallOfTheWorkers(t *testing.T) {
	byID := map[string]Record{"note": {Payload: &FollowedUp{Note: "Go on."}}, "side call": {Payload: &Called{}}}
	for id := range byID {
		err := (&FollowedUp{Delivers: "note", Call: id}).checkAmong(byID)
		if want := "it says a note went to " + id + ", which isn't a call of the worker's"; err == nil || err.Error() != want {
			t.Errorf("a note taken in by the %s gives %v, want %q", id, err, want)
		}
	}
}
