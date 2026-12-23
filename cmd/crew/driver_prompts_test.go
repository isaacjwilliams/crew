package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The schema a call is held to names its result's fields but doesn't explain
// them, so each step's prompt has an entry for every one.
func TestStepPromptsExplainEveryField(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	for _, step := range []worker.Caller{worker.Implementing{}, worker.Exhaling{}} {
		t.Run(step.Name(), func(t *testing.T) {
			prompt, err := stepPrompt(task, step)
			if err != nil {
				t.Fatal(err)
			}
			var ret schemaObject
			if err := json.Unmarshal(step.Call().Schema, &ret); err != nil {
				t.Fatal(err)
			}
			fields := ret.fields()
			if len(fields) < 3 {
				t.Fatalf("the schema has the fields %q, want its result's and the question", fields)
			}
			for _, field := range fields {
				if !strings.Contains(prompt, "\n`"+field+"`,") && !strings.Contains(prompt, "- `"+field+"`: ") {
					t.Errorf("the prompt has no entry for the field %s", field)
				}
			}
		})
	}
}

// A schemaObject is as much of a JSON Schema as says which fields it has.
type schemaObject struct {
	Properties map[string]schemaObject `json:"properties"`
}

// fields are the names of the object's fields, and of those inside them.
func (s schemaObject) fields() []string {
	var names []string
	for name, field := range s.Properties {
		names = append(append(names, name), field.fields()...)
	}
	return names
}

// A prompt names the task it's for, its kind and its base.
func TestStepPromptIsFilledInFromTheTask(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{}, "kind: fix", "base: release")
	for step, says := range map[worker.Caller][]string{
		worker.Implementing{}: {"`crew show " + testTask + "`", "This task's kind is `fix`."},
		worker.Exhaling{}:     {"`git merge-base origin/release HEAD`"},
	} {
		prompt, err := stepPrompt(task, step)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range says {
			if !strings.Contains(prompt, want) {
				t.Errorf("%s's prompt lacks %q", step.Name(), want)
			}
		}
		if strings.Contains(prompt, "{{") {
			t.Errorf("%s's prompt has a key left to fill in", step.Name())
		}
	}
}

// The implementing prompt gives the test rules as agents/implementer.md has
// them, for as long as workers run from that file.
func TestImplementingPromptHasTheImplementersTestRules(t *testing.T) {
	profile, err := os.ReadFile("../../agents/implementer.md")
	if err != nil {
		t.Fatal(err)
	}
	_, after, _ := strings.Cut(string(profile), "**Write tests to the narrowest-layer rule.** ")
	rules, _, found := strings.Cut(after, "\n\n")
	if !found {
		t.Fatal("agents/implementer.md has no test rules")
	}
	prompt, err := prompts.ReadFile("prompts/implementing.md")
	if err != nil {
		t.Fatal(err)
	}
	for line := range strings.Lines(rules) {
		if rule := strings.TrimSpace(line); !strings.Contains(string(prompt), rule) {
			t.Errorf("the prompt lacks %q", rule)
		}
	}
}
