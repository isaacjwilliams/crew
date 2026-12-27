package worker

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
)

// TestSchemaHasNoDollarKeyword checks Schema meets agent.Spec.Schema's rule
// on a result that nests objects, where a reflector would add $ref and $defs.
func TestSchemaHasNoDollarKeyword(t *testing.T) {
	var schema any
	if err := json.Unmarshal(Schema[Answered](), &schema); err != nil {
		t.Fatal(err)
	}
	if k := dollarKeyword(schema); k != "" {
		t.Errorf("Schema[Answered] has %s", k)
	}
}

// TestSchemaHoldsAReturnToItsResultType checks the schema of Answered, whose
// result nests a slice of objects, a pointer to one and optional fields. It
// takes a return with only a result or only a question, and refuses one that
// leaves out a required field, gives a field the wrong type or has a field
// its type doesn't, at any depth. The fake agent's check stands in for
// Claude Code's.
func TestSchemaHoldsAReturnToItsResultType(t *testing.T) {
	schema := Schema[Answered]()
	for _, ret := range []string{
		`{"result":{"replies":[{"comment":"c1","text":"Done in abc123."}]}}`,
		`{"result":{"replies":[],"split":{"comment":"c1","in_the_way":"","pieces":[{"title":"Docs","gives":"","commits":["abc123"],"takes":"","to_write":"","builds_on":"","why_clean":""}],"recommends":"split"},"split_chosen":"c1"}}`,
		`{"result":{"replies":[],"decided":[{"finding":"1.1","decision":"leave it"},{"finding":"1.2","undone":true}]}}`,
		`{"question":"Split it in two, or review it as it is? I'd split it."}`,
	} {
		if err := agenttest.MeetsSchema(schema, []byte(ret)); err != nil {
			t.Errorf("the schema refuses %s: %v", ret, err)
		}
	}
	for how, ret := range map[string]string{
		"a required field left out":                        `{"result":{"split_chosen":"c1"}}`,
		"a required field left out of an item":             `{"result":{"replies":[{"comment":"c1"}]}}`,
		"a field of the wrong type":                        `{"result":{"replies":"Done."}}`,
		"an item's field of the wrong type":                `{"result":{"replies":[{"comment":1,"text":"Done."}]}}`,
		"a field its type doesn't have":                    `{"result":{"replies":[],"answer":"yes"}}`,
		"a field its type doesn't have, in an item":        `{"result":{"replies":[{"comment":"c1","text":"Done.","answer":"yes"}]}}`,
		"a field its type doesn't have, through a pointer": `{"result":{"replies":[],"split":{"pieces":[],"why":"size"}}}`,
		"a field Return doesn't have":                      `{"answer":"yes"}`,
	} {
		if err := agenttest.MeetsSchema(schema, []byte(ret)); !errors.Is(err, agent.ErrNoResult) {
			t.Errorf("the schema gives %v, not that it refuses, for %s: %s", err, how, ret)
		}
	}
}

// TestSchemaNeedsEachLabelOfAnOutcome checks that the author says of each label
// whether it keeps it. crew reads a label that's left out as dropped.
func TestSchemaNeedsEachLabelOfAnOutcome(t *testing.T) {
	schema := Schema[ReviewAddressed]()
	const ret = `{"result":{"outcomes":[{"finding":1,"verdict":"agree","severity":"nitpick","flipped":false,"pre_existing":false,"repeat":false,"kind":"recorded"}]}}`
	if err := agenttest.MeetsSchema(schema, []byte(ret)); err != nil {
		t.Errorf("the schema refuses %s: %v", ret, err)
	}
	for _, label := range []string{"flipped", "pre_existing", "repeat"} {
		without := strings.Replace(ret, `"`+label+`":false,`, "", 1)
		if err := agenttest.MeetsSchema(schema, []byte(without)); !errors.Is(err, agent.ErrNoResult) {
			t.Errorf("the schema gives %v, not that it refuses, for an outcome without %s: %s", err, label, without)
		}
	}
}

// TestSchemaRefusesANegativeCount checks that an exhale's counts start at 0.
func TestSchemaRefusesANegativeCount(t *testing.T) {
	schema := Schema[Exhaled]()
	for ret, takes := range map[string]bool{
		`{"result":{"raised":0,"taken":0,"kept":""}}`:  true,
		`{"result":{"raised":-1,"taken":0,"kept":""}}`: false,
		`{"result":{"raised":0,"taken":-1,"kept":""}}`: false,
	} {
		if err := agenttest.MeetsSchema(schema, []byte(ret)); (err == nil) != takes {
			t.Errorf("the schema gives %v for %s, want it taken: %t", err, ret, takes)
		}
	}
}

// TestTheJudgeGivesItsReasonBeforeItDecides checks the order of the fields an agent
// is asked for, which is the order it writes them in.
func TestTheJudgeGivesItsReasonBeforeItDecides(t *testing.T) {
	schema := string(JudgementSchema())
	reason, decision := strings.Index(schema, `"reason":{`), strings.Index(schema, `"decision":{`)
	if reason < 0 || decision < reason {
		t.Errorf("the judge's schema is %s, want the reason before the decision", schema)
	}
}

