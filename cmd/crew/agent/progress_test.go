package agent

import (
	"slices"
	"testing"
)

// A call's input can close once a turn has ended, with no background work
// running and no message queued. The call is done once no turn
// is under way or due either.
func TestACallsProgressSaysWhenItsInputCanCloseAndWhenItIsDone(t *testing.T) {
	starts, nothingToDo, returns := TurnBegan{}, TurnEmpty{}, TurnEnded{}
	none := Background{}
	running := func(ids ...string) Background { return Background{Running: ids, IDs: ids} }
	for name, tc := range map[string]struct {
		events         []Event
		canClose, done bool
	}{
		"nothing written":                              {nil, false, false},
		"a turn under way":                             {[]Event{starts}, false, false},
		"a turn that returned":                         {[]Event{starts, returns}, true, true},
		"a later turn under way":                       {[]Event{starts, returns, starts}, true, false},
		"a later turn that returned":                   {[]Event{starts, returns, starts, returns}, true, true},
		"a message queued after a return":              {[]Event{starts, returns, Queued{"m"}}, false, false},
		"a message taken in after a return":            {[]Event{starts, returns, Queued{"m"}, Taken{"m"}}, true, false},
		"a message a turn took in":                     {[]Event{starts, Queued{"m"}, Taken{"m"}, returns}, true, true},
		"two messages queued, one taken in":            {[]Event{starts, Queued{"m"}, Queued{"n"}, Taken{"m"}, returns}, false, false},
		"work that runs":                               {[]Event{starts, running("a"), returns}, false, false},
		"work that ended after the return":             {[]Event{starts, running("a"), returns, none}, true, false},
		"work a later turn told of":                    {[]Event{starts, running("a"), returns, none, starts, Told{"a"}, returns}, true, true},
		"work a turn with nothing to do told of":       {[]Event{starts, running("a"), returns, none, starts, Told{"a"}, nothingToDo}, true, true},
		"work that ended in the turn, untold":          {[]Event{starts, running("a"), none, returns}, true, false},
		"work the turn told of":                        {[]Event{starts, running("a"), none, Told{"a"}, returns}, true, true},
		"work told of before it shows as ended":        {[]Event{starts, running("a"), Told{"a"}, none, returns}, true, true},
		"two that ended, one untold":                   {[]Event{starts, running("a", "b"), none, Told{"b"}, returns}, true, false},
		"two that ended, each told of":                 {[]Event{starts, running("a", "b"), none, Told{"b"}, returns, starts, Told{"a"}, returns}, true, true},
		"work that ended with the call, between turns": {[]Event{starts, running("a"), returns, Told{"a"}, none}, true, false},
	} {
		var p Progress
		for _, e := range tc.events {
			p.Add(e)
		}
		if p.InputCanClose() != tc.canClose {
			t.Errorf("%s: its input can close is %v, want %v", name, p.InputCanClose(), tc.canClose)
		}
		if p.Done() != tc.done {
			t.Errorf("%s: done is %v, want %v", name, p.Done(), tc.done)
		}
	}
}

// A call is between turns once one has ended, whatever runs in the background,
// until the next begins.
func TestACallsProgressSaysWhenItIsBetweenTurns(t *testing.T) {
	starts, returns := TurnBegan{}, TurnEnded{}
	for name, tc := range map[string]struct {
		events []Event
		want   bool
	}{
		"nothing written":        {nil, false},
		"a turn under way":       {[]Event{starts}, false},
		"a turn that returned":   {[]Event{starts, returns}, true},
		"with work that runs":    {[]Event{starts, Background{Running: []string{"a"}, IDs: []string{"a"}}, returns}, true},
		"a later turn under way": {[]Event{starts, returns, starts}, false},
	} {
		var p Progress
		for _, e := range tc.events {
			p.Add(e)
		}
		if p.BetweenTurns() != tc.want {
			t.Errorf("%s: between turns is %v, want %v", name, p.BetweenTurns(), tc.want)
		}
	}
}

// The background work that runs is what the last event about it names, so work that
// has ended goes.
func TestACallsProgressHasTheBackgroundWorkThatRuns(t *testing.T) {
	var p Progress
	for _, running := range [][]string{{"Serve the app", "Run the tests"}, {"Serve the app"}, nil} {
		p.Add(Background{Running: running})
		if got := p.Background(); !slices.Equal(got, running) {
			t.Errorf("the background work is %q, want %q", got, running)
		}
	}
}
