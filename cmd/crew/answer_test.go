package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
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
		if got, err := answerOf(a, q); got != "runs the tests" || err != nil {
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
	nothingLeftIn(t, os.TempDir())
}

// A question about a checkout is asked there.
func TestAnswerOfAsksInTheQuestionsCheckout(t *testing.T) {
	a := &specsSeen{Fake: agenttest.New()}
	checkout := t.TempDir()
	if _, err := answerOf(a, question{prompt: "- Say exactly: hi", checkout: checkout}); err != nil {
		t.Fatal(err)
	}
	if got := a.specs[0].Group.Dir; got != checkout {
		t.Errorf("the call works in %q, want the checkout, %q", got, checkout)
	}
}

// warns is an agent whose call writes a line to stderr, then runs until heard
// is closed.
type warns struct {
	*agenttest.Fake
	heard chan struct{}
	wrote bool
}

func (a *warns) Start(spec agent.Spec) (agent.Call, error) {
	call, err := a.Fake.Start(spec)
	return heldCall{call, a.heard}, err
}

func (a *warns) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	events, next, err := a.Fake.Read(spec, offset)
	if !a.wrote {
		a.wrote = true
		events = append([]agent.Event{agent.Stderr{Line: "Your sign-in ends soon."}}, events...)
	}
	return events, next, err
}

// heldCall is a call that hasn't exited until heard is closed.
type heldCall struct {
	agent.Call
	heard chan struct{}
}

func (c heldCall) Wait() error {
	select {
	case <-c.heard:
		return c.Call.Wait()
	case <-time.After(10 * time.Second):
		return errors.New("nothing heard the call's stderr while it ran")
	}
}

// hears is a writer that closes heard at its first write.
type hears struct {
	bytes.Buffer
	heard chan struct{}
}

func (w *hears) Write(b []byte) (int, error) {
	if w.Len() == 0 {
		close(w.heard)
	}
	return w.Buffer.Write(b)
}

// A question's stderr gets what the call writes to its own while the call still
// runs, and the answer leaves it out.
func TestAnswerOfPassesStderrOnWhileTheCallRuns(t *testing.T) {
	stderr := &hears{heard: make(chan struct{})}
	a := &warns{Fake: agenttest.New(), heard: stderr.heard}
	got, err := answerOf(a, question{prompt: "- Say exactly: hi", stderr: stderr})
	if got != "hi" || err != nil {
		t.Errorf("answerOf = %q, %v; want the agent's answer", got, err)
	}
	if want := "Your sign-in ends soon.\n"; stderr.String() != want {
		t.Errorf("stderr got %q, want %q", stderr, want)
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
		{"it crashed mid-turn", agenttest.Exits(), "the call exited before its turn ended (the agent exited in the middle of its turn)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())
			a := agenttest.New()
			a.Then(tc.outcome)
			got, err := answerOf(a, question{prompt: "- Say exactly: hi"})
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
	_, err := answerOf(unreadable{agenttest.New()}, question{prompt: "- Say exactly: hi"})
	if !errors.Is(err, errUnreadable) {
		t.Errorf("the error is %v, want the read's", err)
	}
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
