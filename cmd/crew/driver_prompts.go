package main

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// prompts are the steps' prompts, prompts/<step>.md (ResolvingRestack has
// Resolving's), what AddressingReview's is given besides for the last review a pass
// may run (diagnosisTold), prompts/diagnosing.md, and what a review's reviewers are
// given (briefReviewer), prompts/review-*.md. They're built into the binary, so a
// prompt always explains the result type its call is held to.
//
// A step's prompt holds its whole procedure. agents/implementer.md holds only what
// applies to every step, and a worker's call reads both. JudgingResolution's call is no
// worker's and has no profile, so its prompt repeats what it needs of those rules.
// prompts/shared holds what fills a placeholder: the rules for tests and for pushing,
// which more than one step's prompt gives, a new body for the PR, and what a PR's text
// holds, by the project's PR conventions. prompts/shared/temp-files.md is no
// placeholder's: every step's prompt and every reviewer's ends with it
// (withTempFiles).
//
//go:embed prompts/*.md prompts/shared/*.md
var prompts embed.FS

// stepPrompt is what step's call is asked to do: the step's procedure, and what
// each field of its result means, which the call's schema doesn't say. It fails
// for a step whose prompt is still to come, or when git or the records can't give
// what the prompt names.
func stepPrompt(p *Project, t Task, step worker.Caller) (string, error) {
	name := step.Name()
	settling, ok := step.(worker.Settling)
	if ok {
		name = worker.Resolving{}.Name() // a restack's conflict is settled the same way
	}
	b, err := prompts.ReadFile("prompts/" + name + ".md")
	if errors.Is(err, fs.ErrNotExist) {
		return "", fail("crew can't run %s's step %s yet", t.ID(), step.Name())
	}
	if err != nil {
		return "", err
	}
	text := string(b)
	vals := map[string]string{"TASK": t.ID(), "PROJECT": t.Project(), "BASE": t.Base(), "KIND": string(t.Kind()), "PLAN": t.Section("## Plan"), "PROPOSALS_DIR": filepath.Join(p.Dir, "proposals"), "OBSERVERS_CHANGE": observersChange, "MAX_VERDICT": strconv.Itoa(maxVerdictLength)}
	prText := "pr-text.md"
	if p.FollowsRepoPRConventions() {
		prText = "pr-text-repo.md"
	}
	for name, file := range map[string]string{"TEST_RULES": "test-rules.md", "PUSHING": "pushing.md", "PR_TEXT": prText} {
		if vals[name], err = sharedPrompt(file); err != nil {
			return "", err
		}
	}
	for name, value := range computedValues {
		if !strings.Contains(text, "{{"+name+"}}") {
			continue
		}
		if vals[name], err = value(t); err != nil {
			return "", err
		}
	}
	if ok {
		vals["CONFLICT"] = conflictTold(settling.ToSettle(), t.Branch())
	}
	if _, ok := step.(worker.GatheringEvidence); ok {
		if vals["CHECKS_DUE"], err = checksDueTold(p, t); err != nil {
			return "", err
		}
	}
	if judging, ok := step.(worker.JudgingResolution); ok {
		if vals["RESOLUTION"], err = resolutionTold(t, judging); err != nil {
			return "", err
		}
	}
	return withTempFiles(fillIn(text, vals))
}

// withTempFiles is prompt, and where a task's agent keeps its temporary files. Every
// agent that works on a task is told, whatever its profile. The evidence judge isn't:
// it has no tools to make a file with.
func withTempFiles(prompt string) (string, error) {
	told, err := sharedPrompt("temp-files.md")
	return strings.TrimRight(prompt, "\n") + "\n\n" + told + "\n", err
}

// sharedPrompt is the text of one of the files that several steps' prompts share.
func sharedPrompt(file string) (string, error) {
	b, err := prompts.ReadFile("prompts/shared/" + file)
	return strings.TrimSpace(string(b)), err
}

// computedValues are the values crew has to work out from git or the records, by the
// name of the placeholder each fills in. Only a prompt that has it asks for one.
var computedValues = map[string]func(Task) (string, error){
	// A parent rebased or deleted on origin leaves origin/<base> no guide to
	// where the task's own work starts, so the prompt names the commit.
	"WORK_START": func(t Task) (string, error) {
		own, err := workIn(t, t.Worktree(), "HEAD")
		if err != nil {
			return "", fmt.Errorf("crew can't tell where the branch's own commits start: %w", err)
		}
		return own.since, nil
	},
	"OWN_COMMITS": ownCommitsTold,
	"PURPOSE": func(t Task) (string, error) {
		records, err := t.Records()
		if err != nil {
			return "", err
		}
		implemented, _, ok := lastResult[worker.Implemented](records, worker.Implementing{})
		if !ok {
			return "", fail("crew can't say what %s's change is for: no call that implemented it has said", t.ID())
		}
		return implemented.Purpose, nil
	},
	"OBSERVERS_FINDINGS": func(t Task) (string, error) {
		records, err := t.Records()
		return numbered(observersFindings(records)), err
	},
	"SECURITY_FINDINGS": func(t Task) (string, error) {
		records, err := t.Records()
		return numbered(securityFindingTexts(records)), err
	},
	"FAILED_CHECKS":    failedChecks,
	"COMMENTS":         commentsTold,
	"FINDINGS_WAITING": findingsWaiting,
	"REVIEW_FINDINGS":  reviewFindingsTold,
	"PIECES_PROPOSED":  piecesProposed,
	"PR_BODY":          prBodyTold,
	"PR_STATE":         prStateTold,
}
