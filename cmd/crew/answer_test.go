package main

import (
	"context"
	"os"
	"path/filepath"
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
