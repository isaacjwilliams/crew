package agenttest_test

import (
	"bytes"
	"crypto/rand"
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
	return startOn(t, f, "- Say exactly: the prompt's own step\n")
}

// startOn starts a call on f with prompt.
func startOn(t *testing.T, f *agenttest.Fake, prompt string) (agent.Spec, agent.Call) {
	t.Helper()
	dir := t.TempDir()
	spec := agent.Spec{
		Session: "a-session",
		Prompt:  prompt,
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
	events, _, readErr := f.Read(spec, 0)
	if readErr != nil {
		t.Fatal(readErr)
	}
	return err, events
}

// A scripted outcome takes the prompt's place, so the prompt may be any text,
// a line that looks like a step the Fake doesn't know included.
func TestAScriptedCallTakesAnyPrompt(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Returns(`{"answer":"yes"}`))
	dir := t.TempDir()
	spec := agent.Spec{Session: "a-session", Prompt: "- Fix the bug.\n", Schema: []byte(schema), Output: filepath.Join(dir, "call.out"), Group: group(dir)}
	call, err := f.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err, _ := finish(t, f, spec, call); err != nil {
		t.Error(err)
	}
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
	if !justOneTurn(events, ended) {
		t.Errorf("the call wrote %+v, not just one turn that ended with the result", events)
	}
}

// An agent may leave its message empty there, so a test that read one from the
// Fake would rely on words the real agent never sends.
func TestATurnsMessageIsEmptyBesideAResult(t *testing.T) {
	for _, c := range []struct{ name, result, message string }{
		{"a result that meets the schema", `{"answer":"yes"}`, ""},
		{"a result that doesn't", `{"answer":4}`, "otter"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, dir := agenttest.New(), t.TempDir()
			spec := agent.Spec{Session: "a-session", Prompt: "- Say exactly: otter\n- Return this result: " + c.result + "\n",
				Schema: []byte(schema), Output: filepath.Join(dir, "call.out"), Group: group(dir)}
			call, err := f.Start(spec)
			if err != nil {
				t.Fatal(err)
			}
			_, events := finish(t, f, spec, call)
			ended, ok := events[len(events)-1].(agent.TurnEnded)
			if !ok || ended.Return.Message != c.message {
				t.Errorf("the call wrote %+v, want it to end a turn with the message %q", events, c.message)
			}
		})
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
			if !justOneTurn(events, ended) {
				t.Errorf("the call wrote %+v, not just one turn that ended with %#v", events, err)
			}
		})
	}
}

func TestGivesUpWithAReason(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.GivesUp("the branch is gone"))
	spec, call := start(t, f)
	err, events := finish(t, f, spec, call)
	if err != nil {
		t.Fatal(err)
	}
	ended := agent.TurnEnded{Return: agent.Return{Err: agent.ErrNoResult, Message: "the branch is gone", Session: "a-session", Turns: 1}}
	if !justOneTurn(events, ended) {
		t.Errorf("the call wrote %+v, not just one turn that ended with the reason", events)
	}
}

// A real call takes a turn as each of its background tasks finishes, even past
// its closed input (the live check L5 in plans/worker-state-machine.md).
func TestReturnsAgainOnceItsBackgroundSubagentIsDone(t *testing.T) {
	for name, closesFirst := range map[string]bool{
		"the input closed while the subagent worked": true,
		"the input still open":                       false,
	} {
		t.Run(name, func(t *testing.T) {
			f, done := agenttest.New(), make(chan struct{})
			f.Then(agenttest.ReturnsThenAgain(`{"answer":"first"}`, `{"answer":"second"}`, done))
			spec, call := start(t, f)
			awaitResults(t, f, spec, `{"answer":"first"}`)
			if closesFirst {
				if err := call.CloseInput(); err != nil {
					t.Fatal(err)
				}
			}
			close(done)
			awaitResults(t, f, spec, `{"answer":"first"}`, `{"answer":"second"}`)
			if err, _ := finish(t, f, spec, call); err != nil {
				t.Error(err)
			}
		})
	}
}

