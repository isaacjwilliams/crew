package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
)

// A call that answers gives back the agent's answer, and leaves no output
// behind.
func TestAnswerIsTheAgentsAnswer(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	a := agenttest.New()
	a.Then(agenttest.Answers("Nothing to dig into."))
	got, err := (&Crew{}).answer(context.Background(), a, agent.Spec{Group: proc.Group{Dir: t.TempDir()}})
	if got != "Nothing to dig into." || err != nil {
		t.Errorf("answer = %q, %v; want the agent's answer", got, err)
	}
	if left, _ := filepath.Glob(filepath.Join(os.TempDir(), "crew-call-*")); len(left) > 0 {
		t.Errorf("answer left %q behind", left)
	}
}

// A call whose turn fails gives an error with the agent's words on why, and
// keeps its output, which the error names.
func TestAnswerSaysWhyTheTurnFailed(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	a := agenttest.New()
	a.Then(agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}))
	_, err := (&Crew{}).answer(context.Background(), a, agent.Spec{Group: proc.Group{Dir: t.TempDir()}})
	left, _ := filepath.Glob(filepath.Join(os.TempDir(), "crew-call-*"))
	if err == nil || len(left) != 1 || !strings.Contains(err.Error(), "API Error: 529 Overloaded") || !strings.Contains(err.Error(), left[0]) {
		t.Errorf("answer's error = %v, with %q left; want the agent's words and the output it kept", err, left)
	}
}

// Ending answer's context ends the call's group, and answer returns once the
// call has exited.
func TestEndingTheContextEndsTheCall(t *testing.T) {
	a := agenttest.New()
	a.Then(agenttest.Holds())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := (&Crew{}).answer(ctx, a, agent.Spec{Group: proc.Group{Dir: t.TempDir()}, Output: filepath.Join(t.TempDir(), "output")})
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Error("answer gave no error for a call its context ended")
		}
	case <-time.After(time.Minute):
		t.Fatal("answer didn't return after its context ended")
	}
}

// agentAnswering gives c an agent whose next call answers text, and returns it, so
// a test can read what crew asked of it (Started).
func agentAnswering(c *Crew, text string) *agenttest.Fake {
	a := agenttest.New()
	a.Then(agenttest.Answers(text))
	c.agent = a
	return a
}

// inALeadsSession sets the variables a lead's session has, which a call crew
// starts there mustn't inherit (theCall).
func inALeadsSession(t *testing.T) {
	t.Setenv("CLAUDECODE", "1")
	t.Setenv("CREW_PROJECT", "p")
	t.Setenv("CREW_LEAD_FINGERPRINT", "abc")
}

// theCall is the one call of Claude Code's that a test's crew started, with
// its arguments after those every such call starts with. Each runs, as
// claude always has under crew, with crew's bin first on its PATH, and none
// of the variables of the session crew ran in (inALeadsSession).
func theCall(t *testing.T, f testCrew) fakeCall {
	t.Helper()
	if len(f.fakes.claude.Calls) != 1 {
		t.Fatalf("crew started %d calls of claude's, want 1: %v", len(f.fakes.claude.Calls), f.fakes.claude.Calls)
	}
	call := f.fakes.claude.Calls[0]
	every := []string{"-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--replay-user-messages", "--forward-subagent-text", "--session-id", "*"}
	if _, ok := match(call.Args[:min(len(call.Args), len(every))], every...); !ok {
		t.Fatalf("claude ran with %q, want it to start with %q", call.Args, every)
	}
	call.Args = call.Args[len(every):]
	bin := "PATH=" + f.path("bin") + string(os.PathListSeparator)
	if !slices.ContainsFunc(call.Env, func(e string) bool { return strings.HasPrefix(e, bin) }) {
		t.Errorf("claude's PATH doesn't start with crew's bin: %q", call.Env)
	}
	for _, name := range []string{"CLAUDECODE", "CREW_PROJECT", "CREW_LEAD_FINGERPRINT"} {
		if slices.ContainsFunc(call.Env, func(e string) bool { return strings.HasPrefix(e, name+"=") }) {
			t.Errorf("claude's environment has %s", name)
		}
	}
	return call
}
