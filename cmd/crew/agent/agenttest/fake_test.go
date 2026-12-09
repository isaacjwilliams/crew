package agenttest_test

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

const schema = `{"type":"object","properties":{"answer":{"type":"string"}},"required":["answer"]}`

// start starts a call on f whose prompt asks it to say something, so a test
// can tell when an outcome took the prompt's place.
func start(t *testing.T, f *agenttest.Fake) (agent.Spec, agent.Call) {
	t.Helper()
	dir := t.TempDir()
	spec := agent.Spec{
		Session: "a-session",
		Prompt:  "- Say exactly: the prompt's own step\n",
		Schema:  []byte(schema),
		Output:  filepath.Join(dir, "call.out"),
		Group:   group(dir),
	}
	call, err := f.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	return spec, call
}

// group makes a group for a call working in dir, with a name no other test's
// group has, in this run or another.
func group(dir string) proc.Group {
	return proc.Group{Name: "crew-agenttest-" + rand.Text(), Dir: dir}
}

// finish closes the call's input, waits for it to exit, and returns its error
// and every event it wrote.
func finish(t *testing.T, f *agenttest.Fake, spec agent.Spec, call agent.Call) (error, []agent.Event) {
	t.Helper()
	call.CloseInput()
	err := call.Wait()
	events, _, readErr := f.Read(spec.Output, 0)
	if readErr != nil {
		t.Fatal(readErr)
	}
	return err, events
}

func TestReturnsAGivenResult(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Returns(`{"answer":"yes"}`))
	spec, call := start(t, f)
	err, events := finish(t, f, spec, call)
	if err != nil {
		t.Fatal(err)
	}
	ended := agent.TurnEnded{Return: agent.Return{Result: []byte(`{"answer":"yes"}`), Session: "a-session", Turns: 1}}
	if len(events) != 1 || !sameReturn(events[0], ended) {
		t.Errorf("the call wrote %+v, not just its turn's end with the result", events)
	}
}

func TestEndsWithEachKindOfError(t *testing.T) {
	until := time.Date(2026, 12, 8, 15, 0, 0, 0, time.UTC)
	for _, err := range []error{
		agent.UsageLimit{Until: until},
		agent.UsageLimit{},
		agent.Failed{Why: "the agent's server went away"},
		agent.ErrInterrupted,
		agent.ErrNoResult,
	} {
		t.Run(err.Error(), func(t *testing.T) {
			f := agenttest.New()
			f.Then(agenttest.EndsWith(err))
			spec, call := start(t, f)
			exitErr, events := finish(t, f, spec, call)
			if exitErr != nil {
				t.Fatal(exitErr)
			}
			ended := agent.TurnEnded{Return: agent.Return{Session: "a-session", Turns: 1, Err: err}}
			if len(events) != 1 || !sameReturn(events[0], ended) {
				t.Errorf("the call wrote %+v, not just its turn's end with %#v", events, err)
			}
		})
	}
}

func TestExitsWithoutEndingItsTurn(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Exits())
	spec, call := start(t, f)
	if err := call.Wait(); err == nil {
		t.Error("Wait returned no error for a call that exited in the middle of its turn")
	}
	if events, _, err := f.Read(spec.Output, 0); err != nil || len(events) != 0 {
		t.Errorf("the call wrote %+v (%v), where it should have written nothing", events, err)
	}
}

func TestAStartThatFailsLeavesNoSessionAndNoOutcomeTaken(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Returns(`{"answer":"yes"}`))
	dir := t.TempDir()
	spec := agent.Spec{Session: "a-session", Prompt: "- Say exactly: hello\n", Schema: []byte(schema),
		Output: filepath.Join(dir, "no such directory", "call.out"), Group: group(dir)}
	if _, err := f.Start(spec); err == nil {
		t.Fatal("Start wrote its output into a directory that doesn't exist")
	}
	spec.Output = filepath.Join(dir, "call.out")
	call, err := f.Start(spec)
	if err != nil {
		t.Fatalf("Start failed a second time: %v", err)
	}
	err, events := finish(t, f, spec, call)
	if err != nil {
		t.Fatal(err)
	}
	ended := agent.TurnEnded{Return: agent.Return{Result: []byte(`{"answer":"yes"}`), Session: "a-session", Turns: 1}}
	if len(events) != 1 || !sameReturn(events[0], ended) {
		t.Errorf("the call wrote %+v, not just its turn's end with the queued result", events)
	}
}

func TestARefusedStartLeavesTheOutputItWasGiven(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Returns(`{"answer":"yes"}`))
	spec, call := start(t, f)
	finish(t, f, spec, call)
	if _, err := f.Start(spec); err == nil {
		t.Fatal("Start started a second call in a session that has one")
	}
	if events, _, err := f.Read(spec.Output, 0); err != nil || len(events) != 1 {
		t.Errorf("the first call's output holds %+v (%v), not its turn's end", events, err)
	}
}

