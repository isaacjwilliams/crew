package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	claudecode "github.com/isaacjwilliams/crew/cmd/crew/agent/claude"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// specsSeen is an agent that keeps the spec of each call it starts.
type specsSeen struct {
	*agenttest.Fake
	specs []agent.Spec
}

func (a *specsSeen) Start(spec agent.Spec) (agent.Call, error) {
	a.specs = append(a.specs, spec)
	return a.Fake.Start(spec)
}

// answerOf gives back what the agent says last, and starts each call in a
// session, a group and an output file of its own, which is gone by the time it
// answers. The call works in the temp directory, which its group shares with
// other programs: on a Mac, ending it would otherwise end theirs.
func TestAnswerOfGivesTheAgentsLastWords(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	a := &specsSeen{Fake: agenttest.New()}
	q := question{role: agent.Summarizer, prompt: "- Say exactly: Let me see.\n- Say exactly: runs the tests"}
	for range 2 {
		if got, err := answerOf(a, q, nil); got != "runs the tests" || err != nil {
			t.Errorf("answerOf = %q, %v; want the agent's last words", got, err)
		}
	}
	first, second := a.specs[0], a.specs[1]
	if first.Session == second.Session || first.Group.Name == second.Group.Name || first.Output == second.Output {
		t.Errorf("two calls share a session, a group or an output: %+v and %+v", first, second)
	}
	if first.Role != q.role || first.Prompt != q.prompt {
		t.Errorf("the call asked %q of %s, want %+v", first.Prompt, first.Role, q)
	}
	if want := (proc.Group{Name: first.Group.Name, Dir: os.TempDir(), SharedDir: true}); first.Group != want {
		t.Errorf("the call's group is %+v, want %+v", first.Group, want)
	}
	if first.Dirs != nil {
		t.Errorf("the call may use %q too, want no directory but its own", first.Dirs)
	}
	nothingLeftIn(t, os.TempDir())
}

// A call's temporary files, its output among them, go in the folder its question names.
func TestAnswerOfKeepsTheCallsFilesInTheQuestionsTempFolder(t *testing.T) {
	a := &specsSeen{Fake: agenttest.New()}
	temp := t.TempDir()
	if _, err := answerOf(a, question{prompt: "- Say exactly: hi", temp: temp}, nil); err != nil {
		t.Fatal(err)
	}
	if spec := a.specs[0]; spec.Temp != temp || !under(spec.Output, temp) {
		t.Errorf("the call has the temp folder %q and its output at %s, want both in %s", spec.Temp, spec.Output, temp)
	}
	nothingLeftIn(t, temp)
}

// A question with a schema is answered with the result the schema holds the call to,
// not with the agent's last words.
func TestAnswerOfGivesTheResultASchemaAsksFor(t *testing.T) {
	a := &specsSeen{Fake: agenttest.New()}
	const result = `{"n":1}`
	q := question{
		prompt: "- Return this result: " + result + "\n- Say exactly: done",
		schema: []byte(`{"type":"object","properties":{"n":{"type":"integer"}},"required":["n"]}`),
	}
	if got, err := answerOf(a, q, nil); got != result || err != nil {
		t.Errorf("answerOf = %q, %v; want the result, %s", got, err, result)
	}
	if got := a.specs[0].Schema; string(got) != string(q.schema) {
		t.Errorf("the call is held to the schema %s, want %s", got, q.schema)
	}
}

// A question about a checkout is asked there, and the agent may use the
// directories it's given too.
func TestAnswerOfAsksInTheQuestionsCheckout(t *testing.T) {
	a := &specsSeen{Fake: agenttest.New()}
	checkout, also := t.TempDir(), t.TempDir()
	if _, err := answerOf(a, question{prompt: "- Say exactly: hi", checkout: checkout}, []string{also}); err != nil {
		t.Fatal(err)
	}
	if got := a.specs[0].Group.Dir; got != checkout {
		t.Errorf("the call works in %q, want the checkout, %q", got, checkout)
	}
	if got := a.specs[0].Dirs; !slices.Equal(got, []string{also}) {
		t.Errorf("the call may also use %q, want %q", got, also)
	}
}

