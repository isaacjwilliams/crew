package agent

import "testing"

// A call is done once a turn has ended, with none under way or due.
func TestACallsProgressSaysWhenItIsDone(t *testing.T) {
	starts, nothingToDo, returns := TurnBegan{}, TurnEmpty{}, TurnEnded{}
	none := Background{}
	running := func(ids ...string) Background { return Background{Running: ids, IDs: ids} }
	for name, tc := range map[string]struct {
		events []Event
		done   bool
	}{
		"nothing written":                              {nil, false},
		"a turn under way":                             {[]Event{starts}, false},
		"a turn that returned":                         {[]Event{starts, returns}, true},
		"a later turn under way":                       {[]Event{starts, returns, starts}, false},
		"a later turn that returned":                   {[]Event{starts, returns, starts, returns}, true},
		"a message queued after a return":              {[]Event{starts, returns, Queued{"m"}}, false},
		"a message taken in after a return":            {[]Event{starts, returns, Queued{"m"}, Taken{"m"}}, false},
		"a message a turn took in":                     {[]Event{starts, Queued{"m"}, Taken{"m"}, returns}, true},
		"two messages queued, one taken in":            {[]Event{starts, Queued{"m"}, Queued{"n"}, Taken{"m"}, returns}, false},
		"work that runs":                               {[]Event{starts, running("a"), returns}, false},
		"work that ended after the return":             {[]Event{starts, running("a"), returns, none}, false},
		"work a later turn told of":                    {[]Event{starts, running("a"), returns, none, starts, Told{"a"}, returns}, true},
		"work a turn with nothing to do told of":       {[]Event{starts, running("a"), returns, none, starts, Told{"a"}, nothingToDo}, true},
		"work that ended in the turn, untold":          {[]Event{starts, running("a"), none, returns}, false},
		"work the turn told of":                        {[]Event{starts, running("a"), none, Told{"a"}, returns}, true},
		"work told of before it shows as ended":        {[]Event{starts, running("a"), Told{"a"}, none, returns}, true},
		"two that ended, one untold":                   {[]Event{starts, running("a", "b"), none, Told{"b"}, returns}, false},
		"two that ended, each told of":                 {[]Event{starts, running("a", "b"), none, Told{"b"}, returns, starts, Told{"a"}, returns}, true},
		"work that ended with the call, between turns": {[]Event{starts, running("a"), returns, Told{"a"}, none}, false},
	} {
		var p Progress
		for _, e := range tc.events {
			p.Add(e)
		}
		if p.Done() != tc.done {
			t.Errorf("%s: done is %v, want %v", name, p.Done(), tc.done)
		}
	}
}