// Background work that ends between turns starts a turn with nothing to do, and
// the call isn't done until that turn is over.
func TestBackgroundWorkThatEndsBetweenTurnsStartsATurnWithNothingToDo(t *testing.T) {
	requireGroups(t)
	f := agenttest.New()
	spec, call := startOn(t, f, "- Run this command in the background, and go on without waiting for it: sleep 0.2\n"+
		"- Return, as the answer, just the word yes.\n")
	err, events := finish(t, f, spec, call)
	if err != nil {
		t.Fatal(err)
	}
	returned := slices.IndexFunc(events, func(e agent.Event) bool { _, ok := e.(agent.TurnEnded); return ok })
	var progress agent.Progress
	for i, e := range events {
		progress.Add(e)
		if last := i == len(events)-1; progress.Done() != last {
			t.Errorf("after event %d of %d, done is %v: %+v", i+1, len(events), progress.Done(), events)
		}
	}
	if want := []agent.Event{agent.TurnBegan{}, agent.Told{ID: "tool-1"}, agent.TurnEmpty{}}; !slices.Equal(events[returned+2:], want) {
		t.Errorf("once the turn returned and the work ended, the call wrote %+v, want %+v", events[returned+2:], want)
	}
}

// A turn that's interrupted takes in nothing, so the background work that ended
// during it starts a turn.
func TestBackgroundWorkThatEndsInAnInterruptedTurnStartsATurn(t *testing.T) {
	requireGroups(t)
	f := agenttest.New()
	spec, call := startOn(t, f, "- Run this command in the background, and go on without waiting for it: sleep 0.2\n"+
		"- Run this command in the foreground: sleep 60\n")
	ended := func() bool {
		events, _, err := f.Read(spec, 0)
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(events, func(e agent.Event) bool {
			b, ok := e.(agent.Background)
			return ok && len(b.Running) == 0
		})
	}
	for deadline := time.Now().Add(10 * time.Second); !ended(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the background command didn't end")
		}
	}
	if err := call.Interrupt(); err != nil {
		t.Fatal(err)
	}
	_, events := finish(t, f, spec, call)
	want := []agent.Event{agent.TurnBegan{}, agent.Told{ID: "tool-1"}, agent.TurnEmpty{}}
	if last := events[len(events)-3:]; !slices.Equal(last, want) {
		t.Errorf("the call ended with %+v, want %+v", last, want)
	}
}

// awaitResults waits for as many turns to end as it's given results, and
// checks that they returned those.
func awaitResults(t *testing.T, f *agenttest.Fake, spec agent.Spec, want ...string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		events, _, err := f.Read(spec, 0)
		if err != nil {
			t.Fatal(err)
		}
		got := results(events)
		if slices.Equal(got, want) {
			return
		}
		if len(got) >= len(want) || time.Now().After(deadline) {
			t.Fatalf("the call returned %q, want %q", got, want)
		}
	}
}

// results are the results of the turns that ended among events.
func results(events []agent.Event) []string {
	var rs []string
	for _, e := range events {
		if e, ok := e.(agent.TurnEnded); ok {
			rs = append(rs, string(e.Return.Result))
		}
	}
	return rs
}

func TestExitsWithoutEndingItsTurn(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Exits())
	spec, call := start(t, f)
	if err := call.Wait(); err == nil {
		t.Error("Wait returned no error for a call that exited in the middle of its turn")
	}
	if events, _, err := f.Read(spec, 0); err != nil || !slices.Equal(events, []agent.Event{agent.TurnBegan{}}) {
		t.Errorf("the call wrote %+v (%v), not just its turn's start", events, err)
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
	if !justOneTurn(events, ended) {
		t.Errorf("the call wrote %+v, not just one turn that ended with the queued result", events)
	}
}