// The gardener and the misses agent each run as their own profile, tending the
// project's checkout and crew's home with nobody to ask, as the gardener's
// settings allow, in at most the project's GARDENER_MAX_TURNS.
func TestOptionsLetTheTendingRolesWorkAlone(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, `{"permissions": {"allow": ["Bash(git log *)"]}}`+"\n", "config", "gardener-settings.json")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	p.Settings["GARDENER_MAX_TURNS"] = "7"
	settings, err := readSettings(f.path("config/gardener-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []agent.Role{agent.Gardener, agent.Misses} {
		options, dirs, err := f.options(question{role: role, project: p})
		want := claudecode.Options{Profile: string(role), PermissionMode: "acceptEdits", DenyPrompts: true,
			MaxTurns: 7, Settings: f.sessionSettings(settings, p)}
		if err != nil || !reflect.DeepEqual(options, want) {
			t.Errorf("%s's options are %+v, %v; want %+v", role, options, err, want)
		}
		if !slices.Equal(dirs, []string{f.Home}) {
			t.Errorf("%s may also use %q, want crew's home, %q", role, dirs, f.Home)
		}
	}
}

// The observer runs as its own profile with nobody to ask, and may only read. It
// gets no other directory, so nothing of crew's home.
func TestOptionsLetTheObserverOnlyRead(t *testing.T) {
	f := newTestCrew(t, "git")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	options, dirs, err := f.options(question{role: agent.Observer, project: p})
	want := claudecode.Options{Profile: "casual-observer", PermissionMode: "default", DenyPrompts: true, Settings: readOnlySettings}
	if err != nil || dirs != nil || !reflect.DeepEqual(options, want) {
		t.Errorf("the observer's options are %+v, with the directories %q, %v; want %+v and none", options, dirs, err, want)
	}
}

// A GARDENER_MAX_TURNS that isn't a number of turns is refused, so no call
// runs with no turn limit.
func TestOptionsRefuseATurnLimitThatIsntOne(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "{}\n", "config", "gardener-settings.json")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	for turns, want := range map[string]string{
		"":    "GARDENER_MAX_TURNS must be a whole number, not ''",
		"0":   "GARDENER_MAX_TURNS must be 1 or more, not 0",
		"abc": "GARDENER_MAX_TURNS must be a whole number, not 'abc'",
	} {
		p.Settings["GARDENER_MAX_TURNS"] = turns
		if _, _, err := f.options(question{role: agent.Gardener, project: p}); err == nil || err.Error() != want {
			t.Errorf("with GARDENER_MAX_TURNS=%s, options = %v; want the error %q", turns, err, want)
		}
	}
}

// warning is an agent, the one call it starts, and the diagnostics of the
// question put to it. The call warns at its start, and can't exit until the
// diagnostics have the warning.
type warning struct {
	*agenttest.Fake
	agent.Call
	warned      bool
	diagnostics bytes.Buffer
	heard       chan struct{} // closed once the diagnostics have the warning
}

func (w *warning) Start(spec agent.Spec) (agent.Call, error) {
	var err error
	w.Call, err = w.Fake.Start(spec)
	return w, err
}

func (w *warning) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	events, next, err := w.Fake.Read(spec, offset)
	if !w.warned {
		w.warned = true
		events = append([]agent.Event{agent.Diagnostic{Text: "Your sign-in ends soon."}}, events...)
	}
	return events, next, err
}

func (w *warning) Write(b []byte) (int, error) {
	if w.diagnostics.Len() == 0 {
		defer close(w.heard)
	}
	return w.diagnostics.Write(b)
}

func (w *warning) Wait() error {
	select {
	case <-w.heard:
		return w.Call.Wait()
	case <-time.After(10 * time.Second):
		return errors.New("the diagnostics got no warning while the call ran")
	}
}

// A question's diagnostics get what's said about the call while the call still
// runs, and the answer leaves it out.
func TestAnswerOfPassesDiagnosticsOnWhileTheCallRuns(t *testing.T) {
	w := &warning{Fake: agenttest.New(), heard: make(chan struct{})}
	got, err := answerOf(w, question{prompt: "- Say exactly: hi", diagnostics: w}, nil)
	if got != "hi" || err != nil {
		t.Errorf("answerOf = %q, %v; want the agent's answer", got, err)
	}
	if want := "Your sign-in ends soon.\n"; w.diagnostics.String() != want {
		t.Errorf("the diagnostics got %q, want %q", &w.diagnostics, want)
	}
}

