package main

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// projectOf is the project of task, as a driver reads it.
func (f testCrew) projectOf(t *testing.T, task Task) *Project {
	t.Helper()
	p, err := f.ledgerProject(task.Project())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// stepPrompt is what step's call for task is asked to do.
func (f testCrew) stepPrompt(t *testing.T, task Task, step worker.Caller) string {
	t.Helper()
	prompt, err := stepPrompt(f.projectOf(t, task), task, step)
	if err != nil {
		t.Fatal(err)
	}
	return prompt
}

// everyCallersTask is a task whose records hold what every step's prompt gives, and
// each step that makes a call.
func everyCallersTask(t *testing.T) (testCrew, Task, []worker.Caller) {
	t.Helper()
	f, task, _ := addressingTask(t, nil, everyKind...)
	f.failsChecks(t, task, worker.FixingEvidence{}, 2) // which FixingEvidence's prompt gives
	implemented(t, task)                               // which Observing's gives the purpose of
	judging := worker.JudgingResolution{Conflict: worker.Conflict{Was: "HEAD"}, Then: worker.HandingOver{}}
	f.enter(t, task, judging) // whose prompt gives how the branch here was settled
	return f, task, []worker.Caller{worker.Implementing{}, worker.Exhaling{}, worker.ProposingSplit{}, worker.Observing{}, worker.AddressingObserver{}, worker.AddressingReview{},
		worker.SecurityReviewing{}, worker.AddressingSecurity{}, worker.GatheringEvidence{}, worker.FixingEvidence{}, worker.OpeningPR{}, worker.Answering{}, worker.FixingCI{},
		worker.Resolving{Then: worker.HandingOver{}}, worker.ResolvingRestack{}, judging, worker.Trying{}}
}

// The schema a call is held to names its result's fields but doesn't explain
// them, so each step's prompt has an entry for every one.
func TestStepPromptsExplainEveryField(t *testing.T) {
	f, task, steps := everyCallersTask(t)
	for _, step := range steps {
		t.Run(step.Name(), func(t *testing.T) {
			prompt := f.stepPrompt(t, task, step)
			explainsEveryField(t, prompt, step.Call().Schema)
		})
	}
	t.Run("opening-pr, with the repo's own PR conventions", func(t *testing.T) {
		f.setting(t, "PR_CONVENTIONS=repo")
		explainsEveryField(t, f.stepPrompt(t, task, worker.OpeningPR{}), worker.OpeningPR{}.Call().Schema)
	})
}

// Each reviewer's prompt has an entry for every field of its own schema.
func TestReviewersPromptsExplainEveryField(t *testing.T) {
	for reviewer, schema := range map[string]json.RawMessage{
		reviewerClaude: worker.Reviewing{}.Call().Schema, reviewerCodex: worker.CodexSchema()} {
		t.Run(reviewer, func(t *testing.T) {
			prompt, err := reviewerPrompt(reviewer, nil, "")
			if err != nil {
				t.Fatal(err)
			}
			explainsEveryField(t, prompt, schema)
		})
	}
}

// Every agent that works on a task is told where its temporary files go, whichever
// step's call it is and whatever its profile.
func TestEveryAgentOnATaskIsToldWhereItsTemporaryFilesGo(t *testing.T) {
	want, err := sharedPrompt("temp-files.md")
	if err != nil || !strings.Contains(want, "`$TMPDIR`") {
		t.Fatalf("the shared text doesn't name $TMPDIR: %v\n%s", err, want)
	}
	f, task, steps := everyCallersTask(t)
	given := map[string]string{}
	for _, step := range steps {
		given[step.Name()] = f.stepPrompt(t, task, step)
	}
	for _, reviewer := range reviewers {
		if given[reviewer], err = reviewerPrompt(reviewer, nil, ""); err != nil {
			t.Fatal(err)
		}
	}
	for name, prompt := range given {
		if !strings.Contains(prompt, "\n\n"+want+"\n") {
			t.Errorf("%s's prompt doesn't say where temporary files go", name)
		}
	}
}

// explainsEveryField checks that prompt has an entry for each field of schema.
func explainsEveryField(t *testing.T, prompt string, schema json.RawMessage) {
	t.Helper()
	var ret schemaObject
	if err := json.Unmarshal(schema, &ret); err != nil {
		t.Fatal(err)
	}
	// A field the prompt says to leave out needs no word on those inside it.
	result := ret.Properties["result"].Properties
	for name := range result {
		if strings.Contains(prompt, "- `"+name+"`: leave it out") {
			result[name] = schemaObject{}
		}
	}
	fields := ret.fields()
	if len(fields) < 3 {
		t.Fatalf("the schema has the fields %q, want at least 3", fields)
	}
	for _, field := range fields {
		if !strings.Contains(prompt, "\n`"+field+"`,") && !strings.Contains(prompt, "- `"+field+"`: ") {
			t.Errorf("the prompt has no entry for the field %s", field)
		}
	}
}

// Gathering evidence and judging a resolution change no code. A fresh call is told to
// carry on from the changes an earlier session left, so each step's own prompt says to
// leave them until crew's question about them has its answer. The files are read as they
// are, since filling the judge's in takes a settled conflict. One starts its sentence
// with "Leave", and the other doesn't.
func TestStepsThatChangeNoCodeLeaveUncommittedChangesUntilToldWhatToDo(t *testing.T) {
	for _, step := range []worker.Caller{worker.GatheringEvidence{}, worker.JudgingResolution{}} {
		b, err := prompts.ReadFile("prompts/" + step.Name() + ".md")
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"eave them as they are, even if you're told to carry on from them",
			"When you're given the answer, do what it says.",
		} {
			if !strings.Contains(string(b), want) {
				t.Errorf("the prompt of %s lacks %q", step.Name(), want)
			}
		}
	}
}

