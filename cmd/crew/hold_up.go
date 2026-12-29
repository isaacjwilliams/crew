package main

// What holds up a project's work on its way to origin or GitHub: a wait, or commits crew
// can't push, for longer than holdUpBound, or a branch that someone else pushed to. Nothing
// refuses anything meanwhile, so nobody would hear of it. crew tick finds it and tells it
// once, as news, and crew status shows it on the project's line until it clears.

import (
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
)

// holdUpBound is how long a task may wait on origin, the evidence repo, GitHub or CI, or
// have work that only this machine holds, before the user hears of it: longer than most
// outages, and soon enough to matter the same day.
const holdUpBound = 2 * time.Hour

// A holdUp is what crew tick last found of a project. The tick keeps it in the
// home's news/held-up, so the next one knows what has been told, and crew status shows it
// without asking git or origin.
type holdUp struct {
	Held     map[string]string // for each task held up past holdUpBound: by what, and since when
	Said     string            // whose try at one of those was the last, and what git or gh said to it
	Diverged []string          // a clause for each branch that a person has to bring together with origin's
	Untold   bool              // some news of it couldn't be recorded, so the next tick tells all of it again
	Looked   time.Time         // when the tick began to look
}

// all is the whole of the hold-up, in a line's worth of words.
func (h holdUp) all() string {
	return joinSaid(append([]string{h.heldUp()}, h.Diverged...), "; ")
}

// heldUp is the news of the tasks that are held up, empty when none is.
func (h holdUp) heldUp() string {
	if len(h.Held) == 0 {
		return ""
	}
	var held []string
	for _, id := range slices.Sorted(maps.Keys(h.Held)) {
		held = append(held, id+" "+h.Held[id])
	}
	return "held up for over " + lasted(holdUpBound) + ": " + strings.Join(held, ", ") + "; " + h.Said
}

func (c *Crew) holdUpFile(project string) string { return c.path("news", "held-up", project) }

// holdUp is the project's hold-up as the last tick found it, in words, or why crew can't
// tell. It's "" when there's none.
func (c *Crew) holdUp(project string) string {
	var h holdUp
	if err := readKept(c.holdUpFile(project), &h); err != nil {
		return "couldn't read what keeps its work from origin or GitHub: " + oneLine(err.Error())
	}
	return h.all()
}

// tickHoldUp finds what holds up the project's tasks now, and tells what's new. Tasks held
// up are told of together: those told stay told while others join them, some go on, or git
// says something else. Once none is held up, the next one to be is news again. Each
// diverged branch is told of by itself, and again when origin's moves to another commit.
// A tick stopped before it keeps what it told has the next one tell it again.
func (c *Crew) tickHoldUp(p *Project, tasks []Task, news *tickNews) {
	var was holdUp
	if err := readKept(c.holdUpFile(p.Name), &was); err != nil {
		warn("couldn't read what held up %s before, so crew may tell it again: %v", p.Name, err)
	}
	now := c.findHoldUp(p, tasks, was)
	if was.Untold {
		was = holdUp{}
	}
	if len(now.Held) > 0 && len(was.Held) == 0 && !news.did(p.Name, "%s: %s", p.Name, now.heldUp()) {
		now.Untold = true
	}
	for _, diverged := range now.Diverged {
		if !slices.Contains(was.Diverged, diverged) && !news.did(p.Name, "%s", diverged) {
			now.Untold = true
		}
	}
	if err := keep(c.holdUpFile(p.Name), now); err != nil {
		warn("couldn't keep what holds up %s, so crew status may not show it, and crew may tell it again: %v", p.Name, err)
	}
}

// findHoldUp is what holds up the project's tasks now. A task's hold-up begins with a try
// that failed since the last tick looked, which found was. An older one may be from before
// a pause, and the next may well work. It asks origin only for a task whose call has long
// held commits that origin lacks, and then once for the project.
func (c *Crew) findHoldUp(p *Project, tasks []Task, was holdUp) holdUp {
	h := holdUp{Held: map[string]string{}, Looked: time.Now()}
	var last time.Time // when Said was said
	originAnswers := sync.OnceValue(func() error { return asksRemote(p.Repo(), "origin") })
	for _, t := range tasks {
		if !t.Status().InFlight() {
			continue
		}
		b := c.branchToPush(p, t)
		if b.diverged != nil {
			h.Diverged = append(h.Diverged, t.ID()+": "+b.diverged.Error())
			continue
		}
		how, try := c.heldUpBy(t, b, originAnswers)
		_, heldBefore := was.Held[t.ID()]
		if how == "" || !heldBefore && !try.At.After(was.Looked) {
			continue
		}
		h.Held[t.ID()] = how
		if try.At.After(last) {
			h.Said, last = t.ID()+"'s last try said: "+oneLine(try.Why), try.At
		}
	}
	return h
}

// heldUpBy says what has held t up for longer than holdUpBound, with the last try at it: a
// wait, or work on its branch b that crew can't push. It's "" when nothing has.
func (c *Crew) heldUpBy(t Task, b branchState, originAnswers func() error) (how string, try failedTry) {
	if w := c.waitsOutside(t); w.pastBound(w.since) {
		return w.String(), w.failedTry
	}
	if b.commits == 0 {
		return "", failedTry{}
	}
	if try := c.failedPush(t, b, originAnswers); try.pastBound(b.oldest) {
		return "has " + b.String() + " " + sinceWhen(b.oldest), try
	}
	return "", failedTry{}
}

// pastBound says whether what began at since still failed after holdUpBound. It goes by the
// time of the try, not by the time now: a machine that slept since has tried nothing.
func (f failedTry) pastBound(since time.Time) bool { return f.At.Sub(since) > holdUpBound }

// failedPush is the last try to push t's commits at b, zero when it worked. While a call
// runs, crew pushes nothing. So for commits older than holdUpBound, crew asks whether origin
// answers now. When it does, only a try that origin had answered too still counts: it may
// have refused the push.
func (c *Crew) failedPush(t Task, b branchState, originAnswers func() error) failedTry {
	tries, _ := c.lastTries(t) // one it can't read tells nothing until the next try
	if b.callOpen && time.Since(b.oldest) > holdUpBound {
		if err := originAnswers(); err != nil {
			return failedTry{err.Error(), time.Now()}
		}
		if !tries.Push.Fetched {
			return failedTry{}
		}
	}
	return tries.Push.failedTry
}

// A branchState is where a task's branch stands with origin's: what crew has yet to push
// of it, or why a person has to bring the two together first.
type branchState struct {
	localWork
	callOpen bool  // crew pushes nothing until the call ends
	diverged error // the wait for that person, with no localWork
}

// branchToPush is where t's branch stands with origin's, as last fetched. It's empty when
// the branch isn't crew's to push.
func (c *Crew) branchToPush(p *Project, t Task) branchState {
	d := driver{Crew: c, task: t}
	at, err := d.current()
	if err != nil || !d.crewsBranch(at) {
		return branchState{}
	}
	// A restack pushes the branch before it moves the one here.
	if _, restacking := openRestack(at.records); restacking {
		return branchState{}
	}
	here, there, err := tips(p.Repo(), t.Branch())
	if err != nil {
		return branchState{}
	}
	if err := waitIfDiverged(p.Repo(), t.Branch(), here, there); err != nil {
		return branchState{diverged: err}
	}
	commit, _, err := toPush(p.Repo(), t.Branch(), unsettledConflict(at.step))
	if err != nil {
		return branchState{}
	}
	return branchState{localWork: workOnlyHere(p.Repo(), t, commit), callOpen: at.open != nil}
}
