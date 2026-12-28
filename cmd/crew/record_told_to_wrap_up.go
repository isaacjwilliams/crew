package main

import (
	"errors"
	"slices"
)

// ToldToWrapUp, a told_to_wrap_up record, says a driver is about to tell its call to wrap
// up, before a pause ends it. It's committed before the message is sent. The message says
// that crew won't use what the call returns. If the driver dies, the next one knows from
// this record not to use it.
type ToldToWrapUp struct {
	Call string `json:"call"` // the called record
}

func init() { registerPayload("told_to_wrap_up", &ToldToWrapUp{}) }

func (r Record) ToldToWrapUp() *ToldToWrapUp { p, _ := r.Payload.(*ToldToWrapUp); return p }

func (w *ToldToWrapUp) check() error {
	if w.Call == "" {
		return errors.New("a told_to_wrap_up record needs its call")
	}
	return nil
}

func (w *ToldToWrapUp) names() link { return link{w.Call, kindCall, "names"} }

// toldToWrapUp says whether the call with the ID call is on record as told to wrap up.
func toldToWrapUp(records []Record, call string) bool {
	return slices.ContainsFunc(records, func(r Record) bool {
		w := r.ToldToWrapUp()
		return w != nil && w.Call == call
	})
}
