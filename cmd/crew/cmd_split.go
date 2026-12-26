package main

import (
	"fmt"
	"slices"
	"strings"
)

func init() {
	addCommand("split", cmdSplit)
	addHelp(helpEntry{
		section: helpTasks,
		order:   25,
		usage:   `crew split TASK PIECE PIECE...`,
		text: `Record that the task is split into the pieces,
named in the order they build on each other, and
put the pieces where it was, in every project: each
piece needs what the task needed; a task that
needed it needs every piece; one on it is on the
last piece; a go-ahead on it waits for every
piece. A task not yet dispatched can be its own
first piece`,
	})
}

// crew split TASK PIECE PIECE...: records that the task is split into the
// pieces, which are open already, and puts the pieces where the task was in
// every other task's waits (splitMoves), so nobody re-points a link by hand.
func cmdSplit(c *Crew, args []string) error {
	if len(args) < 3 {
		return usage("crew split TASK PIECE PIECE...")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	// Every refusal comes before the first write, so a refused split changes
	// nothing.
	pieces, err := c.splitPieces(t, args[1:])
	if err != nil {
		return err
	}
	moves, err := c.splitMoves(t, pieces)
	if err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew split", records)
	split := &Split{}
	for _, p := range pieces {
		split.Pieces = append(split.Pieces, p.ID())
	}
	r.Payload = split
	if err := t.AddRecords(r); err != nil {
		return err
	}
	if err := t.Log("split into " + strings.Join(split.Pieces, ", ")); err != nil {
		return err
	}
	for _, m := range moves {
		if err := c.apply(m, t); err != nil {
			return err
		}
		fmt.Printf("%s %s\n", namedFrom(t, m.task, m.task.ID()), m)
	}
	c.commit("split " + taskProjectDir(t) + "/" + t.ID())
	return nil
}

// splitPieces are the tasks args name, in t's project, as the pieces t splits
// into: each named once, and each still to do. t itself can only be the first,
// and only before it's dispatched: a dispatched task's brief is its worker's
// agreement, so every piece is new. An abandoned task can still be split, since
// what waits on it still needs moving; a merged or done one can't.
func (c *Crew) splitPieces(t Task, args []string) ([]Task, error) {
	if st := t.Status(); st.Delivered() {
		return nil, fail("%s is %s already, so there's nothing left to split", t.ID(), st)
	}
	proj := taskProjectDir(t)
	var pieces []Task
	for i, arg := range args {
		p, err := c.resolveTaskIn(arg, proj)
		if err != nil {
			return nil, err
		}
		f := p.Path
		switch st := p.Status(); {
		case among(pieces, f):
			return nil, fail("%s is named twice", p.ID())
		case f == t.Path && i > 0:
			return nil, fail("%s can only be its own first piece", t.ID())
		case f == t.Path && st != Draft && st != Ready:
			return nil, fail("%s is '%s': only a task not yet dispatched stays as its own first piece", t.ID(), st)
		case f != t.Path && st.Finished():
			return nil, fail("%s is '%s'; a piece is a task still to do", p.ID(), st)
		}
		pieces = append(pieces, p)
	}
	return pieces, nil
}

// A move is a change crew split makes to one of a task's waits: its key goes
// from one value to another.
type move struct {
	task          Task
	key, from, to string
}

func (m move) String() string {
	from := m.from
	if from == "" {
		from = "nothing"
	}
	return fmt.Sprintf("%s: %s → %s", m.key, from, m.to)
}

// apply writes the move, and says in its task's Log that t was split.
func (c *Crew) apply(m move, t Task) error {
	var err error
	if m.key == "base" {
		err = c.giveBase(m.task, "crew split", m.to)
	} else {
		err = m.task.Set(m.key, m.to)
	}
	if err != nil {
		return err
	}
	if err := m.task.Touch(); err != nil {
		return err
	}
	return m.task.Log(fmt.Sprintf("%s (%s was split)", m, namedFrom(m.task, t, t.ID())))
}

// splitMoves put t's pieces where t was: the pieces need what t needed
// (pieceMoves), and what needed t needs the pieces (waiterMoves).
func (c *Crew) splitMoves(t Task, pieces []Task) ([]move, error) {
	idx := c.branches("")
	moves, err := c.pieceMoves(idx, t, pieces)
	if err != nil {
		return nil, err
	}
	waiters, err := c.waiterMoves(idx, t, pieces)
	return append(moves, waiters...), err
}

// pieceMoves have each piece need what t needed (needs), leaving out the
// pieces themselves, whose links to each other are the lead's, and what's
// merged or done already. t as its own first piece has its needs already. A
// piece already dispatched takes the needs too, but they don't hold it back:
// a wait only holds back a dispatch, as when crew set adds one.
func (c *Crew) pieceMoves(idx Branches, t Task, pieces []Task) ([]move, error) {
	needs, err := c.needs(idx, t)
	if err != nil {
		return nil, err
	}
	var moves []move
	for _, p := range pieces {
		if p.Path == t.Path {
			continue
		}
		entries := dependencyNames(p.Get("depends_on"))
		for _, d := range needs {
			if !among(pieces, d.Path) && !d.Status().Delivered() {
				entries = append(entries, namedFrom(p, d, d.ID()))
			}
		}
		if m, ok := c.dependsOnMove(p, entries); ok {
			moves = append(moves, m)
		}
	}
	return moves, nil
}

// waiterMoves have each other task that needed t, in any project, need every
// piece instead (waiterNeedsMove), one on t be on the last piece, which builds
// on all of t's work, and a go-ahead waiting for t wait for every piece
// (goAheadMove). A finished task is left as it is, since it waits on nothing.
func (c *Crew) waiterMoves(idx Branches, t Task, pieces []Task) ([]move, error) {
	last := pieces[len(pieces)-1]
	var moves []move
	for _, w := range c.tasks("") {
		if w.Path == t.Path || among(pieces, w.Path) || w.Status().Finished() {
			continue
		}
		parent, stacked := idx.parentOf(w)
		onT := stacked && parent.Path == t.Path
		if m, ok := c.waiterNeedsMove(w, t, pieces, onT); ok {
			moves = append(moves, m)
		}
		if onT {
			if err := c.checkStacks(w, "base", last.Branch()); err != nil {
				return nil, err
			}
			// Its new base goes on record (giveBase). Records crew can't read refuse the
			// split here, before anything is written.
			if _, err := w.Records(); err != nil {
				return nil, err
			}
			moves = append(moves, move{w, "base", w.Base(), last.Branch()})
		}
		m, ok, err := goAheadMove(w, t, pieces)
		if err != nil {
			return nil, err
		}
		if ok {
			moves = append(moves, m)
		}
	}
	return moves, nil
}

// waiterNeedsMove has w's depends_on name every piece where it named t. A task
// on t needs the pieces even when its depends_on doesn't name t, since its
// stack parent is one of its needs. A task that didn't need t is left as it
// is.
func (c *Crew) waiterNeedsMove(w, t Task, pieces []Task, onT bool) (move, bool) {
	pieceNames := namesFrom(w, pieces, Task.ID)
	var entries []string
	named := false
	for _, e := range dependencyNames(w.Get("depends_on")) {
		if f, _, _ := c.waitedOn(w, e); f == t.Path {
			named = true
			entries = append(entries, pieceNames...)
		} else {
			entries = append(entries, e)
		}
	}
	if !named && !onT {
		return move{}, false
	}
	if onT {
		entries = append(entries, pieceNames...) // dependsOnMove drops repeats
	}
	return c.dependsOnMove(w, entries)
}

// goAheadMove has w's go-ahead, when it waits for t, wait for every piece in
// its place.
func goAheadMove(w, t Task, pieces []Task) (move, bool, error) {
	g, _ := w.GoAhead()
	if g == nil || !among(g.After, t.Path) {
		return move{}, false, nil
	}
	after := slices.DeleteFunc(slices.Clone(g.After), func(a Task) bool { return a.Path == t.Path })
	for _, p := range pieces {
		if !among(after, p.Path) {
			after = append(after, p)
		}
	}
	moved, err := newGoAhead(w, after, g.Status)
	if err != nil {
		return move{}, false, fail("%s's go-ahead can't wait for %s's pieces: %v", namedFrom(t, w, w.ID()), t.ID(), err)
	}
	return move{w, "go_ahead", w.Get("go_ahead"), moved.String()}, true, nil
}

// dependsOnMove is the move that gives t's depends_on these entries, each task
// named once, and false when that leaves its entries as they were. An entry
// that names no task stays as it's written, for crew dispatch to refuse.
func (c *Crew) dependsOnMove(t Task, entries []string) (move, bool) {
	var kept []string
	named := map[string]bool{}
	for _, e := range entries {
		f, _, _ := c.waitedOn(t, e)
		if named[f] {
			continue
		}
		if f != "" {
			named[f] = true
		}
		kept = append(kept, e)
	}
	from := t.Get("depends_on")
	if slices.Equal(kept, dependencyNames(from)) {
		return move{}, false
	}
	return move{t, "depends_on", from, strings.Join(kept, " ")}, true
}
