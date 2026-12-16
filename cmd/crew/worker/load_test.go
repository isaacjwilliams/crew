package worker

import (
	"encoding/json"
	"go/types"
	"reflect"
	"testing"
)

// steps holds each step with its own data, and each step another goes back to
// with a nested step of its own.
var steps = []Step{
	Implementing{}, Exhaling{}, CheckingSize{}, ProposingSplit{},
	SizeQuestion{Plan: plan},
	Observing{}, AddressingObserver{}, SecurityReviewing{}, AddressingSecurity{},
	GatheringEvidence{ReviewOwed: true}, FixingEvidence{ReviewOwed: true}, OpeningPR{},
	Reviewing{Review: 2}, AddressingReview{Review: 2},
	HandingOver{}, WithUser{}, MergingBase{}, FixingCI{}, Answering{},
	Restacking{Target: "abc123"}, ResolvingRestack{},
	JudgingResolution{Then: GatheringEvidence{}}, Retargeting{Base: "main"},
	Resolving{Then: Reviewing{Review: 2}},
	Blocked{Question: "q1", Then: Resolving{Then: GatheringEvidence{}}},
	SplitChosen{},
	Stopped{Then: AddressingReview{Review: 2}},
	Trying{}, Delivered{}, Abandoned{},
}

func TestEveryStepLoadsBackAsItself(t *testing.T) {
	for _, s := range steps {
		data, err := Data(s)
		if err != nil {
			t.Fatalf("Data(%#v): %v", s, err)
		}
		got, err := Load(s.Name(), data)
		if err != nil {
			t.Fatalf("Load(%q, %s): %v", s.Name(), data, err)
		}
		if !reflect.DeepEqual(got, s) {
			t.Errorf("Load(%q, %s) = %#v, want %#v", s.Name(), data, got, s)
		}
	}
}

// TestStepsHasEveryStep holds steps to the package's source: every type that
// is a Step has a value there.
func TestStepsHasEveryStep(t *testing.T) {
	pkg := checkedPackage(t)
	step := pkg.Scope().Lookup("Step").Type().Underlying().(*types.Interface)
	listed := map[string]bool{}
	for _, s := range steps {
		listed[reflect.TypeOf(s).Name()] = true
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
