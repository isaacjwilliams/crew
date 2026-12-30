package worker

import (
	"encoding/json"
	"go/types"
	"reflect"
	"testing"
)

// steps holds each step with its own data, and each step another goes back to
// with a nested step of its own, beside the name and data a stepped record
// stores for it. Records are never rewritten, and crew loads the step a task
// is in from them. So a step or a field renamed in Go keeps its stored name.
var steps = []struct {
	step       Step
	name, data string
}{
	{Implementing{}, "implementing", ``},
	{Exhaling{}, "exhaling", ``},
	{CheckingSize{}, "checking-size", ``},
	{ProposingSplit{}, "proposing-split", ``},
	{SizeQuestion{Question: "q1"}, "size-question", `{"question":"q1"}`},
	{Observing{}, "observing", ``},
	{AddressingObserver{}, "addressing-observer", ``},
	{SecurityReviewing{ReviewOwed: true}, "security-reviewing", `{"review_owed":true}`},
	{AddressingSecurity{ReviewOwed: true}, "addressing-security", `{"review_owed":true}`},
	{GatheringEvidence{ReviewOwed: true}, "gathering-evidence", `{"review_owed":true}`},
	{FixingEvidence{ReviewOwed: true}, "fixing-evidence", `{"review_owed":true}`},
	{OpeningPR{TextOnly: true}, "opening-pr", `{"text_only":true}`},
	{ShorteningEvidence{Then: OpeningPR{TextOnly: true}}, "shortening-evidence", `{"then":{"step":"opening-pr","data":{"text_only":true}}}`},
	{Reviewing{Review: 2}, "reviewing", `{"review":2}`},
	{AddressingReview{Review: 2}, "addressing-review", `{"review":2}`},
	{HandingOver{}, "handing-over", ``},
	{WithUser{}, "with-user", ``},
	{MergingBase{}, "merging-base", ``},
	{FixingCI{}, "fixing-ci", ``},
	{Answering{}, "answering", ``},
	{Restacking{Target: "abc123"}, "restacking", `{"target":"abc123"}`},
	{ResolvingRestack{Conflict: Conflict{Was: "abc123", Onto: "def456", Leaves: []string{"789abc"}}}, "resolving-restack",
		`{"conflict":{"was":"abc123","onto":"def456","leaves":["789abc"]}}`},
	{JudgingResolution{Conflict: Conflict{Was: "abc123", Onto: "def456", Merge: true}, Then: GatheringEvidence{}}, "judging-resolution",
		`{"conflict":{"was":"abc123","onto":"def456","merge":true},"then":{"step":"gathering-evidence"}}`},
	{Retargeting{Base: "main"}, "retargeting", `{"base":"main"}`},
	{Resolving{Conflict: Conflict{Was: "abc123", Onto: "def456", Leaves: []string{"789abc"}}, Then: Reviewing{Review: 2}}, "resolving",
		`{"conflict":{"was":"abc123","onto":"def456","leaves":["789abc"]},"then":{"step":"reviewing","data":{"review":2}}}`},
	{Blocked{Question: "q1", Then: Resolving{Conflict: Conflict{Was: "abc123", Onto: "def456", Merge: true}, Then: GatheringEvidence{}}}, "blocked",
		`{"question":"q1","then":{"step":"resolving","data":{"conflict":{"was":"abc123","onto":"def456","merge":true},"then":{"step":"gathering-evidence"}}}}`},
	{BaseQuestion{Question: "q1", Then: Reviewing{Review: 2}}, "base-question",
		`{"question":"q1","then":{"step":"reviewing","data":{"review":2}}}`},
	{SplitChosen{}, "split-chosen", ``},
	{Stopped{Then: AddressingReview{Review: 2}}, "stopped", `{"then":{"step":"addressing-review","data":{"review":2}}}`},
	{Trying{}, "trying", ``},
	{WithReader{Reader: "goal-lead"}, "with-reader", `{"reader":"goal-lead"}`},
	{Delivered{}, "delivered", ``},
	{Abandoned{}, "abandoned", ``},
}

func TestEveryStepIsStoredAndLoadsBackAsItself(t *testing.T) {
	for _, c := range steps {
		data, err := Data(c.step)
		if err != nil {
			t.Fatalf("Data(%#v): %v", c.step, err)
		}
		if c.step.Name() != c.name || string(data) != c.data {
			t.Errorf("%#v is stored as %q with the data %q, want %q with %q: %s. Keep what's stored, whatever it's called in Go.", c.step, c.step.Name(), data, c.name, c.data, onFile)
		}
		got, err := Load(c.name, json.RawMessage(c.data))
		if err != nil {
			t.Fatalf("Load(%q, %s): %v", c.name, c.data, err)
		}
		if !reflect.DeepEqual(got, c.step) {
			t.Errorf("Load(%q, %s) = %#v, want %#v", c.name, c.data, got, c.step)
		}
	}
}

// TestStepsHasEveryStep holds steps to the package's source: every type that
// is a Step has a value there.
func TestStepsHasEveryStep(t *testing.T) {
	pkg := checkedPackage(t)
	step := pkg.Scope().Lookup("Step").Type().Underlying().(*types.Interface)
	listed := map[string]bool{}
	for _, c := range steps {
		listed[reflect.TypeOf(c.step).Name()] = true
	}
	for _, name := range pkg.Scope().Names() {
		o, ok := pkg.Scope().Lookup(name).(*types.TypeName)
		if ok && !types.IsInterface(o.Type()) && types.Implements(o.Type(), step) && !listed[name] {
			t.Errorf("%s is a step with no value in steps", name)
		}
	}
}

func TestLoadRefusesWhatIsntAStep(t *testing.T) {
	cases := []struct {
		name, data, want string
	}{
		{"waiting", ``, `no step is named "waiting"`},
		{"reviewing", `{"review":2,"round":1}`, `step reviewing: json: unknown field "round"`},
		{"blocked", `{"question":"q1","then":{"step":"waiting"}}`, `step blocked: no step is named "waiting"`},
		{"blocked", `{"question":"q1"}`, `step blocked: no step is named ""`},
		{"blocked", `{"question":"q1","then":{"step":"checking-size"}}`, `step blocked: it can't go back to checking-size`},
		{"resolving", `{"then":{"step":"opening-pr"}}`, `step resolving: it can't go back to opening-pr`},
		{"shortening-evidence", `{"then":{"step":"gathering-evidence"}}`, `step shortening-evidence: it can't go back to gathering-evidence`},
	}
	for _, c := range cases {
		_, err := Load(c.name, json.RawMessage(c.data))
		if err == nil || err.Error() != c.want {
			t.Errorf("Load(%q, %s) = %v, want %s", c.name, c.data, err, c.want)
		}
	}
}

func TestDataRefusesAStepWithNothingToGoBackTo(t *testing.T) {
	_, err := Data(Stopped{})
	if want := "step stopped: it has no step to go back to"; err == nil || err.Error() != want {
		t.Errorf("Data(Stopped{}) = %v, want %s", err, want)
	}
}
