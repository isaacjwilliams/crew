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

// inAPause has made's project paused.
func inAPause(made makesTask) makesTask {
	return func(t *testing.T) (testCrew, Task) {
		f, task := made(t)
		pause(t, f, "p")
		return f, task
	}
}

// parentMovedSince is a task whose last move was the restack its parent's new commits ask
// for, with the branch as it was before.
func parentMovedSince(t *testing.T, f testCrew, task Task) {
	parentGetsCommits(t, f)
	f.enter(t, task, worker.Restacking{Target: f.tipOf(t, parentBranch)})
	f.enter(t, task, worker.WithUser{})
}

// prPointedElsewhere is a task whose PR someone took off its base after crew put it there.
func prPointedElsewhere(t *testing.T, f testCrew, task Task) {
	f.enter(t, task, worker.Retargeting{Base: parentBranch})
	f.enter(t, task, worker.WithUser{})
	f.prTargets(t, task, "main")
}

// givenABaseNotPushed gives the task the branch of one that hasn't pushed it.
func givenABaseNotPushed(t *testing.T, f testCrew, task Task) {
	reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "base: main", "branch: "+otherBranch)
	f.giveBase(t, task, otherBranch)
}

// behindItsNewBase is a task whose branch a call took to another task's, which has got
// commits since.
func behindItsNewBase(t *testing.T, f testCrew, task Task) {
	f.otherTask(t, otherBranch)
	f.giveBase(t, task, otherBranch)
	f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
	f.moveBranch(t, task, "origin/"+otherBranch)
	f.prTargets(t, task, otherBranch)
	f.enter(t, task, worker.WithUser{})
	otherGetsCommits(t, f)
}

// Whatever keeps a task that's with the user off its base, the tick says why, and each
// lead's session hears it once. Neither takes an agent call.
func TestLeadsHearWhyAMoveToTheBaseWaits(t *testing.T) {
	const paused = "p is paused"
	resume := func(t *testing.T, f testCrew, _ Task) { unpause(t, f, "p") }
	pushOther := func(t *testing.T, f testCrew, _ Task) {
		gitRepo{t, f.origin}.git("branch", otherBranch, "main")
	}
	other := func(f testCrew) Task { return Task{Doc{f.path("projects", "p", "tasks", "002-other.md")}} }
	leftOff := func(base string) string {
		return "the last move left the branch off " + base + ", the task's base; move it there, or give the task another base with 'crew set 001-task base <branch>'"
	}
	for name, c := range map[string]struct {
		task  makesTask
		why   string
		clear func(t *testing.T, f testCrew, task Task)
	}{
		"its parent was abandoned": {onItsParent(func(t *testing.T, f testCrew, _ Task) {
			end(t, f.parent(), Abandoned)
		}), parentTask + " was abandoned; give the task another base with 'crew set 001-task base <branch>'", func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, "main")
		}},
		"its parent needs a restack first": {onItsParent(func(t *testing.T, f testCrew, _ Task) {
			parentGetsCommits(t, f)
			f.otherTask(t, otherBranch)
			f.set(t, f.parent(), "base", otherBranch)
			gitRepo{t, f.repo}.git("fetch", "-q", "origin")
			gitRepo{t, f.repo}.git("branch", parentBranch, "origin/"+parentBranch)
			f.enter(t, f.parent(), worker.WithUser{}) // so its driver restacks it, not the tick
		}), parentTask + " moved, and " + parentBranch + " needs a restack of its own first", func(t *testing.T, f testCrew, _ Task) {
			f.set(t, f.parent(), "base", "main")
		}},
		"origin lacks what its parent merged into": {onItsParent(func(t *testing.T, f testCrew, _ Task) {
			parentSquashMerged(t, f)
			f.set(t, f.parent(), "base", otherBranch)
		}), parentTask + " merged, and origin has no branch " + otherBranch, pushOther},
		"its new base isn't pushed": {onItsParent(givenABaseNotPushed),
			"the task belongs on " + otherBranch + " now, and origin has no branch " + otherBranch, pushOther},
		"its new base isn't pushed, and it was built on main": {func(t *testing.T) (testCrew, Task) {
			f, task := toGiveRelease(t)
			givenABaseNotPushed(t, f, task)
			return f, task
		}, "origin has no branch " + otherBranch + ", the task's base", pushOther},
		"its PR can't follow": {onItsParent(func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "base", "main")
		}), "PR targets " + parentBranch + ", not main, but the branch holds commits main lacks besides the task's own; moving it takes judgment", func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "base", parentBranch)
		}},
		"crew's own move left it off": {onItsParent(parentMovedSince), leftOff(parentBranch), func(t *testing.T, f testCrew, task Task) {
			f.moveBranch(t, task, "origin/"+parentBranch)
		}},
		"a call left it off": {func(t *testing.T) (testCrew, Task) {
			f, task, _ := handedOverOnAParent(t)
			f.giveBase(t, task, "main")
			f.followed(t, task, worker.WithUser{}, "ParentMoved", moveConflicted)
			f.enter(t, task, worker.WithUser{})
			return f, task
		}, leftOff("main"), func(t *testing.T, f testCrew, task Task) {
			f.moveBranch(t, task, "origin/main")
		}},

		"a pause, with a parent that moved": {inAPause(parentMoved), paused, resume},
		"a pause, with a PR to retarget": {inAPause(onItsParent(func(t *testing.T, f testCrew, task Task) {
			f.prTargets(t, task, "main")
		})), paused, resume},
		"a pause, with another base": {inAPause(onItsParent(func(t *testing.T, f testCrew, task Task) {
			f.giveBase(t, task, "main")
		})), paused, resume},
		"a pause, with a record due: another base the branch starts on": {inAPause(func(t *testing.T) (testCrew, Task) {
			f, task := toGiveRelease(t)
			f.giveBase(t, task, "release")
			return f, task
		}), paused, resume},
		"a pause, with a record due: another base the branch was moved to": {inAPause(onItsParent(func(t *testing.T, f testCrew, task Task) {
			f.moveBranch(t, task, "origin/main")
			f.set(t, task, "base", "main")
		})), paused, resume},
		"a pause, with a record due: a branch behind the base a call took it to": {inAPause(onItsParent(behindItsNewBase)), paused, resume},
		"a pause, with a record due: a branch behind a base that needs a restack first": {inAPause(onItsParent(func(t *testing.T, f testCrew, task Task) {
			behindItsNewBase(t, f, task)
			gitRepo{t, f.repo}.git("fetch", "-q", "origin")
			gitRepo{t, f.repo}.git("branch", otherBranch, "origin/"+otherBranch)
			f.set(t, other(f), "base", parentBranch)
			f.enter(t, other(f), worker.WithUser{})
		})), "002-other moved, and " + otherBranch + " needs a restack of its own first", func(t *testing.T, f testCrew, task Task) {
			f.set(t, other(f), "base", "main")
			resume(t, f, task)
		}},
		"a pause, with its new base not pushed": {inAPause(onItsParent(givenABaseNotPushed)),
			"the task belongs on " + otherBranch + " now, and origin has no branch " + otherBranch, func(t *testing.T, f testCrew, task Task) {
				pushOther(t, f, task)
				resume(t, f, task)
			}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := c.task(t)
			f.leadNews("lead", "p", false, 10000)
			f.leadNews("other lead", "", false, 10000)
			f.fakes.change(func() { f.fakes.ran = nil })
			tick := func(when, says, hears string) {
				t.Helper()
				if got := f.tickSaysOfTheBase(t); got != says {
					t.Errorf("%s, the tick says %q, want %q", when, got, says)
				}
				for _, lead := range []struct{ session, project string }{{"lead", "p"}, {"other lead", ""}} {
					if got := baseWaitIn(f.leadNews(lead.session, lead.project, false, 10000)); got != hears {
						t.Errorf("%s, the %s hears %q, want %q", when, lead.session, got, hears)
					}
				}
			}
			tick("at first", c.why, c.why)
			tick("a tick later", c.why, "")
			f.fakes.change(func() {
				for _, cmd := range f.fakes.ran {
					if strings.HasPrefix(cmd, "claude ") && !strings.HasPrefix(cmd, "claude agents") {
						t.Errorf("crew ran %s", cmd)
					}
				}
			})

			c.clear(t, f, task)
			tick("once the reason is gone", "", "")
		})
	}
}