// The call that writes a PR's text is told the shape the project's PRs have, and
// not the other one's.
func TestOpeningPRsPromptFollowsTheProjectsPRConventions(t *testing.T) {
	const (
		parts  = "- `body`: leave it out."
		listed = "Each hand-over adds an Evidence list"
		whole  = "- `objective`: leave it out."
		theirs = "Report the checks you ran where those PRs report theirs, in their form."
	)
	for setting, c := range map[string]struct{ says, not []string }{
		"PR_CONVENTIONS=crew": {[]string{parts, listed}, []string{whole, theirs}},
		"PR_CONVENTIONS=repo": {[]string{whole, theirs}, []string{parts, listed}},
	} {
		t.Run(setting, func(t *testing.T) {
			f, task := openingTask(t)
			f.setting(t, setting)
			prompt := f.stepPrompt(t, task, worker.OpeningPR{})
			for _, words := range c.says {
				if !strings.Contains(prompt, words) {
					t.Errorf("the prompt lacks %q", words)
				}
			}
			for _, words := range c.not {
				if strings.Contains(prompt, words) {
					t.Errorf("the prompt says %q, which isn't so for this project", words)
				}
			}
		})
	}
}

// The call that writes a PR's text is told whether the PR is open, since that
// decides what becomes of its title.
func TestOpeningPRsPromptSaysWhetherThePRIsOpen(t *testing.T) {
	f, task := openingTask(t)
	if prompt := f.stepPrompt(t, task, worker.OpeningPR{}); !strings.Contains(prompt, "The PR isn't open yet.") {
		t.Error("with no PR on record, the prompt doesn't say that it isn't open yet")
	}
	f.set(t, task, "pr", testPR)
	if prompt := f.stepPrompt(t, task, worker.OpeningPR{TextOnly: true}); !strings.Contains(prompt, "The PR is open already, at "+testPR) {
		t.Error("with a PR on record, the prompt doesn't say that it's open already")
	}
}