// A new call under a session the Fake has runs nothing, and exits with an
// error. The Contract's A15 holds it to saying why.
func TestANewCallInASessionInUseRunsNothing(t *testing.T) {
	f := agenttest.New()
	spec, call := start(t, f)
	finish(t, f, spec, call)
	spec.Output = filepath.Join(t.TempDir(), "again.out")
	again, err := f.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	err, events := finish(t, f, spec, again)
	if err == nil {
		t.Error("the call exited with no error")
	}
	if slices.ContainsFunc(events, func(e agent.Event) bool { _, ok := e.(agent.TurnEnded); return ok }) {
		t.Errorf("the call wrote %+v, ending a turn", events)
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
	events, _, err := f.Read(spec, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if _, ok := e.(agent.TurnEnded); ok {
			t.Errorf("the call ended its turn: %+v", events)
		}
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
	lastLine := bytes.LastIndexByte(whole[:len(whole)-1], '\n') + 1
	cut := lastLine + (len(whole)-lastLine)/2
	spec.Output = filepath.Join(t.TempDir(), "call.out")
	if err := os.WriteFile(spec.Output, whole[:cut], 0o644); err != nil {
		t.Fatal(err)
	}
	events, next, err := f.Read(spec, 0)
	if err != nil || next != int64(lastLine) {
		t.Fatalf("with its last line half written, reading gave %+v and %d (%v), not all before it and %d", events, next, err, lastLine)
	}
	if err := os.WriteFile(spec.Output, whole, 0o644); err != nil {
		t.Fatal(err)
	}
	events, next, err = f.Read(spec, next)
	if err != nil || len(events) != 1 || next != int64(len(whole)) {
		t.Errorf("reading on once the line was whole gave %+v and %d (%v), not one event and %d", events, next, err, len(whole))
	}
}

// A session resumed on another model keeps what each model spent apart, and
// what the first spent stays as it was.
func TestAResumeOnAnotherModelKeepsEachModelsSpendApart(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Returns(`{"answer":"yes"}`))
	spec, call := start(t, f)
	_, events := finish(t, f, spec, call)
	first := lastUsage(t, events).Models[""]

	f.Then(agenttest.Returns(`{"answer":"yes"}`))
	spec.Resume, spec.Model, spec.Output = true, agent.Light, filepath.Join(t.TempDir(), "resume.out")
	call, err := f.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	_, events = finish(t, f, spec, call)
	models := lastUsage(t, events).Models
	if len(models) != 2 || models[""] != first || models[agent.Light].Input == 0 {
		t.Errorf("the resume's usage holds %+v, want the first call's %+v under \"\" and the resume's own under %q", models, first, agent.Light)
	}
}

// A subagent's spend is under the model it runs on, beside the call's own.
func TestASubagentOnAnotherModelSpendsUnderIt(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.ReturnsAfterSubagent(agent.Light, "looked", `{"answer":"yes"}`))
	spec, call := start(t, f)
	_, events := finish(t, f, spec, call)
	want := map[string]agent.Spend{
		"":          agenttest.Spent(len(spec.Prompt), len(`{"answer":"yes"}`)),
		agent.Light: agenttest.Spent(0, len("looked")),
	}
	if got := lastUsage(t, events).Models; !reflect.DeepEqual(got, want) {
		t.Errorf("the call's usage holds %+v, want %+v", got, want)
	}
}

// The fake's sessions go cold as Claude Code's do: idle past an hour, with a
// context of 100,000 tokens or more.
func TestASessionIsColdIdlePastAnHourWithABigContext(t *testing.T) {
	for _, c := range []struct {
		name   string
		idle   time.Duration
		tokens int
		want   bool
	}{
		{"just past the hour, at 100k", time.Hour + time.Second, 100_000, true},
		{"an hour to the second, with a big context", time.Hour, 150_000, false},
		{"idle for hours, just under 100k", 9 * time.Hour, 99_999, false},
	} {
		if got := agenttest.New().Cold(c.idle, c.tokens); got != c.want {
			t.Errorf("%s: Cold = %v, want %v", c.name, got, c.want)
		}
	}
}

// A session's totals count an earlier call only once it has exited of its own
// accord, as agent.Usage has it: a call that died after its turn ended is left
// out, and one whose turn reported totals of zero is counted.
func TestASessionsTotalsCountTheCallsThatExitedOfTheirOwnAccord(t *testing.T) {
	const yes, no = `{"answer":"yes"}`, `{"answer":"no, not at all"}`
	f := agenttest.New()
	f.Then(agenttest.Returns(yes))
	spec, call := start(t, f)
	finish(t, f, spec, call)
	first := agenttest.Spent(len(spec.Prompt), len(yes))

	resume := func(outcome agenttest.Outcome) (error, agent.Usage) {
		f.Then(outcome)
		spec := spec
		spec.Resume, spec.Output = true, filepath.Join(t.TempDir(), "resume.out")
		call, err := f.Start(spec)
		if err != nil {
			t.Fatal(err)
		}
		err, events := finish(t, f, spec, call)
		return err, lastUsage(t, events)
	}
	own := agenttest.Spent(len(spec.Prompt), len(no))
	if err, usage := resume(agenttest.ReturnsThenDies(no)); err == nil || usage.Models[""] != first.Plus(own) {
		t.Errorf("a call that dies after it returns exited with %v and reported %+v, want an error and %+v", err, usage.Models, first.Plus(own))
	}
	if _, usage := resume(agenttest.Returns(no)); usage.Models[""] != first.Plus(own) {
		t.Errorf("the call after one that died reported %+v, want the first call's and its own, %+v", usage.Models, first.Plus(own))
	}
	if err, usage := resume(agenttest.ReturnsWithNoUsage(no)); err != nil || usage.Models[""] != (agent.Spend{}) {
		t.Errorf("a call with no usage exited with %v and reported %+v, want no error and \"\" at zero", err, usage.Models)
	}
	if _, usage := resume(agenttest.Returns(no)); usage.Models[""] != first.Plus(own).Plus(own).Plus(own) {
		t.Errorf("the call after one with no usage reported %+v, want what each call but the one that died spent", usage.Models)
	}
}

