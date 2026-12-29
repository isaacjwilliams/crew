package main

// A fault that keeps a project's work from origin or GitHub: work held up for longer
// than faultBound, or a branch that someone else pushed to. Nothing refuses anything
// meanwhile, so nobody would hear of it. crew tick finds it and tells it once, as news,
// and crew status shows it on the project's line until it clears.

import (
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// faultBound is how long a task may wait on origin, the evidence repo, GitHub or CI, or
// have work that only this machine holds, before the user hears of it: longer than most
// outages, and soon enough to matter the same day.
const faultBound = 2 * time.Hour

// An originFault is what crew tick last found of a project. The tick keeps it in the
// home's news/faults, so the next one knows what has been told, and crew status shows it
// without asking git or origin.
type originFault struct {
	Held     []string // a clause for each task held up past faultBound: which, by what, since when
	Said     string   // what git or gh last said of those
	Diverged []string // a clause for each branch that a person has to bring together with origin's
}

// all is the whole of the fault, in a line's worth of words.
func (f originFault) all() string {
	return strings.Join(slices.DeleteFunc(append([]string{f.heldUp()}, f.Diverged...), func(s string) bool { return s == "" }), "; ")
}

// heldUp is the news of the tasks that are held up, empty when none is.
func (f originFault) heldUp() string {
	if len(f.Held) == 0 {
		return ""
	}
	return "held up for over " + lasted(faultBound) + ": " + strings.Join(f.Held, ", ") + "; the last try said: " + f.Said
}

func (c *Crew) faultFile(project string) string { return c.path("news", "faults", project) }

// originFault is the project's fault as the last tick found it, in words, or why crew can't
// tell. It's "" when there's none.
func (c *Crew) originFault(project string) string {
	var f originFault
	if err := readKept(c.faultFile(project), &f); err != nil {
		return "couldn't read what keeps its work from origin or GitHub: " + oneLine(err.Error())
	}
	return f.all()
}

// tickFault finds what holds up the project's tasks now, and tells what's new. What has
// been told stays told while tasks join it, leave it, or git says something else. Once
// no task is held up, the next one to be is news again.
func (c *Crew) tickFault(p *Project, tasks []Task, news *tickNews) {
	var was originFault
	if err := readKept(c.faultFile(p.Name), &was); err != nil {
		warn("couldn't read what held up %s before, so crew may tell it again: %v", p.Name, err)
	}
	now := c.findFault(p, tasks)
	if reflect.DeepEqual(now, was) {
		return
	}
	if err := keep(c.faultFile(p.Name), now); err != nil {
		warn("couldn't keep what holds up %s, so nothing tells it: %v", p.Name, err)
		return
	}
	if len(now.Held) > 0 && len(was.Held) == 0 {
		news.did(p.Name, "%s: %s", p.Name, now.heldUp())
	}
	for _, branch := range now.Diverged {
		if !slices.Contains(was.Diverged, branch) {
			news.did(p.Name, "%s", branch)
		}
	}
}

// findFault is what holds up the project's tasks now. It asks origin only for a task
// whose call has long held commits that origin lacks, and then once for the project.
func (c *Crew) findFault(p *Project, tasks []Task) originFault {
	var f originFault
	var last time.Time // when Said was said
	originAnswers := sync.OnceValue(func() error { return asksRemote(p.Repo(), "origin") })
	for _, t := range tasks {
		if !t.Status().InFlight() {
			continue
		}
		b := c.branchToPush(p, t)
		if b.diverged != nil {
			f.Diverged = append(f.Diverged, t.ID()+": "+b.diverged.Error())
			continue
		}
		how, try := c.heldUpBy(t, b, originAnswers)
		if how == "" {
			continue
		}
		f.Held = append(f.Held, t.ID()+" "+how)
		if try.At.After(last) {
			f.Said, last = oneLine(try.Why), try.At
		}
	}
	return f
}

// heldUpBy says what has held t up for longer than faultBound, with the last try at it: a
// wait, or work on its branch b that origin lacks. It's "" when nothing has.
func (c *Crew) heldUpBy(t Task, b unpushed, originAnswers func() error) (how string, try pushTry) {
	if w := c.waitsOutside(t); w != (outsideWait{}) && time.Since(w.since) > faultBound {
		return w.String(), pushTry{w.Why, w.At}
	}
	if b.commits == 0 || time.Since(b.oldest) <= faultBound {
		return "", pushTry{}
	}
	kept, err := c.lastTry(t)
	switch {
	case err == nil && !kept.Push.At.Before(b.oldest):
		try = kept.Push
	// crew pushes nothing while a call runs, so its commits are held up only when
	// origin wouldn't take them now.
	case b.callOpen:
		if err := originAnswers(); err != nil {
			try = pushTry{err.Error(), time.Now()}
		}
	}
	if try == (pushTry{}) {
		return "", pushTry{}
	}
	return "has " + b.String() + " " + sinceWhen(b.oldest), try
}

// unpushed is what crew has yet to push of a task's branch.
type unpushed struct {
	localWork
	diverged error // the wait for a person, when someone else pushed to it
	callOpen bool
}

// branchToPush is what crew has yet to push of t's branch, going by origin's branches as
// last fetched. It's nothing when the branch isn't crew's to push.
func (c *Crew) branchToPush(p *Project, t Task) unpushed {
	d := driver{Crew: c, task: t}
	at, err := d.current()
	if err != nil || !d.crewsBranch(at) {
		return unpushed{}
	}
	// A restack pushes the branch before it moves the one here.
	if _, restacking := openRestack(at.records); restacking {
		return unpushed{}
	}
	here, there, err := tips(p.Repo(), t.Branch())
	if err != nil {
		return unpushed{}
	}
	if err := waitIfDiverged(p.Repo(), t.Branch(), here, there); err != nil {
		return unpushed{diverged: err}
	}
	commit, _, err := toPush(p.Repo(), t.Branch(), unsettledConflict(at.step))
	if err != nil {
		return unpushed{}
	}
	return unpushed{localWork: workOnlyHere(p.Repo(), t, commit), callOpen: at.open != nil}
}
