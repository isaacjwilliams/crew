package main

import "errors"

// LimitLifted, a limit_lifted record, says the user let a project's calls go on
// after one reached a usage limit whose lift time the agent didn't give. crew
// resume writes it, beside the call_ended record that says the call reached the
// limit.
type LimitLifted struct {
	Limit string `json:"limit"` // the call_ended record
}

func init() { registerPayload("limit_lifted", &LimitLifted{}) }

func (l *LimitLifted) check() error {
	if l.Limit == "" {
		return errors.New("a limit_lifted record needs its limit")
	}
	return nil
}

func (l *LimitLifted) names() link             { return link{l.Limit, kindOpenLimit, "lifts"} }
func (*LimitLifted) settles() bool             { return true }
func (l *LimitLifted) lines(r Record) []string { return []string{"lifted " + stamp(r)} }
