package agenttest

import (
	"errors"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

func TestParseRefusesAStepItDoesntKnow(t *testing.T) {
	_, err := parse("Take these steps.\n- Say exactly: hello\n- Dance a jig.\n")
	if err == nil || err.Error() != `the fake agent can't take the step "- Dance a jig."` {
		t.Errorf("parse returned %v", err)
	}
}

func TestMeetsSchema(t *testing.T) {
	object := `{"type":"object","title":"An answer","properties":{"n":{"type":"integer","minimum":1,"maximum":3},` +
		`"tags":{"type":"array","items":{"type":"string"}}},"required":["n"],"additionalProperties":false}`
	for _, c := range []struct {
		name, schema, result string
		want                 error
	}{
		{"a result that meets it", object, `{"n":2,"tags":["a"]}`, nil},
		{"no result", object, ``, agent.ErrNoResult},
		{"a result of another type", object, `[2]`, agent.ErrNoResult},
		{"a number that isn't an integer", object, `{"n":2.5}`, agent.ErrNoResult},
		{"a number below the minimum", object, `{"n":0}`, agent.ErrNoResult},
		{"a number above the maximum", object, `{"n":4}`, agent.ErrNoResult},
		{"a property it requires missing", object, `{"tags":[]}`, agent.ErrNoResult},
		{"a property it doesn't name", object, `{"n":2,"extra":true}`, agent.ErrNoResult},
		{"a property of another type", object, `{"n":2,"tags":"a"}`, agent.ErrNoResult},
		{"an item of another type", object, `{"n":2,"tags":["a",1]}`, agent.ErrNoResult},
		{"a value in the enum", `{"enum":["a",1]}`, `1`, nil},
		{"a value outside the enum", `{"enum":["a",1]}`, `"b"`, agent.ErrNoResult},
		{"one of the types it lists", `{"type":["string","null"]}`, `null`, nil},
		{"a keyword the fake can't check", `{"pattern":"^a"}`, `"a"`, agent.Failed{Why: `the fake agent can't check a schema's "pattern"`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var result []byte
			if c.result != "" {
				result = []byte(c.result)
			}
			if err := MeetsSchema([]byte(c.schema), result); !errors.Is(err, c.want) && err != c.want {
				t.Errorf("MeetsSchema returned %v, not %v", err, c.want)
			}
		})
	}
}