// A tick that can't list the sessions says why the move waits all the same, so the
// leads don't hear it again from the next tick that can.
func TestAWaitForTheBaseOutlastsATickWithNoListing(t *testing.T) {
	f, _ := onItsParent(func(t *testing.T, f testCrew, _ Task) { end(t, f.parent(), Abandoned) })(t)
	f.leadNews("lead", "p", false, 10000)
	why := f.tickSaysOfTheBase(t)
	if got := baseWaitIn(f.leadNews("lead", "p", false, 10000)); got == "" || got != why {
		t.Fatalf("the lead hears %q, want what the tick says, %q", got, why)
	}
	for _, listing := range []brokenListing{brokenListings[0], {}} {
		listing.breaks(f.fakes)
		if got := f.tickSaysOfTheBase(t); got != why {
			t.Errorf("the tick says %q, want %q", got, why)
		}
		if got := baseWaitIn(f.leadNews("lead", "p", false, 10000)); got != "" {
			t.Errorf("the lead hears it again: %q", got)
		}
	}
}

// The tick says nothing of the base of a task that a driver can move, that needn't move,
// or that isn't the user's for now: its steps check its base.
func TestTheTickSaysNothingOfABaseThatWaitsForNobody(t *testing.T) {
	abandonedParentAt := func(step worker.Step) makesTask {
		return onItsParent(func(t *testing.T, f testCrew, task Task) {
			end(t, f.parent(), Abandoned)
			f.enter(t, task, step)
		})
	}
	onItsBase := onItsParent(func(*testing.T, testCrew, Task) {})
	elsewhere := onItsParent(prPointedElsewhere)
	aRecordDue := func(t *testing.T) (testCrew, Task) {
		f, task := withUser(t)
		f.set(t, task, "base_sha", "")
		return f, task
	}
	for name, made := range map[string]makesTask{
		"its parent moved":             parentMoved,
		"its parent merged":            onItsParent(func(t *testing.T, f testCrew, _ Task) { parentSquashMerged(t, f) }),
		"it's being moved":             abandonedParentAt(worker.Restacking{}),
		"it's in a round":              abandonedParentAt(worker.Answering{}),
		"it has a question":            asksForABase,
		"it's on its base":             onItsBase,
		"it's on its base, in a pause": inAPause(onItsBase),
		"it's on its base with that to record, in a pause": inAPause(aRecordDue),
		"its PR was pointed elsewhere":                     elsewhere,
		"its PR was pointed elsewhere, in a pause":         inAPause(elsewhere),
		"it has merged": endedAs(Merged, onItsParent(func(t *testing.T, f testCrew, _ Task) {
			end(t, f.parent(), Abandoned)
		})),
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := made(t)
			if got := f.tickSaysOfTheBase(t); got != "" {
				t.Errorf("the tick says the move to the base waits: %q, want nothing", got)
			}
		})
	}
}
