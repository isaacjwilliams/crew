package worker

import (
	"reflect"
	"testing"
)

func TestParseReturnReadsAResultOrAQuestion(t *testing.T) {
	for name, c := range map[string]struct {
		ret  string
		want Return[Observed]
	}{
		"a result":   {`{"result":{"findings":["a typo"]}}`, Return[Observed]{Result: &Observed{Findings: []string{"a typo"}}}},
		"a question": {`{"question":"Which tier?"}`, Return[Observed]{Question: "Which tier?"}},
	} {
		if got, err := ParseReturn[Observed]([]byte(c.ret)); err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: ParseReturn = %+v, %v; want %+v", name, got, err, c.want)
		}
	}
}

// A refused return is still read as far as it goes.
func TestParseReturnRefusals(t *testing.T) {
	typo := &Observed{Findings: []string{"a typo"}}
	for name, c := range map[string]struct {
		ret, refusal string
		read         Return[Observed]
	}{
		"a field the result doesn't have": {`{"result":{"why":"x","findings":["a typo"]}}`, `it isn't what the step asks for: json: unknown field "why"`, Return[Observed]{Result: typo}},
		"both":                            {`{"result":{"findings":["a typo"]},"question":"Which?"}`, "it holds both a result and a question", Return[Observed]{Result: typo, Question: "Which?"}},
		"neither":                         {`{}`, "it holds neither a result nor a question", Return[Observed]{}},
		"a blank question":                {`{"question":" "}`, "it holds neither a result nor a question", Return[Observed]{Question: " "}},
	} {
		got, err := ParseReturn[Observed]([]byte(c.ret))
		if err == nil || err.Error() != c.refusal {
			t.Errorf("%s: ParseReturn says %v, want %s", name, err, c.refusal)
		}
		if !reflect.DeepEqual(got, c.read) {
			t.Errorf("%s: ParseReturn read %+v, want %+v", name, got, c.read)
		}
	}
}
