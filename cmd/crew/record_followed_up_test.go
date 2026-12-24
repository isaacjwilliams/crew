package main

import "testing"

func TestFollowedUpRecordRefusals(t *testing.T) {
	const half = "a followed_up record names both a note and the call that took it in, or neither"
	checkPayloadRefusals(t, map[string]string{
		`"followed_up":{"delivers":"aaaaaaaa"}`:                                   half,
		`"followed_up":{"call":"aaaaaaaa"}`:                                       half,
		`"followed_up":{"note":"Go on.","delivers":"aaaaaaaa","call":"aaaaaaaa"}`: "a followed_up record holds a note that waits, or names one a call took in, not both",
		`"followed_up":{"delivers":"aaaaaaaa","call":"aaaaaaaa"}`:                 "it delivers aaaaaaaa, which no line adds as a note",
	})
}

// The call that took a note in is checked against the records too.
func TestANoteReachesOnlyACall(t *testing.T) {
	note := Record{ID: "aaaaaaaa", Payload: &FollowedUp{Note: "Go on."}}
	reached := &FollowedUp{Delivers: "aaaaaaaa", Call: "aaaaaaaa"}
	err := reached.checkAmong(map[string]Record{note.ID: note})
	if want := "it says a note reached aaaaaaaa, which isn't a call"; err == nil || err.Error() != want {
		t.Errorf("a note said to reach a note gives %v, want %q", err, want)
	}
}
