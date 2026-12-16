package worker

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// The side calls each differ; the worker call is shared, so one step stands
// for every step that makes it.
func TestEachCallerMakesTheDesignsCall(t *testing.T) {
	cases := []struct {
		step Caller
		want Call
	}{
		{Implementing{}, Call{Role: agent.Implementer, Session: WorkerSession}},
		{Observing{}, Call{Role: agent.Observer, Session: SideSession, Model: agent.Light}},
		{SecurityReviewing{}, Call{Role: agent.Implementer, Session: SideSession}},
		{Reviewing{}, Call{Role: agent.Reviewer, Session: SideSession}},
		{ResolvingRestack{}, Call{Role: agent.Implementer, Session: SideSession, Model: agent.Light}},
		{JudgingResolution{}, Call{Role: agent.Reviewer, Session: SideSession, Model: agent.Light}},
	}
	for _, c := range cases {
		if got := c.step.Call(); got != c.want {
			t.Errorf("%s.Call() = %+v, want %+v", c.step.Name(), got, c.want)
		}
	}
}
