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
	byID := map[string]Record{
		"n1": {ID: "n1", Payload: &FollowedUp{Note: "Go on."}},
		"c1": {ID: "c1", Payload: &Called{Worker: true}},
		"c2": {ID: "c2", Payload: &Called{}},
	}
	for call, want := range map[string]string{
		"c1": "",
		"c2": "it says a note went to c2, which isn't a call of the worker's",
		"n1": "it says a note went to n1, which isn't a call of the worker's",
	} {
		var got string
		if err := (&FollowedUp{Delivers: "n1", Call: call}).checkAmong(byID); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("a note taken in by %s gives %q, want %q", call, got, want)
		}
	}
}
