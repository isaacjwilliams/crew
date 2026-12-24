package main

import (
	"errors"
	"slices"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A note for the task's call goes on record as it comes, to wait for a call to
// take it in. A call has it in its prompt when it waited before the call began,
// and is sent it when it came later. What the call's output says the agent took
// in decides which notes it reached, whichever driver reads that, so a note is
// neither lost nor told twice.

// noteTold tells a call a note, in its prompt or in a message sent into it.
func noteTold(note string) string { return "A note for you, sent through crew:\n" + note }

// waitingNotes are the followed_up records of the notes that no call has taken
// in, oldest first.
func waitingNotes(records []Record) []Record {
	delivered := map[string]bool{}
	for _, r := range records {
		if f := r.FollowedUp(); f != nil {
			delivered[f.Delivers] = true
		}
	}
	return slices.DeleteFunc(inOrder(records), func(r Record) bool { return !r.FollowedUp().waits() || delivered[r.ID] })
}

// addEnd adds the end of a call, and with it each waiting note the call took
// in. Every end goes on record through here, so none leaves a note it took in
// waiting for the next call.
func (d driver) addEnd(add func(Payload) Record, ended *CallEnded) error {
	records, err := d.task.Records()
	if err != nil {
		return err
	}
	add(ended)
	for _, note := range d.notesTaken(records, ended.Call) {
		add(&FollowedUp{Delivers: note.ID, Call: ended.Call})
	}
	return nil
}

// notesTaken are the waiting notes that the call with the ID call took in: those
// its prompt held, once the agent took that in, and as many of those that came
// later as it took messages in, since they were sent in their order. When its
// output can't be read, as on another host, they all still wait.
func (d driver) notesTaken(records []Record, call string) []Record {
	notes := waitingNotes(records)
	if len(notes) == 0 {
		return nil
	}
	ordered := inOrder(records)
	at := slices.IndexFunc(ordered, func(r Record) bool { return r.ID == call })
	events, _, err := d.agent.Read(d.spec(ordered[at]), 0)
	if err != nil {
		return nil
	}
	tookPrompt, messages := takenIn(events)
	var taken []Record
	for _, note := range notes {
		inPrompt := slices.ContainsFunc(ordered[:at], func(r Record) bool { return r.ID == note.ID })
		switch {
		case inPrompt && tookPrompt:
			taken = append(taken, note)
		case !inPrompt && messages > 0:
			taken = append(taken, note)
			messages--
		}
	}
	return taken
}

// takenIn is what the agent took in, by its call's events: whether its prompt,
// and how many of the messages sent to it. The agent has taken its prompt in once
// it uses a tool, or ends a turn that didn't fail. A turn that failed, at a usage
// limit say, may have failed before that.
func takenIn(events []agent.Event) (prompt bool, messages int) {
	for _, e := range events {
		switch e := e.(type) {
		case agent.ToolCall:
			prompt = true
		case agent.TurnEnded:
			err := e.Return.Err
			prompt = prompt || err == nil || errors.Is(err, agent.ErrInterrupted) || errors.Is(err, agent.ErrNoResult)
		case agent.Taken:
			messages++
		}
	}
	return prompt, messages
}
