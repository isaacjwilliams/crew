package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// prompts are the steps' prompts, prompts/<step>.md. They're built into the
// binary, so a prompt always explains the result type its call is held to.
// Each repeats the instructions agents/implementer.md gives for its step, for as
// long as workers run from that file: change both together. A test compares
// some of the words they share, not all.
//
//go:embed prompts/*.md
var prompts embed.FS

// stepPrompt is what step's call is asked to do: the step's procedure, and what
// each field of its result means, which the call's schema doesn't say. It fails
// for a step whose prompt is still to come, or when git can't give what the
// prompt names.
func stepPrompt(t Task, step worker.Caller) (string, error) {
	b, err := prompts.ReadFile("prompts/" + step.Name() + ".md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", fail("crew can't run %s's step %s yet", t.ID(), step.Name())
	}
	if err != nil {
		return "", err
	}
	text := string(b)
	vals := map[string]string{"TASK": t.ID(), "PROJECT": t.Project(), "BASE": t.Base(), "KIND": string(t.Kind())}
	for name, value := range worked {
		if !strings.Contains(text, "{{"+name+"}}") {
			continue
		}
		if vals[name], err = value(t); err != nil {
			return "", err
		}
	}
	return fillIn(text, vals), nil
}

// worked are the values crew has to work out from git or the records, by the
// name of the placeholder each fills in. Only a prompt that has it asks for one.
var worked = map[string]func(Task) (string, error){
	// A parent rebased or deleted on origin leaves origin/<base> no guide to
	// where the task's own work starts, so the prompt names the commit.
	"WORK_START": func(t Task) (string, error) {
		own, err := workIn(t, t.Worktree(), "HEAD")
		if err != nil {
			return "", fmt.Errorf("crew can't tell where the branch's own commits start: %w", err)
		}
		return own.since, nil
	},
	"PURPOSE": func(t Task) (string, error) {
		records, err := t.Records()
		if err != nil {
			return "", err
		}
		implemented, ok := lastResult[worker.Implemented](records, worker.Implementing{})
		if !ok {
			return "", fail("crew can't say what %s's change is for: no call that implemented it has said", t.ID())
		}
		return implemented.Purpose, nil
	},
	"OBSERVERS_FINDINGS": listOf(observersFindings),
	"SECURITY_FINDINGS":  listOf(securityFindings),
}

// listOf is the value that lists what findings finds in the task's records, with
// the numbers its call's return gives them.
func listOf(findings func([]Record) []string) func(Task) (string, error) {
	return func(t Task) (string, error) {
		records, err := t.Records()
		return numbered(findings(records)), err
	}
}
