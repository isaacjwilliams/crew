package agent

import "slices"

// Progress is how far a call has got, by the events it has given so far.
type Progress struct {
	returned bool // a turn has ended
	inTurn   bool // a turn is under way, or a message has come that starts one
	// running is the background work that runs, each piece by its description.
	running []string
	// told is whether the agent knows that each piece of background work so
	// far has ended, by the work's ID.
	told map[string]bool
	// queued are the messages the call has yet to take in, by their IDs.
	queued map[string]bool
}

// Add takes in the call's next event.
func (p *Progress) Add(e Event) {
	if p.told == nil {
		p.told, p.queued = map[string]bool{}, map[string]bool{}
	}
	switch e := e.(type) {
	case TurnBegan:
		p.inTurn = true
	case Queued:
		p.queued[e.ID] = true
	case Taken:
		p.inTurn = true
		delete(p.queued, e.ID)
	case TurnEmpty:
		p.inTurn = false
	case TurnEnded:
		p.returned, p.inTurn = true, false
	case Background:
		p.running = e.Running
		for _, id := range e.IDs {
			if _, known := p.told[id]; !known {
				p.told[id] = false
			}
		}
	case Told:
		// Between turns there's no agent to tell: the call is being ended, and
		// the turn its work was to start never comes.
		if _, known := p.told[e.ID]; known && p.inTurn {
			p.told[e.ID] = true
		}
	}
}

// InputCanClose is whether a turn has ended, no background work runs that may
// start another, and no message waits to be taken in. A later turn may be under
// way: the call finishes it before it exits.
func (p Progress) InputCanClose() bool {
	return p.returned && len(p.running) == 0 && len(p.queued) == 0
}

// BetweenTurns is whether a turn has ended and no other is under way, whatever runs
// in the background.
func (p Progress) BetweenTurns() bool { return p.returned && !p.inTurn }

// Background is the background work that runs, each piece by its description.
func (p Progress) Background() []string { return p.running }

// Done is whether the last turn to end is the call's last: no turn is under
// way, and none is due. One is due for each message until it's taken in, and for
// each piece of background work until the agent knows that it has ended. So a
// call that died before such a turn never reads as done.
func (p Progress) Done() bool {
	return p.InputCanClose() && p.BetweenTurns() && len(p.untold()) == 0
}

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
