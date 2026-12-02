package main

// A go-ahead: the user's word to dispatch a ready task once another task has
// reached a status.

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

// A GoAhead is the user's word to dispatch a ready task once another task, in
// its project or another, has reached a status. It's recorded as go_ahead:
// <that task's ID> <the status>, the ID as <project>/<ID> for a task in another
// project, and crew tick dispatches the task once it's met.
type GoAhead struct {
	Waiting Task // the task it dispatches
	After   Task
	Status  Status
}

// newGoAhead is t's go-ahead waiting for after to reach st, or an error when
// after's kind never reaches st: the status its hand-over moves it to, and
// merged for a kind that makes a PR.
func newGoAhead(t, after Task, st Status) (*GoAhead, error) {
	r, err := after.rules()
	if err != nil {
		return nil, err
	}
	waits := []Status{r.handedOver}
	if r.pr {
		waits = append(waits, Merged)
	}
	if !slices.Contains(waits, st) {
		return nil, fmt.Errorf("a go-ahead can wait for %s to be %s, not '%s'", namedFrom(t, after, after.ID()), orList(waits), st)
	}
	return &GoAhead{t, after, st}, nil
}

// GoAhead is the task's go-ahead, or nil when it has none. A task in a goal
// has none: its goal decides when it's dispatched, so a go_ahead left from
// before the task joined one is ignored. The value names a task by its ID, in
// the project splitEntry finds. A value crew set wouldn't have written is an
// error.
func (t Task) GoAhead() (*GoAhead, error) {
	v := t.Get("go_ahead")
	if v == "" || t.Goal() != "" {
		return nil, nil
	}
	entry, st, ok := strings.Cut(v, " ")
	project, id := t.splitEntry(entry)
	after := Task{Doc{filepath.Join(filepath.Dir(t.projectDir()), project, "tasks", id+".md")}}
	if !ok || !exists(after.Path) {
		where := "this project"
		if project != taskProjectDir(t) {
			where = project
		}
		return nil, fmt.Errorf("go_ahead '%s' isn't a task in %s and a status", v, where)
	}
	return newGoAhead(t, after, Status(st))
}

// Met: the task the go-ahead waits on has reached its status at some point.
// Its status history has the change, or it's merged or done (Delivered), which
// comes after every status a go-ahead can wait for. An abandoned task never
// meets one. It fails when it can't read the history.
func (g GoAhead) Met() (bool, error) {
	switch st := g.After.Status(); {
	case st == Abandoned:
		return false, nil
	case st.Delivered():
		return true, nil
	}
	at, err := g.After.firstChangeTo(g.Status)
	return !at.IsZero(), err
}

// String is the go-ahead as its task's go_ahead records it: the ID of the task
// it waits on, named from its task's project (namedFrom), and the status.
func (g GoAhead) String() string {
	return namedFrom(g.Waiting, g.After, g.After.ID()) + " " + string(g.Status)
}
