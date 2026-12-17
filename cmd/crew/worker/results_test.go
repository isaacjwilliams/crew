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

func TestParseReturnRefusals(t *testing.T) {
	for name, c := range map[string]struct{ ret, refusal string }{
		"a field the result doesn't have": {`{"result":{"findings":[],"why":"x"}}`, `it isn't what the step asks for: json: unknown field "why"`},
		"both":                            {`{"result":{"findings":[]},"question":"Which?"}`, "it holds both a result and a question"},
		"neither":                         {`{}`, "it holds neither a result nor a question"},
		"a blank question":                {`{"question":" "}`, "it holds neither a result nor a question"},
	} {
		if _, err := ParseReturn[Observed]([]byte(c.ret)); err == nil || err.Error() != c.refusal {
			t.Errorf("%s: ParseReturn says %v, want %s", name, err, c.refusal)
		}
	}
}
