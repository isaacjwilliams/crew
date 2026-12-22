package agenttest

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
)

// A step is one thing a turn does.
type step struct {
	kind kind
	arg  string // what the step says, runs or returns; an endStep's is the agent's last words
	err  error  // the error an endStep ends the turn with
	// later, if not "", makes a returnStep start a background subagent, which
	// works until done is closed. Then a turn starts, writes nothing for as long
	// as silence, and returns later. Only an Outcome sets them.
	later   string
	silence time.Duration
	done    <-chan struct{}
	// model, if not "", is the model a subagentStep's subagent runs on, in
	// place of the call's. Only an Outcome sets it.
	model string
	// Only an Outcome sets these on a returnStep. With noUsage, its turn
	// reports totals of zero; with dies, the call dies once its turn ends.
	noUsage, dies bool
}

type kind int

const (
	sayStep kind = iota
	foregroundStep
	backgroundStep
	subagentStep
	rememberStep
	returnStep
	answerStep
	returnRememberedStep
	readIntoStep
	writeFileStep
	endStep  // only an Outcome takes it
	exitStep // only an Outcome takes it
)

// forms are the steps a prompt can ask for, in the words agent.Contract's
// prompts ask with: change them with contract.go's. TestFakeKeepsTheContract
// fails when the two differ. A step's argument is what follows its form, up
// to the end of the line. The remember and answer forms' arguments drop the
// closing "." their sentences end with.
var forms = []struct {
	prefix string
	kind   kind
}{
	{"- Say exactly: ", sayStep},
	{"- Run this command in the foreground: ", foregroundStep},
	{"- Run this command in the background, and go on without waiting for it: ", backgroundStep},
	{"- Have a subagent say exactly: ", subagentStep},
	{"- Remember the word ", rememberStep},
	{"- Return this result: ", returnStep},
	{"- Return, as the answer, just the word ", answerStep},
	{"- Return, as the answer, the word you were asked to remember.", returnRememberedStep},
	{"- Using your file tools, not a command, read the file ", readIntoStep},
	{"- Using your file tools, not a command, write the word ", writeFileStep},
}

// quoted lists what a step's argument holds between backticks: the paths of a
// file step.
func quoted(arg string) []string {
	parts := strings.Split(arg, "`")
	var in []string
	for i := 1; i < len(parts); i += 2 {
		in = append(in, parts[i])
	}
	return in
}

// parse reads the steps text asks for: each line that starts "- ". Other lines
// are prose, and the fake passes over them.
func parse(text string) ([]step, error) {
	var steps []step
	for l := range strings.Lines(text) {
		l = strings.TrimSpace(l)
		if !strings.HasPrefix(l, "- ") {
			continue
		}
		i := 0
		for i < len(forms) && !strings.HasPrefix(l, forms[i].prefix) {
			i++
		}
		if i == len(forms) {
			return nil, fmt.Errorf("the fake agent can't take the step %q", l)
		}
		arg := strings.TrimPrefix(l, forms[i].prefix)
		if forms[i].kind == rememberStep || forms[i].kind == answerStep {
			arg = strings.TrimSuffix(arg, ".")
		}
		steps = append(steps, step{kind: forms[i].kind, arg: arg})
	}
	return steps, nil
}

// MeetsSchema is nil when result meets schema, agent.ErrNoResult when it
// doesn't, and an agent.Failed when the schema asks for what the fake can't
// check. It's the fake's check of each turn's result, exported so other
// packages' tests can check a schema the same way.
func MeetsSchema(schema []byte, result json.RawMessage) error {
	var s, v any
	if result == nil || json.Unmarshal(result, &v) != nil {
		return agent.ErrNoResult
	}
	if err := json.Unmarshal(schema, &s); err != nil {
		return agent.Failed{Why: "the schema isn't JSON: " + err.Error()}
	}
	ok, err := meets(s, v)
	if err != nil {
		return agent.Failed{Why: err.Error()}
	}
	if !ok {
		return agent.ErrNoResult
	}
	return nil
}

// meets says whether v meets schema. It knows the keywords the Contract's
// schemas and the worker steps' use: type, properties, required,
// additionalProperties (true or false), items, enum, minimum and maximum. It
// passes over those that only describe, and fails on any other.
func meets(schema, v any) (bool, error) {
	keywords, ok := schema.(map[string]any)
	if !ok {
		return false, fmt.Errorf("the fake agent can't check a schema that isn't an object: %v", schema)
	}
	object, _ := v.(map[string]any)
	properties, _ := keywords["properties"].(map[string]any)
	met := true
	for keyword, want := range keywords {
		ok := true
		switch keyword {
		case "type":
			ok = hasType(want, v)
		case "properties":
			for name, sub := range properties {
				if value, has := object[name]; has {
					subOK, err := meets(sub, value)
					if err != nil {
						return false, err
					}
					ok = ok && subOK
				}
			}
		case "required":
			names, _ := want.([]any)
			for _, name := range names {
				_, has := object[fmt.Sprint(name)]
				ok = ok && (object == nil || has)
			}
		case "additionalProperties":
			allowed, isBool := want.(bool)
			if !isBool {
				return false, errors.New("the fake agent can check additionalProperties only when it's true or false")
			}
			for name := range object {
				_, known := properties[name]
				ok = ok && (allowed || known)
			}
		case "items":
			items, _ := v.([]any)
			for _, item := range items {
				itemOK, err := meets(want, item)
				if err != nil {
					return false, err
				}
				ok = ok && itemOK
			}
		case "enum":
			values, _ := want.([]any)
			ok = slices.ContainsFunc(values, func(value any) bool { return reflect.DeepEqual(value, v) })
		case "minimum", "maximum":
			n, isNumber := v.(float64)
			bound, _ := want.(float64)
			ok = !isNumber || keyword == "minimum" && n >= bound || keyword == "maximum" && n <= bound
		case "$schema", "$id", "$comment", "title", "description", "default", "examples":
		default:
			return false, fmt.Errorf("the fake agent can't check a schema's %q", keyword)
		}
		met = met && ok
	}
	return met, nil
}

// hasType says whether v is of the JSON type want names, or one of those it lists.
func hasType(want, v any) bool {
	if types, ok := want.([]any); ok {
		for _, t := range types {
			if hasType(t, v) {
				return true
			}
		}
		return false
	}
	switch v := v.(type) {
	case map[string]any:
		return want == "object"
	case []any:
		return want == "array"
	case string:
		return want == "string"
	case bool:
		return want == "boolean"
	case nil:
		return want == "null"
	case float64:
		return want == "number" || want == "integer" && v == math.Trunc(v)
	}
	return false
}
