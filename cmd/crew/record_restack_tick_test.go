package main

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// A run of refusals counts the ticks since the first refusal after a push
// last went through: crew's, or one a refusal from another commit shows. A
// restack onto another commit, the parent having moved, carries the run on;
// a restack that ended with no push says nothing of the push, so it neither
// ends a run nor starts one.
func TestRefusedPushesCountTicksFromTheFirstRefusalSinceAPushWentThrough(t *testing.T) {
	var records []Record
	add := func(p Payload) string {
		r := newRecord("test", records)
		r.Payload = p
		records = append(records, r)
		return r.ID
	}
	restack := func(from, onto string) string { return add(&Restack{From: from, Onto: onto}) }
	refused := func(from, onto, said string) { add(&RestackEnded{Restack: restack(from, onto), Refused: said}) }
	tick := func() { add(&RestackTick{}) }
	check := func(when string, want refusedPush, wantOK bool) {
		t.Helper()
		if run, ok := refusedPushes(records); run != want || ok != wantOK {
			t.Errorf("%s: refusedPushes = %+v, %v; want %+v, %v", when, run, ok, want, wantOK)
		}
	}

	tick()
	check("with no refusal", refusedPush{}, false)
	refused("F", "A", "hook said no")
	tick()
	add(&RestackEnded{Restack: restack("F", "A")}) // ended with no push
	tick()
	check("after two ticks", refusedPush{from: "F", said: "hook said no", ticks: 2}, true)
	refused("F", "B", "hook said no onto B")
	tick()
	check("after a refusal onto a parent that moved", refusedPush{from: "F", said: "hook said no onto B", ticks: 3}, true)
	add(&RestackEnded{Restack: restack("F", "B"), Pushed: true})
	tick()
	check("after a push went through", refusedPush{}, false)
	refused("G", "C", "hook said no again")
	check("at a refusal after a push went through", refusedPush{from: "G", said: "hook said no again"}, true)
	tick()
	refused("H", "C", "hook said no from H")
	check("at a refusal from a commit someone else pushed", refusedPush{from: "H", said: "hook said no from H"}, true)
}

// What crew status shows of a refused push is the last line before git's own
// "error: failed to push": a hook's verdict, after any lines it printed on
// the way, or the ref git rejected and why.
func TestRefusalIsTheLineBeforeGitGivesUp(t *testing.T) {
	for said, want := range map[string]string{
		"pre-push: running the tests\nok 1\nFAIL: the build is broken\nerror: failed to push some refs to 'origin'":     "FAIL: the build is broken",
		"To github.com:o/r.git\n ! [rejected]  b -> b (stale info)\nerror: failed to push some refs\nhint: fetch first": "! [rejected]  b -> b (stale info)",
		"error: failed to push some refs to 'origin'":                                                                   "error: failed to push some refs to 'origin'",
		"\n": "git push said nothing",
	} {
		if got := refusal(said); got != want {
			t.Errorf("refusal(%q) = %q; want %q", said, got, want)
		}
	}
}

// A refused push keeps git's last 30 lines, or crew's own reason when git
// said nothing.
func TestWhatGitSaidKeepsItsLast30Lines(t *testing.T) {
	var lines []string
	for n := 1; n <= 40; n++ {
		lines = append(lines, fmt.Sprintf("line %d", n))
	}
	if got, want := whatGitSaid(strings.Join(lines, "\n")+"\n", errors.New("exit status 1")), strings.Join(lines[10:], "\n"); got != want {
		t.Errorf("whatGitSaid of 40 lines gave\n%s\nwant the last 30:\n%s", got, want)
	}
	if got := whatGitSaid("\n", errors.New("exit status 1")); got != "exit status 1" {
		t.Errorf("whatGitSaid of no output = %q; want crew's own reason, %q", got, "exit status 1")
	}
}
