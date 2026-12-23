package agent

import "slices"

// Progress is how far a call has got, by the events it has given so far.
type Progress struct {
	returned bool // a turn has ended
	inTurn   bool // a turn is under way, or a message has come that starts one
	running  bool // background work runs
	// told is whether the agent knows that each piece of background work so
	// far has ended, by the work's ID.
	told map[string]bool
}

// Add takes in the call's next event.
func (p *Progress) Add(e Event) {
	if p.told == nil {
		p.told = map[string]bool{}
	}
	switch e := e.(type) {
	case InTurn:
		p.inTurn = e.Now
	case Taken:
		p.inTurn = true
	case TurnEnded:
		p.returned, p.inTurn = true, false
	case Background:
		p.running = len(e.Running) > 0
		for _, id := range e.IDs {
			p.told[id] = p.told[id] // new work isn't told of yet
		}
	case Told:
		// Between turns, it's a call being ended that says so.
		if _, known := p.told[e.ID]; known && p.inTurn {
			p.told[e.ID] = true
		}
	}
}

// TurnsOver is whether a turn has ended, and no background work runs that may
// start another. The call's input can close then, even in a later turn: the
// call finishes that turn before it exits.
func (p Progress) TurnsOver() bool { return p.returned && !p.running }

// Done is whether the last turn to end is the call's last: no turn is under
// way, and none is due. One is due for each piece of background work until the
// agent knows that it has ended. So a call that died before such a turn never
// reads as done.
func (p Progress) Done() bool { return p.TurnsOver() && !p.inTurn && len(p.untold()) == 0 }

// untold are the IDs of the background work so far that, as far as the agent
// knows, still runs.
func (p Progress) untold() []string {
	var ids []string
	for id, told := range p.told {
		if !told {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}