// A call that gives no answer gives its reason instead.
func TestAnswerOfSaysWhyThereIsNone(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome agenttest.Outcome
		want    string
	}{
		{"its turn failed", agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}), "API Error: 529 Overloaded"},
		{"it crashed mid-turn", agenttest.Exits(), "the call exited before its turn ended\nthe agent exited in the middle of its turn"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			a := agenttest.New()
			a.Then(tc.outcome)
			got, err := answerOf(a, question{prompt: "- Say exactly: hi"}, nil)
			if got != "" || err == nil || err.Error() != tc.want {
				t.Errorf("answerOf = %q, %v; want nothing, and the error %q", got, err, tc.want)
			}
			nothingLeftIn(t, os.TempDir())
		})
	}
}

// unreadable is an agent whose calls' output can't be read.
type unreadable struct{ *agenttest.Fake }

var errUnreadable = errors.New("can't read the output")

func (unreadable) Read(agent.Spec, int64) ([]agent.Event, int64, error) { return nil, 0, errUnreadable }

// A call whose output can't be read is told to finish, so it can't run on with
// nothing following it.
func TestAnswerOfEndsACallItCantRead(t *testing.T) {
	_, err := answerOf(unreadable{agenttest.New()}, question{prompt: "- Say exactly: hi"}, nil)
	if !errors.Is(err, errUnreadable) {
		t.Errorf("the error is %v, want the read's", err)
	}
}

// scripted is an agent with one call, which exits once its input closes. Each
// read gives the next of reads, and one past the last ends a call left open.
type scripted struct {
	agent.Agent
	agent.Call
	reads       [][]agent.Event
	read        int
	closed      chan struct{}
	closedAfter int // how many reads its input closed after
}

func (a *scripted) Read(_ agent.Spec, offset int64) ([]agent.Event, int64, error) {
	a.read++
	if a.read > len(a.reads) {
		return nil, offset, a.CloseInput()
	}
	return a.reads[a.read-1], offset, nil
}

func (a *scripted) CloseInput() error {
	if a.closedAfter == 0 {
		a.closedAfter = a.read
		close(a.closed)
	}
	return nil
}

func (a *scripted) Wait() error { <-a.closed; return nil }

func (a *scripted) Interrupt() error { return nil }

// A call's input closes once a turn has ended and no background work runs. The
// last turn's return counts, even one that ends after that.
func TestLastReturnWaitsForBackgroundWork(t *testing.T) {
	working, idle := agent.Background{Running: []string{"run the suite"}}, agent.Background{}
	first, second := agent.TurnEnded{Return: agent.Return{Turns: 1}}, agent.TurnEnded{Return: agent.Return{Turns: 2}}
	for name, c := range map[string]struct {
		reads       [][]agent.Event
		closedAfter int
		want        agent.TurnEnded
	}{
		"it ends with no other turn": {[][]agent.Event{{}, {working}, {first}, {}, {idle}}, 5, first},
		"it starts another turn":     {[][]agent.Event{{working, first}, {idle}, {second}}, 2, second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) { // the call's exit comes before the next poll
				a := &scripted{reads: c.reads, closed: make(chan struct{})}
				said, _, _ := lastReturn(a, a, agent.Spec{}, nil, nil)
				if a.closedAfter != c.closedAfter || !reflect.DeepEqual(said.last, &c.want.Return) {
					t.Errorf("the input closed after %d reads and the call returned %+v, want %d and %+v", a.closedAfter, said.last, c.closedAfter, c.want)
				}
			})
		})
	}
}

// slowToExit is a scripted call that takes a minute to exit.
type slowToExit struct{ *scripted }

func (c slowToExit) Wait() error { <-c.closed; time.Sleep(time.Minute); return nil }

// Once look fails, the call's input closes, and lastReturn gives back why
// without waiting for the call to exit: it may never.
func TestLastReturnStopsWaitingOnceItsLookFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &scripted{reads: [][]agent.Event{{}, {}}, closed: make(chan struct{})}
		failed, start := errors.New("can't end the call"), time.Now()
		_, _, err := lastReturn(a, slowToExit{a}, agent.Spec{}, nil, func(*callOutput) error {
			if a.read == 2 {
				return failed
			}
			return nil
		})
		if waited := time.Since(start); err != failed || waited >= time.Minute {
			t.Errorf("lastReturn says %v after %s, want %v before the call exits", err, waited, failed)
		}
		if a.closedAfter != 2 {
			t.Errorf("the input closed after %d reads, want 2", a.closedAfter)
		}
		time.Sleep(time.Minute) // synctest needs the call to have exited
	})
}