// The call's first turn is long, so its input closes while the call is still
// writing it. The call takes no news between steps, so when the turn ends the
// close is waiting for it: a call that decided to exit before it heard of the
// close would refuse CloseInput.
func TestClosingTheInputOfARunningCallSucceeds(t *testing.T) {
	dir := t.TempDir()
	spec := agent.Spec{Session: "a-session", Prompt: strings.Repeat("- Say exactly: a line of a long turn\n", 200),
		Schema: []byte(schema), Output: filepath.Join(dir, "call.out"), Group: group(dir)}
	call, err := agenttest.New().Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := call.CloseInput(); err != nil {
		t.Errorf("CloseInput returned %v", err)
	}
	if err := call.Wait(); err != nil {
		t.Errorf("the call exited with %v", err)
	}
}

func TestHoldsUntilItsGroupEnds(t *testing.T) {
	requireGroups(t)
	f := agenttest.New()
	f.Then(agenttest.Holds())
	spec, call := start(t, f)
	call.CloseInput()
	exited := make(chan error, 1)
	go func() { exited <- call.Wait() }()
	select {
	case err := <-exited:
		t.Fatalf("the call exited before its group ended: %v", err)
	case <-time.After(time.Second):
	}
	if _, err := spec.Group.End(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	if err := <-exited; err == nil {
		t.Error("Wait returned no error for a call whose group was ended")
	}
	events, _, err := f.Read(spec.Output, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if _, ok := e.(agent.TurnEnded); ok {
			t.Errorf("the call ended its turn: %+v", events)
		}
	}
}

// A reader ends a call's group as soon as the output shows the call's command,
// so the call has to be in its group by then. Starting the group takes a moment
// longer when others start too, so the test runs a dozen calls at once.
func TestEndingTheGroupOnceACommandShowsEndsTheCall(t *testing.T) {
	requireGroups(t)
	f := agenttest.New()
	for i := range 12 {
		t.Run(fmt.Sprint("call ", i), func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			spec := agent.Spec{Session: fmt.Sprint("session-", i), Prompt: "- Run this command in the foreground: sleep 30\n", Schema: []byte(schema),
				Output: filepath.Join(dir, "call.out"), Group: group(dir)}
			call, err := f.Start(spec)
			if err != nil {
				t.Fatal(err)
			}
			for giveUp := time.Now().Add(10 * time.Second); !showsACommand(t, f, spec.Output); {
				if time.Now().After(giveUp) {
					t.Fatal("the call's command never showed")
				}
			}
			if _, err := spec.Group.End(5 * time.Second); err != nil {
				t.Fatal(err)
			}
			exited := make(chan error, 1)
			go func() { exited <- call.Wait() }()
			select {
			case err := <-exited:
				if err == nil {
					t.Error("Wait returned no error for a call whose group was ended")
				}
			case <-time.After(5 * time.Second):
				t.Error("the call carried on after its group ended")
				spec.Group.End(5 * time.Second)
			}
		})
	}
}

func TestReadStopsBeforeAHalfWrittenLine(t *testing.T) {
	f := agenttest.New()
	spec, call := start(t, f)
	finish(t, f, spec, call)
	whole, err := os.ReadFile(spec.Output)
	if err != nil {
		t.Fatal(err)
	}
	firstLine := bytes.IndexByte(whole, '\n') + 1
	cut := firstLine + (len(whole)-firstLine)/2
	output := filepath.Join(t.TempDir(), "call.out")
	if err := os.WriteFile(output, whole[:cut], 0o644); err != nil {
		t.Fatal(err)
	}
	events, next, err := f.Read(output, 0)
	if err != nil || len(events) != 1 || next != int64(firstLine) {
		t.Fatalf("reading a line and a half gave %+v and %d (%v), not one event and %d", events, next, err, firstLine)
	}
	if err := os.WriteFile(output, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	events, next, err = f.Read(output, next)
	if err != nil || len(events) != 1 || next != int64(len(whole)) {
		t.Errorf("reading on once the line was whole gave %+v and %d (%v), not one event and %d", events, next, err, len(whole))
	}
}

// showsACommand says whether the output shows a command the call ran.
func showsACommand(t *testing.T, f *agenttest.Fake, output string) bool {
	t.Helper()
	events, _, err := f.Read(output, 0)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(events, func(e agent.Event) bool {
		_, ok := e.(agent.ToolCall)
		return ok
	})
}

// sameReturn says whether e ends a turn as want does, with the same error,
// whatever its usage.
func sameReturn(e agent.Event, want agent.TurnEnded) bool {
	got, ok := e.(agent.TurnEnded)
	if !ok {
		return false
	}
	g, w := got.Return, want.Return
	g.Usage, w.Usage = agent.Usage{}, agent.Usage{}
	return reflect.DeepEqual(g, w)
}