// The call that writes a stacked task's PR is told to leave its parent out of the
// text: the PR's base shows it, and changes once the parent merges.
func TestOpeningPRsPromptKeepsTheParentOutOfThePR(t *testing.T) {
	f, task := openingStacked(t)
	want := "When the task's base, `" + parentBranch + "`, is another PR's branch, don't name that PR or its branch"
	if prompt := f.stepPrompt(t, task, worker.OpeningPR{}); !strings.Contains(prompt, want) {
		t.Errorf("the prompt lacks %q", want)
	}
}

// A reviewer's prompt and its rubric mean the same by each severity.
func TestReviewFindingsTakesTheRubricsSeverities(t *testing.T) {
	severities := func(file string) []string {
		t.Helper()
		b, err := prompts.ReadFile("prompts/" + file)
		if err != nil {
			t.Fatal(err)
		}
		return regexp.MustCompile("- `(must fix|should fix|fix later|nitpick)`: .+").FindAllString(string(b), -1)
	}
	prompt, rubric := severities("review-findings.md"), severities("review-rubric.md")
	if len(rubric) != 4 || !slices.Equal(prompt, rubric) {
		t.Errorf("the prompt says %q of the severities, and the rubric %q", prompt, rubric)
	}
}

// A schemaObject is as much of a JSON Schema as says which fields it has.
type schemaObject struct {
	Properties map[string]schemaObject `json:"properties"`
	Items      *schemaObject           `json:"items"` // a list's
}

// fields are the names of the object's fields, and of those inside them.
func (s schemaObject) fields() []string {
	var names []string
	if s.Items != nil {
		names = s.Items.fields()
	}
	for name, field := range s.Properties {
		names = append(append(names, name), field.fields()...)
	}
	return names
}

// A prompt names the task it's for, its kind, its project and its base.
func TestStepPromptIsFilledInFromTheTask(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "kind: fix", "base: release", "pr: "+testPR)
	if err := task.AppendToSection("## Plan", "1. Page through the API.\n2. Time box: two hours."); err != nil {
		t.Fatal(err)
	}
	f.failsChecks(t, task, worker.FixingEvidence{}, 1) // which FixingEvidence's prompt gives
	recordReviews(t, task, testReview{"2026-12-08 10:00", nil, []testFinding{{Finding: Finding{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "Old pages stay"}}}})
	add(t, task, Record{Payload: &PRBody{Text: attributed("Adds paging.\n\nLow risk.")}})
	gitRepo{t, task.Worktree()}.git("update-ref", "refs/remotes/origin/release", "HEAD")
	for step, says := range map[worker.Caller][]string{
		worker.Implementing{}:      {"`crew show " + testTask + "`", "This task's kind is `fix`."},
		worker.Exhaling{}:          {"`git merge-base origin/release HEAD`"},
		worker.ProposingSplit{}:    {"`crew config MAX_PR_LINES --project p`"},
		worker.SecurityReviewing{}: {"`git diff " + gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD") + "..HEAD`"},
		worker.FixingEvidence{}:    {"`crew show " + testTask + "`", "### 1. ", "\n\nthe check of 1: FAIL"},
		worker.GatheringEvidence{}: {"`/tmp/crew-evidence/p/" + testTask + "/`"},
		worker.OpeningPR{}:         {"`crew show " + testTask + "`", "When the task's base, `release`, is"},
		worker.Answering{}:         {"`crew react " + testTask + " rocket <id>`", "$' " + filepath.Dir(filepath.Dir(task.Path)) + "/proposals/*.md`"},
		worker.AddressingReview{}:  {"`crew show " + testTask + "`", "`crew config MAX_PR_LINES --project p`", "#### 1. [must fix] Old pages stay", "\n\n> Adds paging.\n> \n> Low risk.\n\n"},
		worker.FixingCI{}:          {"CI is red on " + testTask + "'s PR", "a conflict with `release`"},
		worker.Trying{}:            {"`crew show " + testTask + "`", "<plan>\n1. Page through the API.\n2. Time box: two hours.\n</plan>"},
	} {
		prompt := f.stepPrompt(t, task, step)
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
