package main

import (
	"errors"
	"fmt"
)

// FollowedUp, a followed_up record, says what crew sent the task's worker, or
// has to send it. It takes one of three forms:
//   - with no fields, a followup reached the worker: review rounds, a note from
//     the lead, word that its last turn was cut short, or, from a crew that
//     still nudged, word that it ended mid-task.
//     It's for a --bg worker, which only tests still resume. crew migrate wrote
//     one for each followup a task's Log held before then;
//   - with a Note, that note waits for a call of the worker's to take it in. With
//     a Call as well, crew was about to send it into that one;
//   - with Delivers and Call, that call took in the note that waited.
//
// The driver writes the last two. A note waits until a record of the third form
// names it, whether or not it was sent into a call.
type FollowedUp struct {
	Note     string `json:"note,omitempty"`     // the text of a note that waits
	Delivers string `json:"delivers,omitempty"` // the followed_up record of the note the call took in
	Call     string `json:"call,omitempty"`     // the called record of the call crew was about to send it into, or that took it in
}

// kindNote is a note that waits for a call to take it in.
const kindNote = "a note"

func init() { registerPayload("followed_up", &FollowedUp{}) }

func (r Record) FollowedUp() *FollowedUp { p, _ := r.Payload.(*FollowedUp); return p }

func (f *FollowedUp) check() error {
	switch {
	case f.Note != "" && f.Delivers != "":
		return errors.New("a followed_up record holds a note that waits, or names one a call took in, not both")
	case f.Delivers != "" && f.Call == "":
		return errors.New("a followed_up record of a note taken in needs the call that took it in")
	case f.Call != "" && f.Note == "" && f.Delivers == "":
		return errors.New("a followed_up record that names a call needs its note")
	}
	return nil
}

// checkAmong refuses a side call: only the worker is told a note.
func (f *FollowedUp) checkAmong(byID map[string]Record) error {
	if f.Call == "" {
		return nil
	}
	if call := byID[f.Call].Called(); call == nil || !call.Worker {
		return fmt.Errorf("it says a note went to %s, which isn't a call of the worker's", f.Call)
	}
	return nil
}

// holdsNote says whether the record holds a note, whether or not a call has taken it
// in yet: another record says that.
func (f *FollowedUp) holdsNote() bool { return f != nil && f.Note != "" }

func (f *FollowedUp) adds() string {
	if f.holdsNote() {
		return kindNote
	}
	return ""
}

func (f *FollowedUp) names() link { return link{f.Delivers, kindNote, "delivers"} }

// recordFollowup records that a followup from the command by reached the worker.
func (t Task) recordFollowup(by string) error {
	records, err := t.Records()
	if err != nil {
		return err
	}
	r := newRecord(by, records)
	r.Payload = &FollowedUp{}
	return t.AddRecords(r)
}
