package main

import (
	"embed"
	"errors"
	"io/fs"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// prompts are the steps' prompts, prompts/<step>.md. They're built into the
// binary, so a prompt always explains the result type its call is held to.
// Each repeats the instructions agents/implementer.md gives for its step, for as
// long as workers run from that file: change both together. A test compares only
// the rules for writing tests, which are word for word the same.
//
//go:embed prompts/*.md
var prompts embed.FS

// stepPrompt is what step's call is asked to do: the step's procedure, and what
// each field of its result means, which the call's schema doesn't say. It fails
// for a step whose prompt is still to come.
func stepPrompt(t Task, step worker.Caller) (string, error) {
	b, err := prompts.ReadFile("prompts/" + step.Name() + ".md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", fail("crew can't run %s's step %s yet", t.ID(), step.Name())
	}
	if err != nil {
		return "", err
	}
	return fillIn(string(b), map[string]string{"TASK": t.ID(), "BASE": t.Base(), "KIND": string(t.Kind())}), nil
}
