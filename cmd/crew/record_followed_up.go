package main

import (
	"errors"
	"fmt"
)

// FollowedUp, a followed_up record, says what crew sent the task's worker, or
// has to send it. It takes one of three forms:
//   - with no fields, a followup reached the worker: review rounds, a note from
//     the lead, or word that its last turn was cut short or ended mid-task.
//     crew followup writes it, under the name of the command that sent it, and
//     crew migrate wrote one for each followup a task's Log held before then;
//   - with a Note, that note waits for a call to take it in;
//   - with Delivers and Call, that call took in the note that waited.
//
// The driver writes the last two. A note waits until a record of the third form
// names it, even once the driver has sent it into a call.
type FollowedUp struct {
	Note     string `json:"note,omitempty"`     // the text of a note that waits
	Delivers string `json:"delivers,omitempty"` // the followed_up record of the note the call took in
	Call     string `json:"call,omitempty"`     // the called record of that call
}

// kindNote is a note that waits for a call to take it in.
const kindNote = "a note"

func init() { registerPayload("followed_up", &FollowedUp{}) }

func (r Record) FollowedUp() *FollowedUp { p, _ := r.Payload.(*FollowedUp); return p }

func (f *FollowedUp) check() error {
	if (f.Delivers == "") != (f.Call == "") {
		return errors.New("a followed_up record names both a note and the call that took it in, or neither")
	}
	if f.Note != "" && f.Delivers != "" {
		return errors.New("a followed_up record holds a note that waits, or names one a call took in, not both")
	}
	return nil
}

func (f *FollowedUp) checkAmong(byID map[string]Record) error {
	if f.Call != "" && byID[f.Call].Called() == nil {
		return fmt.Errorf("it says a note reached %s, which isn't a call", f.Call)
	}
	return nil
}

// waits says whether the record holds a note, for a call to take in.
func (f *FollowedUp) waits() bool { return f != nil && f.Note != "" }

func (f *FollowedUp) adds() string {
	if f.waits() {
		return kindNote
	}
	return ""
}

func (f *FollowedUp) names() link { return link{f.Delivers, kindNote, "delivers"} }

// recordFollowup records that a followup from the command by reached the
// worker.
func (t Task) recordFollowup(by string) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	r := newRecord(by, records)
	r.Payload = &FollowedUp{}
	return t.AddRecords(r)
}