// A turn whose totals are all zero says nothing of what the call spent, so the
// call keeps the totals of the turn before it.
func TestLastReturnKeepsTheTotalsBeforeATurnWithNone(t *testing.T) {
	spent := agent.Usage{Models: map[string]agent.Spend{"opus": {Input: 40, Output: 7, Dollars: 0.5}}, Context: 47}
	none := agent.Usage{Models: map[string]agent.Spend{"opus": {}}}
	working, idle := agent.Background{Running: []string{"run the suite"}}, agent.Background{}
	first := agent.TurnEnded{Return: agent.Return{Turns: 1, Usage: spent}}
	second := agent.TurnEnded{Return: agent.Return{Turns: 2, Usage: none}}
	synctest.Test(t, func(t *testing.T) {
		a := &scripted{reads: [][]agent.Event{{working, first}, {idle}, {second}}, closed: make(chan struct{})}
		said, _, _ := lastReturn(a, a, agent.Spec{}, nil, nil)
		want := agent.Return{Turns: 2, Usage: spent}
		if !reflect.DeepEqual(said.last, &want) {
			t.Errorf("the call returned %+v, want %+v", said.last, want)
		}
	})
}

// A call still running when its context is done is killed then, not at its
// limit: quitting the live view waits for its summaries to end.
func TestAnswerKillsItsCallOnceItsContextIsDone(t *testing.T) {
	c := statusLedger(t)
	f := fakesOf(c)
	f.claude.StreamSays = "\n" // a turn that never ends, so only a kill ends the call
	ctx, cancel := context.WithCancel(context.Background())
	f.claude.OnStreamWait = cancel // the call is running by then
	answered := make(chan error, 1)
	go func() {
		_, err := c.answer(ctx, question{role: agent.Summarizer, prompt: "hi"}, limit{})
		answered <- err
	}()
	select {
	case err := <-answered:
		if err == nil {
			t.Error("a killed call gave an answer, want an error")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the call still runs 10s after its context was done")
	}
}

// nothingLeftIn fails t if dir holds anything.
func nothingLeftIn(t *testing.T, dir string) {
	t.Helper()
	left, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range left {
		t.Errorf("%s was left in %s", f.Name(), dir)
	}
}

// What a call has taken in shows in its output: its prompt, once it uses a tool or ends a
// turn that ran on the prompt, and each message, as it says so. Later reads keep both.
func TestCallOutputKeepsWhatTheCallTookIn(t *testing.T) {
	ended := func(err error) agent.Event { return agent.TurnEnded{Return: agent.Return{Err: err}} }
	for name, c := range map[string]struct {
		reads      [][]agent.Event
		tookPrompt bool
		taken      []string
	}{
		"its turn only began":             {reads: [][]agent.Event{{agent.TurnBegan{}, agent.Queued{ID: "a"}}}},
		"it used a tool":                  {reads: [][]agent.Event{{agent.TurnBegan{}, agent.ToolCall{}}, {}}, tookPrompt: true},
		"its turn returned":               {reads: [][]agent.Event{{ended(nil)}}, tookPrompt: true},
		"its turn gave no result":         {reads: [][]agent.Event{{ended(agent.ErrNoResult)}}, tookPrompt: true},
		"its turn was interrupted":        {reads: [][]agent.Event{{ended(agent.ErrInterrupted)}}, tookPrompt: true},
		"its turn met a usage limit":      {reads: [][]agent.Event{{ended(agent.UsageLimit{})}}},
		"it took in messages, in 2 reads": {reads: [][]agent.Event{{agent.Taken{ID: "a"}}, {agent.Taken{ID: "b"}}}, taken: []string{"a", "b"}},
	} {
		t.Run(name, func(t *testing.T) {
			a := &scripted{reads: c.reads}
			var said callOutput
			for range c.reads {
				if err := said.read(a, agent.Spec{}, nil); err != nil {
					t.Fatal(err)
				}
			}
			if said.tookPrompt != c.tookPrompt || !slices.Equal(said.taken, c.taken) {
				t.Errorf("the call took its prompt in: %v, and the messages %q, want %v and %q", said.tookPrompt, said.taken, c.tookPrompt, c.taken)
			}
		})
	}
}
