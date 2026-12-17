package worker

import (
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
)

// results are the result type of each step that makes a call, by its name.
// They restate what each Call() passes to Schema, so the tests check the
// schema each call carries against the type the step should return.
var results = map[string]any{
	"implementing":        Implemented{},
	"exhaling":            Exhaled{},
	"proposing-split":     SplitPlan{},
	"observing":           Observed{},
	"addressing-observer": Addressed{},
	"security-reviewing":  SecurityReviewed{},
	"addressing-security": Addressed{},
	"gathering-evidence":  Gathered{},
	"fixing-evidence":     Fixed{},
	"opening-pr":          PRText{},
	"reviewing":           Reviewed{},
	"addressing-review":   ReviewAddressed{},
	"fixing-ci":           CIExplained{},
	"answering":           Answered{},
	"resolving-restack":   Resolved{},
	"judging-resolution":  ResolutionJudged{},
	"resolving":           Resolved{},
	"trying":              Concluded{},
}

// callers are the steps that make a call.
func callers() []Caller {
	var cs []Caller
	for _, s := range everyStep {
		if c, ok := s.(Caller); ok {
			cs = append(cs, c)
		}
	}
	return cs
}

// TestEveryCallsSchemaIsOneClaudeCodeAccepts holds each call's schema to the
// shape Claude Code 2.1.333 was found to accept (ARCHITECTURE.md, under
// "Assumptions about outside tools"): no "$" keyword at all. It
// refuses a draft 2020-12 or 2019-09 $schema, and the agent shouldn't have to
// follow a $ref.
func TestEveryCallsSchemaIsOneClaudeCodeAccepts(t *testing.T) {
	for _, c := range callers() {
		var schema any
		if err := json.Unmarshal(c.Call().Schema, &schema); err != nil {
			t.Fatalf("%s's schema: %v", c.Name(), err)
		}
		if k := dollarKeyword(schema); k != "" {
			t.Errorf("%s's schema has %s", c.Name(), k)
		}
	}
}

// TestEveryCallsSchemaHoldsAReturnToItsResultType checks each call's schema
// takes a return with only a result of the step's type, or only a question,
// and refuses a result that breaks the type anywhere in it: a required field
// left out, a field of the wrong type, or a field the type doesn't have. The
// fake agent's check stands in for Claude Code's.
func TestEveryCallsSchemaHoldsAReturnToItsResultType(t *testing.T) {
	for _, c := range callers() {
		result, ok := results[c.Name()]
		if !ok {
			t.Errorf("%s makes a call, and results has no result for it", c.Name())
			continue
		}
		schema := c.Call().Schema
		typ := reflect.TypeOf(result)
		filled := asJSON(t, filled(typ).Interface())
		for _, ret := range []map[string]any{
			{"result": filled},
			{"question": "Split it in two, or review it as it is? I'd split it."},
		} {
			if err := agenttest.MeetsSchema(schema, marshal(t, ret)); err != nil {
				t.Errorf("%s's schema refuses %v: %v", c.Name(), ret, err)
			}
		}
		for _, b := range broken(typ, filled, "result") {
			ret := marshal(t, map[string]any{"result": b.result})
			if err := agenttest.MeetsSchema(schema, ret); !errors.Is(err, agent.ErrNoResult) {
				t.Errorf("%s's schema gives %v, not that it refuses, for a result where %s: %s", c.Name(), err, b.how, ret)
			}
		}
	}
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// asJSON is v as encoding/json decodes it into an any.
func asJSON(t *testing.T, v any) any {
	t.Helper()
	var j any
	if err := json.Unmarshal(marshal(t, v), &j); err != nil {
		t.Fatal(err)
	}
	return j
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
// slice, as an agent's result has.
func filled(t reflect.Type) reflect.Value {
	v := reflect.New(t).Elem()
	switch t.Kind() {
	case reflect.Struct:
		for i := range t.NumField() {
			v.Field(i).Set(filled(t.Field(i).Type))
		}
	case reflect.Slice:
		v.Set(reflect.Append(v, filled(t.Elem())))
	case reflect.Pointer:
		v.Set(filled(t.Elem()).Addr())
	case reflect.String:
		v.SetString("text")
	case reflect.Int:
		v.SetInt(1)
	case reflect.Bool:
		v.SetBool(true)
	default:
		panic("filled has no value for " + t.String())
	}
	return v
}

// A breakage is a JSON value that breaks its type in one way, which how says.
type breakage struct {
	how    string
	result any
}

// broken breaks v, a JSON value of type t named at, every way its schema
// must refuse, one way to a breakage: in each object, each field the type
// requires left out, each field given a value of the wrong type, and a field
// the type doesn't have; and the same inside each field and each item.
func broken(t reflect.Type, v any, at string) []breakage {
	switch t.Kind() {
	case reflect.Pointer:
		return broken(t.Elem(), v, at)
	case reflect.Slice:
		var bs []breakage
		for _, b := range broken(t.Elem(), v.([]any)[0], at+"[0]") {
			bs = append(bs, breakage{b.how, []any{b.result}})
		}
		return bs
	case reflect.Struct:
	default:
		return nil
	}
	obj := v.(map[string]any)
	with := func(k string, sub any) map[string]any {
		o := maps.Clone(obj)
		o[k] = sub
		return o
	}
	bs := []breakage{{at + " has a field its type doesn't", with("unknown", "text")}}
	for f := range t.Fields() {
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if opts != "omitempty" { // invopop requires every field without it
			o := maps.Clone(obj)
			delete(o, name)
			bs = append(bs, breakage{at + "." + name + " is left out", o})
		}
		wrong := any("text") // a string is the wrong type for anything but a string
		if f.Type.Kind() == reflect.String {
			wrong = 1.0
		}
		bs = append(bs, breakage{at + "." + name + " has the wrong type", with(name, wrong)})
		for _, b := range broken(f.Type, obj[name], at+"."+name) {
			bs = append(bs, breakage{b.how, with(name, b.result)})
		}
	}
	return bs
}
