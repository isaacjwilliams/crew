package worker

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// results are the result type of each step that makes a call, by its name.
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
// shape Claude Code 2.1.333 was found to accept: no "$" keyword at all. It
// refuses a draft 2020-12 or 2019-09 $schema, and the agent shouldn't have to
// follow a $ref.
func TestEveryCallsSchemaIsOneClaudeCodeAccepts(t *testing.T) {
	for _, c := range callers() {
		if k := dollarKeyword(schemaOf(t, c)); k != "" {
			t.Errorf("%s's schema has %s", c.Name(), k)
		}
	}
}

// TestEveryCallsSchemaHoldsAReturnToItsResultType checks each call's schema
// takes a return with only a result of the step's type, or only a question,
// and refuses a result that breaks the type anywhere in it: a required field
// left out, a field of the wrong type, or a field the type doesn't have.
func TestEveryCallsSchemaHoldsAReturnToItsResultType(t *testing.T) {
	for _, c := range callers() {
		result, ok := results[c.Name()]
		if !ok {
			t.Errorf("%s makes a call, and results has no result for it", c.Name())
			continue
		}
		schema := schemaOf(t, c)
		typ := reflect.TypeOf(result)
		filled := asJSON(t, filled(typ).Interface())
		for _, ret := range []map[string]any{
			{"result": filled},
			{"question": "Split it in two, or review it as it is? I'd split it."},
		} {
			if err := meets(ret, schema); err != nil {
				t.Errorf("%s's schema refuses %v: %v", c.Name(), ret, err)
			}
		}
		for _, b := range broken(typ, filled, "result") {
			if meets(map[string]any{"result": b.result}, schema) == nil {
				t.Errorf("%s's schema takes a result where %s: %v", c.Name(), b.how, b.result)
			}
		}
	}
}

func schemaOf(t *testing.T, c Caller) map[string]any {
	t.Helper()
	var schema map[string]any
	if err := json.Unmarshal(c.Call().Schema, &schema); err != nil {
		t.Fatalf("%s's schema: %v", c.Name(), err)
	}
	return schema
}

// asJSON is v as encoding/json decodes it into an any.
func asJSON(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var j any
	if err := json.Unmarshal(b, &j); err != nil {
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
		if opts != "omitempty" {
			o := maps.Clone(obj)
			delete(o, name)
			bs = append(bs, breakage{at + "." + name + " is left out", o})
		}
		wrong := any("text")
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

// meets checks a JSON value against the part of JSON Schema that invopop's
// schemas use. A keyword it doesn't know fails, so nothing passes unchecked.
func meets(v any, schema map[string]any) error {
	for k := range schema {
		if !slices.Contains([]string{"type", "properties", "required", "additionalProperties", "items"}, k) {
			return fmt.Errorf("meets doesn't know %s", k)
		}
	}
	switch schema["type"] {
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("%v isn't an object", v)
		}
		props, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		for _, r := range required {
			if _, ok := obj[r.(string)]; !ok {
				return fmt.Errorf("%v has no %s", v, r)
			}
		}
		for k, sub := range obj {
			p, ok := props[k].(map[string]any)
			if !ok {
				if schema["additionalProperties"] == false {
					return fmt.Errorf("%s isn't a property", k)
				}
				continue
			}
			if err := meets(sub, p); err != nil {
				return fmt.Errorf("%s: %v", k, err)
			}
		}
	case "array":
		arr, ok := v.([]any)
		if !ok {
			return fmt.Errorf("%v isn't an array", v)
		}
		for _, item := range arr {
			if err := meets(item, schema["items"].(map[string]any)); err != nil {
				return err
			}
		}
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("%v isn't a string", v)
		}
	case "integer":
		if n, ok := v.(float64); !ok || n != float64(int(n)) {
			return fmt.Errorf("%v isn't an integer", v)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("%v isn't a boolean", v)
		}
	default:
		return fmt.Errorf("meets doesn't know type %v", schema["type"])
	}
	return nil
}
