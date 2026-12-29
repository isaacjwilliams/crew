package main

// A go-ahead: the user's word to dispatch a ready task once other tasks have
// reached a status.

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// A GoAhead is the user's word to dispatch a ready task once each of some other
// tasks, in its project or another, has reached a status. It's recorded as
// go_ahead: <those tasks' IDs> <the status>, an ID as <project>/<ID> for a task
// in another project, and crew tick dispatches the task once it's met.
type GoAhead struct {
	Waiting Task // the task it dispatches
	After   []Task
	Status  Status
}

// newGoAhead is t's go-ahead waiting for each of after to reach st, or an
// error when one's kind never reaches st: the status its hand-over moves it
// to, and merged for a kind that makes a PR.
func newGoAhead(t Task, after []Task, st Status) (*GoAhead, error) {
	for _, a := range after {
		r, err := a.rules()
		if err != nil {
			return nil, err
		}
		waits := []Status{r.handedOver}
		if r.pr {
			waits = append(waits, Merged)
		}
		if !slices.Contains(waits, st) {
			return nil, fmt.Errorf("a go-ahead can wait for %s to be %s, not '%s'", namedFrom(t, a, a.ID()), orList(waits), st)
		}
	}
	return &GoAhead{t, after, st}, nil
}

// GoAhead is the task's go-ahead, or nil when it has none. A task in a goal
// has none: its goal decides when it's dispatched, so a go_ahead left from
// before the task joined one is ignored. The value names each task by its ID,
// in the project splitEntry finds. A value crew set wouldn't have written is
// an error.
func (t Task) GoAhead() (*GoAhead, error) {
	v := t.Get("go_ahead")
	if v == "" || t.Goal() != "" {
		return nil, nil
	}
	fields := strings.Fields(v)
	if len(fields) < 2 {
		return nil, fmt.Errorf("go_ahead '%s' doesn't name a task and a status", v)
	}
	var after []Task
	for _, entry := range fields[:len(fields)-1] {
		project, id := t.splitEntry(entry)
		a := Task{Doc{Path: filepath.Join(filepath.Dir(t.projectDir()), project, "tasks", id+".md")}}
		if !exists(a.Path) {
			where := "this project"
			if project != taskProjectDir(t) {
				where = project
			}
			return nil, fmt.Errorf("go_ahead '%s' names '%s', which isn't a task in %s", v, entry, where)
		}
		after = append(after, a)
	}
	return newGoAhead(t, after, Status(fields[len(fields)-1]))
}

// Met: each task the go-ahead waits on has reached its status (reached). It
// fails when it can't read a task's history.
func (g GoAhead) Met() (bool, error) {
	for _, a := range g.After {
		if ok, err := g.reached(a); !ok || err != nil {
			return false, err
		}
	}
	return true, nil
}

// reached: a has reached the go-ahead's status at some point. Its status
// history has the change, or it's merged or done (Delivered), which comes
// after every status a go-ahead can wait for. An abandoned task never has.
func (g GoAhead) reached(a Task) (bool, error) {
	switch st := a.Status(); {
	case st == Abandoned:
		return false, nil
	case st.Delivered():
		return true, nil
	}
	at, err := a.firstChangeTo(g.Status)
	return !at.IsZero(), err
}

// String is the go-ahead as its task's go_ahead records it: the IDs of the
// tasks it waits on, named from its task's project (namedFrom), and the
// status.
func (g GoAhead) String() string {
	return strings.Join(namesFrom(g.Waiting, g.After, Task.ID), " ") + " " + string(g.Status)
}
