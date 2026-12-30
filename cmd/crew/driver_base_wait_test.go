package main

import (
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// tickSaysOfTheBase runs crew tick, and gives back why it says the task's move to its
// base waits, or nothing.
func (f testCrew) tickSaysOfTheBase(t *testing.T) string {
	t.Helper()
	recordSteps(t) // no driver it starts does anything
	said := watchTerminal(t)
	failed := f.tick(t)
	out := said()
	if failed != "" {
		t.Fatalf("tick failed:\n%s", failed)
	}
	return baseWaitIn(out)
}

// baseWaitIn is why text says the task's move to its base waits, or nothing.
func baseWaitIn(text string) string {
	var said []string
	for line := range strings.Lines(text) {
		if _, why, ok := strings.Cut(line, testTask+": the move to its base waits: "); ok {
			said = append(said, strings.TrimSpace(why))
		}
	}
	return strings.Join(said, "\n")
}

// onItsParent is a task that's with the user, once before has changed what it's based on.
func onItsParent(before func(t *testing.T, f testCrew, task Task)) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f, task, _ := handedOverOnAParent(t)
		f.enter(t, task, worker.WithUser{})
		before(t, f, task)
		return f, task
	}
}

// onItsAbandonedParent is a task that's with the user, whose parent was abandoned.
func onItsAbandonedParent(t *testing.T) (testCrew, Task) {
	return onItsParent(func(t *testing.T, f testCrew, _ Task) { end(t, f.parent(), Abandoned) })(t)
}

// Whatever keeps a task that's with the user off its base, the tick says why, and each
// lead's session hears it once. Neither takes an agent call.
func TestLeadsHearOnceWhyAMoveToTheBaseWaits(t *testing.T) {
	f, task := onItsAbandonedParent(t)
	f.leadNews("lead", "p", "", false, 10000)
	f.leadNews("other lead", "", "", false, 10000)
	f.fakes.change(func() { f.fakes.ran = nil })
	tick := func(when, says, hears string) {
		t.Helper()
		if got := f.tickSaysOfTheBase(t); got != says {
			t.Errorf("%s, the tick says %q, want %q", when, got, says)
		}
		for _, lead := range []struct{ session, project string }{{"lead", "p"}, {"other lead", ""}} {
			if got := baseWaitIn(f.leadNews(lead.session, lead.project, "", false, 10000)); got != hears {
				t.Errorf("%s, the %s hears %q, want %q", when, lead.session, got, hears)
			}
		}
	}
	const why = parentTask + " was abandoned; give the task another base with 'crew set 001-task base <branch>'"
	tick("at first", why, why)
	tick("a tick later", why, "")
	brokenListings[0].breaks(f.fakes)
	tick("with no listing of the sessions", why, "")
	brokenListing{}.breaks(f.fakes)
	tick("with the sessions listed again", why, "")
	f.fakes.change(func() {
		for _, cmd := range f.fakes.ran {
			if strings.HasPrefix(cmd, "claude ") && !strings.HasPrefix(cmd, "claude agents") && cmd != "claude --version" {
				t.Errorf("crew ran %s", cmd)
			}
		}
	})

	f.giveBase(t, task, "main")
	tick("once it has another base", "", "")
}

// In a paused project, the pause is why a move waits only when nothing else holds it.
func TestThePauseIsWhyAMoveToTheBaseWaitsOnlyWhenItCouldGo(t *testing.T) {
	for name, c := range map[string]struct {
		task makesTask
		why  string
	}{
		"its parent moved":         {parentMoved, "p is paused"},
		"its parent was abandoned": {onItsAbandonedParent, parentTask + " was abandoned; give the task another base with 'crew set 001-task base <branch>'"},
		"it's on its base":         {onItsParent(func(*testing.T, testCrew, Task) {}), ""},
		// What the tick's sync records of the branch is what shows that its PR can't follow.
		"its PR can't follow, by where its branch starts": {func(t *testing.T) (testCrew, Task) {
			f, task := toGiveRelease(t)
			f.mainMergedIn(t)
			f.giveBase(t, task, "release")
			return f, task
		}, "PR targets main, not release, but the branch holds commits release lacks besides the task's own; moving it takes judgment"},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := c.task(t)
			pause(t, f, "p")
			if got := f.tickSaysOfTheBase(t); got != c.why {
				t.Errorf("the tick says %q, want %q", got, c.why)
			}
		})
	}
}

// The tick says nothing of the base of a task that a driver can move, or that isn't the
// user's for now: its steps check its base.
func TestTheTickSaysNothingOfABaseThatWaitsForNobody(t *testing.T) {
	for name, made := range map[string]makesTask{
		"its parent moved": parentMoved,
		"it's in a round": func(t *testing.T) (testCrew, Task) {
			f, task := onItsAbandonedParent(t)
			f.enter(t, task, worker.Answering{})
			return f, task
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := made(t)
			if got := f.tickSaysOfTheBase(t); got != "" {
				t.Errorf("the tick says the move to the base waits: %q, want nothing", got)
			}
		})
	}
}