// TestReviewersSchemasRequireEveryFieldOfAReport checks that neither reviewer can
// leave out a field crew would then read as empty. Codex takes no schema with an
// optional field, wherever it is, so only the Claude reviewer's return has any.
func TestReviewersSchemasRequireEveryFieldOfAReport(t *testing.T) {
	for name, tt := range map[string]struct {
		schema   []byte
		optional []string
	}{
		"claude": {Schema[Report](), []string{"question", "result"}},
		"codex":  {CodexSchema(), nil},
	} {
		var schema any
		if err := json.Unmarshal(tt.schema, &schema); err != nil {
			t.Fatal(err)
		}
		if got := optionalFields(schema); !slices.Equal(got, tt.optional) {
			t.Errorf("%s's schema leaves %q out of its objects' required fields, want %q", name, got, tt.optional)
		}
	}
}

// optionalFields are the properties that the objects in schema, at any depth,
// don't require.
func optionalFields(schema any) []string {
	var optional []string
	switch s := schema.(type) {
	case []any:
		for _, v := range s {
			optional = append(optional, optionalFields(v)...)
		}
	case map[string]any:
		properties, _ := s["properties"].(map[string]any)
		required, _ := s["required"].([]any)
		for name := range properties {
			if !slices.Contains(required, any(name)) {
				optional = append(optional, name)
			}
		}
		for _, v := range s {
			optional = append(optional, optionalFields(v)...)
		}
	}
	slices.Sort(optional)
	return optional
}

// TestEachCallsSchemaTakesTheResultItsMovesTake checks each call's schema
// against the moves out of its step, which take the call's result: a result
// of the type they take, with every field set, meets it, and one with none of
// that type's fields doesn't, as it would were the call given no schema.
func TestEachCallsSchemaTakesTheResultItsMovesTake(t *testing.T) {
	for _, s := range EveryStep {
		c, ok := s.(Caller)
		if !ok {
			continue
		}
		results := moveResults(reflect.TypeOf(c))
		if len(results) != 1 {
			t.Errorf("%s's moves take %d result types, not one: %v", c.Name(), len(results), results)
			continue
		}
		result := results[0]
		if result == reflect.TypeFor[Reviewed]() {
			result = reflect.TypeFor[Report]() // crew makes the Reviewed from the reviewers' reports
		}
		ret, err := json.Marshal(map[string]any{"result": filled(result, "text").Interface()})
		if err != nil {
			t.Fatal(err)
		}
		if err := agenttest.MeetsSchema(c.Call().Schema, ret); err != nil {
			t.Errorf("%s's schema refuses a %s: %v", c.Name(), result.Name(), err)
		}
		other := []byte(`{"result":{"answer":"yes"}}`)
		if err := agenttest.MeetsSchema(c.Call().Schema, other); !errors.Is(err, agent.ErrNoResult) {
			t.Errorf("%s's schema gives %v, not that it refuses, for %s", c.Name(), err, other)
		}
	}
}

// moveResults are the result types the moves out of a step of type t take:
// the distinct structs of this package among their first arguments.
func moveResults(t reflect.Type) []reflect.Type {
	var results []reflect.Type
	for m := range t.Methods() {
		if m.Type.NumIn() < 2 {
			continue
		}
		arg := m.Type.In(1)
		if arg.Kind() == reflect.Struct && arg.PkgPath() == t.PkgPath() && !slices.Contains(results, arg) {
			results = append(results, arg)
		}
	}
	return results
}

// dollarKeyword is the first "$" keyword in a schema, or "" when it has none.
func dollarKeyword(v any) string {
	switch v := v.(type) {
	case map[string]any:
		for k, sub := range v {
			if strings.HasPrefix(k, "$") {
				return k
			}
			if k := dollarKeyword(sub); k != "" {
				return k
			}
		}
	case []any:
		for _, sub := range v {
			if k := dollarKeyword(sub); k != "" {
				return k
			}
		}
	}
	return ""
}

// filled is a value of type t with every field set, and one item in every
// slice, as an agent's result has. A string in it is text, or the first word
// of its field's enum.
func filled(t reflect.Type, text string) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			fieldText := text
			if _, words, ok := strings.Cut(t.Field(i).Tag.Get("jsonschema"), "enum="); ok {
				fieldText, _, _ = strings.Cut(words, ",")
			}
			v.Field(i).Set(filled(t.Field(i).Type, fieldText))
		}
	case reflect.Slice:
		v.Set(reflect.Append(v, filled(t.Elem(), text)))
	case reflect.Pointer:
		v.Set(filled(t.Elem(), text).Addr())
	case reflect.String:
		v.SetString(text)
	case reflect.Int:
		v.SetInt(1)
	case reflect.Bool:
		v.SetBool(true)
	default:
		panic("filled has no value for " + t.String())
	}
	return v
}
