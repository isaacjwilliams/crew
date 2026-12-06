package main

import (
	"strings"
	"testing"
)

func TestFindingRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"finding":{"review":"","number":1,"title":"T","severity":"must fix"}`:                                     "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":0,"title":"T","severity":"must fix"}`:                             "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"","severity":"must fix"}`:                              "a finding record needs its review, its number and its title",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"urgent"}`:                               "'urgent' isn't a severity crew knows: give one of must fix, should fix, fix later, nitpick, withdrawn, disputed or uncertain",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"withdrawn","split":true}`:               "a withdrawn finding isn't held at a severity, so it can't be split, flipped or pre-existing",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix","flipped":true,"split":true}`: "a flipped finding's split or pre-existing label goes on its Verdict line, not its severity",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"nitpick","flipped":true}`:               "only a finding held at must fix or should fix is flipped, not one at nitpick",
		`"finding":{"review":"aaaaaaaa","number":1,"title":"T","severity":"must fix"}`:                             "it names aaaaaaaa, which no line adds as an automated review",
	})
}

// A finding's labels go on a severity a reviewer holds it at, and flipped goes
// alone, on must fix or should fix.
func TestFindingRefusesLabelsItsSeverityCantCarry(t *testing.T) {
	for _, c := range []struct {
		f    Finding
		want string
	}{
		{Finding{Severity: SeverityWithdrawn, Split: true}, "a withdrawn finding isn't held"},
		{Finding{Severity: SeverityDisputed, PreExisting: true}, "a disputed finding isn't held"},
		{Finding{Severity: SeverityMustFix, Flipped: true, PreExisting: true}, "goes on its Verdict line"},
		{Finding{Severity: SeverityNitpick, Flipped: true}, "not one at nitpick"},
	} {
		c.f.Review, c.f.Number, c.f.Title = "aaaaaaaa", 1, "a"
		if err := c.f.check(); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%+v: %v, want %q", c.f, err, c.want)
		}
	}
	for _, f := range []Finding{
		{Severity: SeverityShouldFix, Split: true, PreExisting: true},
		{Severity: SeverityShouldFix, Flipped: true},
	} {
		f.Review, f.Number, f.Title = "aaaaaaaa", 1, "a"
		if err := f.check(); err != nil {
			t.Errorf("%+v: %v", f, err)
		}
	}
}
