package main

import "fmt"

// tickBaseWait holds back, as the tick's news, why t, a driven task that's with the user,
// can't move to its base by itself, if it can't. No driver starts for a task that only
// waits, and one that runs says why only in drive.log. A move that nothing else holds waits
// for a pause to end.
//
// A move goes by what's recorded of the branch and its base. When that's out of date, a
// driver starts to record it, or, in a pause, the tick's crew sync has (noteDrivenBase).
func (c *Crew) tickBaseWait(p *Project, idx Branches, t Task, news *tickNews) {
	if !t.stepStatus().driven {
		return
	}
	d := driver{Crew: c, task: t}
	at, err := d.current()
	if err != nil {
		return // its driver fails on it, and drive.log says why
	}
	next, _ := d.nextWork(p, idx, at) // a move it fails to work out is due all the same
	why := next.baseWait
	if next.kind == moveToBase && p.Paused() {
		why = fmt.Errorf("%s is paused", p.Name)
	}
	if why != nil {
		news.heldBack(p.Name, "%s: the move to its base waits: %v", t.ID(), why)
	}
}
