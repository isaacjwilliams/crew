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
	text := fillIn(string(b), map[string]string{"TASK": t.ID(), "PROJECT": t.Project(), "BASE": t.Base(), "KIND": string(t.Kind())})
	if strings.Contains(text, "{{WORK_START}}") {
		// A parent rebased or deleted on origin leaves origin/<base> no guide to
		// where the task's own work starts, so the prompt names the commit.
		own, err := workIn(t, t.Worktree(), "HEAD")
		if err != nil {
			return "", fmt.Errorf("crew can't tell where the branch's own commits start: %w", err)
		}
		text = fillIn(text, map[string]string{"WORK_START": own.since})
	}
	if strings.Contains(text, "{{COMMENTS}}") {
		comments, err := commentsTold(t)
		if err != nil {
			return "", err
		}
		// Last, so a key that a comment quotes is left as the user wrote it.
		text = fillIn(text, map[string]string{"COMMENTS": comments})
	}
	return text, nil
}