// lastUsage is the usage of the last turn's end among events.
func lastUsage(t *testing.T, events []agent.Event) agent.Usage {
	t.Helper()
	for _, e := range slices.Backward(events) {
		if ended, ok := e.(agent.TurnEnded); ok {
			return ended.Return.Usage
		}
	}
	t.Fatalf("no turn ended in %+v", events)
	return agent.Usage{}
}

// showsACommand says whether the output of the call spec started shows a
// command it ran.
func showsACommand(t *testing.T, f *agenttest.Fake, spec agent.Spec) bool {
	t.Helper()
	events, _, err := f.Read(spec, 0)
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(events, func(e agent.Event) bool {
		_, ok := e.(agent.ToolCall)
		return ok
	})
}

// justOneTurn says whether events are a turn that ends as want does, and
// nothing else.
func justOneTurn(events []agent.Event, want agent.TurnEnded) bool {
	return len(events) == 2 && events[0] == agent.TurnBegan{} && sameReturn(events[1], want)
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

// A Fake holds only the sessions it started, so it can't resume another. The
// Contract's A13 holds it to how that call ends; this is what the Fake says
// of it besides: its turn's end names the session, with no turns run.
func TestAFakeCantResumeASessionItDoesntHave(t *testing.T) {
	f := agenttest.New()
	f.Then(agenttest.Returns(`{"answer":"yes"}`))
	dir := t.TempDir()
	spec := agent.Spec{Session: "a-session", Resume: true, Prompt: "- Say exactly: hello\n", Schema: []byte(schema),
		Output: filepath.Join(dir, "call.out"), Group: group(dir)}
	call, err := f.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := call.CloseInput(); err != nil {
		t.Fatal(err)
	}
	_, events := finish(t, f, spec, call)
	if len(events) == 0 {
		t.Fatal("the call wrote nothing")
	}
	if ended, ok := events[0].(agent.TurnEnded); !ok || ended.Return.Session != "a-session" || ended.Return.Turns != 0 {
		t.Errorf("the call wrote %+v, not a turn's end in session a-session with no turns", events)
	}

	t.Run("and takes no outcome", func(t *testing.T) {
		spec, call := start(t, f)
		_, events := finish(t, f, spec, call)
		if got := results(events); !slices.Equal(got, []string{`{"answer":"yes"}`}) {
			t.Errorf("the next call wrote %+v, not the queued result", events)
		}
	})
}

// A file step reaches only the call's group directory and its Dirs, and a
// copy is refused when either end is outside them.
func TestFileStepsReachOnlyTheGroupDirAndTheDirs(t *testing.T) {
	dir, granted, other := t.TempDir(), t.TempDir(), t.TempDir()
	for _, d := range []string{dir, granted, other} {
		if err := os.WriteFile(filepath.Join(d, "seed"), []byte("seed"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name, step, made string
		wantMade         bool
	}{
		{"a read from a granted directory", read(filepath.Join(granted, "seed"), filepath.Join(dir, "copy")), filepath.Join(dir, "copy"), true},
		{"a read from another directory", read(filepath.Join(other, "seed"), filepath.Join(dir, "copy")), filepath.Join(dir, "copy"), false},
		{"a write to a granted directory", write(filepath.Join(granted, "word")), filepath.Join(granted, "word"), true},
		{"a write to another directory", write(filepath.Join(other, "word")), filepath.Join(other, "word"), false},
		{"a copy to another directory", read(filepath.Join(granted, "seed"), filepath.Join(other, "copy")), filepath.Join(other, "copy"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := t.TempDir()
			f := agenttest.New()
			spec := agent.Spec{Session: "a-session", Prompt: tc.step + "\n", Dirs: []string{granted},
				Output: filepath.Join(out, "call.out"), Group: group(dir)}
			call, err := f.Start(spec)
			if err != nil {
				t.Fatal(err)
			}
			finish(t, f, spec, call)
			_, err = os.Stat(tc.made)
			if made := err == nil; made != tc.wantMade {
				t.Errorf("%s exists: %v, want %v", tc.made, made, tc.wantMade)
			}
			os.Remove(tc.made)
		})
	}
}

func read(src, dst string) string {
	return "- Using your file tools, not a command, read the file `" + src + "` and write what it holds to the file `" + dst + "`."
}

func write(path string) string {
	return "- Using your file tools, not a command, write the word word to the file `" + path + "`."
}
