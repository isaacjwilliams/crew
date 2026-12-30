package worker

import (
	"reflect"
	"slices"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// The side calls each differ; the worker call is shared, so one step stands
// for every step that makes it. Each call's schema is schema_test.go's.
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
		{JudgingResolution{}, Call{Session: SideSession, Model: agent.Light}},
		{ShorteningEvidence{}, Call{Session: SideSession}},
	}
	for _, c := range cases {
		got := c.step.Call()
		got.Schema = nil
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s.Call() = %+v, want %+v", c.step.Name(), got, c.want)
		}
	}
}

func TestWhichStepsRest(t *testing.T) {
	var got []string
	for _, c := range steps {
		if _, rests := c.step.(Resting); rests {
			got = append(got, c.name)
		}
	}
	want := []string{"size-question", "with-user", "blocked", "base-question", "split-chosen", "stopped", "with-reader", "delivered", "abandoned"}
	if !slices.Equal(got, want) {
		t.Errorf("the steps that rest are %q, want %q", got, want)
	}
}

func TestWhichStepsChangeNoCode(t *testing.T) {
	var got []string
	for _, c := range steps {
		if _, changesNone := c.step.(ChangesNoCode); changesNone {
			got = append(got, c.name)
		}
	}
	want := []string{"security-reviewing", "gathering-evidence", "opening-pr", "shortening-evidence", "judging-resolution"}
	if !slices.Equal(got, want) {
		t.Errorf("the steps that change no code are %q, want %q", got, want)
	}
}

func TestOnlyDeliveredAndAbandonedEnd(t *testing.T) {
	for _, c := range steps {
		_, ongoing := c.step.(Ongoing)
		ends := c.name == "delivered" || c.name == "abandoned"
		if ongoing == ends {
			t.Errorf("%s is ongoing: %v, want %v", c.name, ongoing, !ends)
		}
	}
}
