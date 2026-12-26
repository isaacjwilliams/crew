package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// prompts are the steps' prompts, prompts/<step>.md, and what a review's
// reviewers are given (briefReviewer), prompts/review-*.md. They're built into the
// binary, so a prompt always explains the result type its call is held to.
//
// Each step's prompt repeats the instructions agents/implementer.md gives for it,
// for as long as workers run from that file: change both together. A test
// compares some of the words they share, not all. The rules for tests and for
// pushing, which more than one step's prompt gives, are in prompts/shared. The
// reviewers' files repeat the pr-review skill's in the same way.
//
//go:embed prompts/*.md prompts/shared/*.md
var prompts embed.FS

// stepPrompt is what step's call is asked to do: the step's procedure, and what
// each field of its result means, which the call's schema doesn't say. It fails
// for a step whose prompt is still to come, or when git or the records can't give
// what the prompt names.
func stepPrompt(t Task, step worker.Caller) (string, error) {
	b, err := prompts.ReadFile("prompts/" + step.Name() + ".md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", fail("crew can't run %s's step %s yet", t.ID(), step.Name())
	}
	if err != nil {
		return "", err
	}
	vals := map[string]string{"TASK": t.ID(), "PROJECT": t.Project(), "BASE": t.Base(), "KIND": string(t.Kind()), "PLAN": t.Section("## Plan")}
	for name, file := range map[string]string{"TEST_RULES": "test-rules.md", "PUSHING": "pushing.md"} {
		shared, err := prompts.ReadFile("prompts/shared/" + file)
		if err != nil {
			return "", err
		}
		vals[name] = strings.TrimSpace(string(shared))
	}
	if strings.Contains(string(b), "{{WORK_START}}") {
		// A parent rebased or deleted on origin leaves origin/<base> no guide to
		// where the task's own work starts, so the prompt names the commit.
		own, err := workIn(t, t.Worktree(), "HEAD")
		if err != nil {
			return "", fmt.Errorf("crew can't tell where the branch's own commits start: %w", err)
		}
		vals["WORK_START"] = own.since
	}
	if strings.Contains(string(b), "{{FAILED_CHECKS}}") {
		if vals["FAILED_CHECKS"], err = failedChecks(t); err != nil {
			return "", err
		}
	}
	if strings.Contains(string(b), "{{COMMENTS}}") {
		if vals["COMMENTS"], err = commentsTold(t); err != nil {
			return "", err
		}
	}
	return fillIn(string(b), vals), nil
}
