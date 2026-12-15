package worker

import (
	"encoding/json"
	"fmt"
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
	"resolving":           Resolved{},
	"trying":              Concluded{},
}

// TestEveryCallsSchemaIsOneClaudeCodeAccepts holds each calling step's schema
// to the shape Claude Code 2.1.333 was found to accept: no "$" keyword at all
// (it refuses a draft 2020-12 or 2019-09 $schema, and the agent shouldn't have
// to follow a $ref), and both a return with only a result and one with only a
// question meet it.
func TestEveryCallsSchemaIsOneClaudeCodeAccepts(t *testing.T) {
	for _, s := range steps {
		c, ok := s.(Caller)
		if !ok {
			continue
		}
		var schema map[string]any
		if err := json.Unmarshal(c.Call().Schema, &schema); err != nil {
			t.Fatalf("%s's schema: %v", s.Name(), err)
		}
		if k := dollarKeyword(schema); k != "" {
			t.Errorf("%s's schema has %s", s.Name(), k)
		}
		result, ok := results[s.Name()]
		if !ok {
			t.Errorf("%s makes a call, and results has no result for it", s.Name())
			continue
		}
		for _, ret := range []any{
			map[string]any{"result": filled(reflect.TypeOf(result)).Interface()},
			map[string]any{"question": "Split it in two, or review it as it is? I'd split it."},
		} {
			b, _ := json.Marshal(ret)
			var v any
			json.Unmarshal(b, &v)
			if err := meets(v, schema); err != nil {
				t.Errorf("%s's return %s doesn't meet its schema %s: %v", s.Name(), b, c.Call().Schema, err)
			}
		}
	}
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
		for _, r := range asSlice(schema["required"]) {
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

func asSlice(v any) []any { s, _ := v.([]any); return s }
