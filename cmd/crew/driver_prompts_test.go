package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The schema a call is held to names its result's fields but doesn't explain
// them, so each step's prompt has an entry for every one.
func TestStepPromptsExplainEveryField(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.implemented(t, f.task(t))
	for _, step := range []worker.Caller{worker.Implementing{}, worker.Exhaling{}, worker.ProposingSplit{}, worker.Observing{}, worker.AddressingObserver{},
		worker.SecurityReviewing{}, worker.AddressingSecurity{}, worker.GatheringEvidence{}} {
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
			if len(fields) < 2 {
				t.Fatalf("the schema has the fields %q, want a result's and the question", fields)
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
	task := f.task(t, "kind: fix", "base: release")
	gitRepo{t, task.Worktree()}.git("update-ref", "refs/remotes/origin/release", "HEAD")
	for step, says := range map[worker.Caller][]string{
		worker.Implementing{}:      {"`crew show " + testTask + "`", "This task's kind is `fix`."},
		worker.Exhaling{}:          {"`git merge-base origin/release HEAD`"},
		worker.ProposingSplit{}:    {"`crew config MAX_PR_LINES --project p`"},
		worker.SecurityReviewing{}: {"`git diff " + gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD") + "..HEAD`"},
		worker.GatheringEvidence{}: {"`/tmp/crew-evidence/p/" + testTask + "/`"},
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

// A step's prompt and agents/implementer.md give the same instructions, for as
// long as workers run from that file. These are some that both word the same: when
// one side changes its words, the other's need the same change.
func TestStepPromptsAgreeWithTheImplementersProfile(t *testing.T) {
	profile := implementerMD(t)
	_, after, _ := strings.Cut(profile, "**Write tests to the narrowest-layer rule.** ")
	testRules, _, found := strings.Cut(after, "Then implement in logical commits")
	if !found {
		t.Fatal("agents/implementer.md has no test rules")
	}
	for step, shared := range map[string][]string{
		"implementing": append(strings.Split(testRules, "\n"),
			"your first commit adds tests that pass on the code as it is",
			"whose assertions later commits update so the diff shows what changed. Run them and see them pass before you commit.",
			"Commit a test that reproduces the defect and fails on the code as it is, before the fix commit: run it and keep the failing output. The fix commit then makes it pass.",
			"it still comes before the fix commit",
			"`git push -u origin HEAD` the first time and `git push` after that",
			"AGENTS.md has you run a review agent of the project's own",
		),
		"exhaling": {
			"`/simplify the changes in <fork>..HEAD`",
			"start each one with `model: \"sonnet\"`. This is for these agents only.",
			"anything that changes behaviour, touches lines your branch didn't change, or crosses a bound",
			"commit what's left on its own (`Simplify …`, in the project's commit style)",
		},
		"proposing-split": {
			"a sequence of smaller tasks that together replace this branch",
			"what a person gets from it, described as the task's Goal would, not by what the code changes",
			"a piece starts from the code already written rather than rebuilding it",
			"why it should come back clean on its own: it has one concern, and it's under `MAX_PR_LINES`",
		},
		"addressing-observer": {
			"If it's right, fix it (a separate commit is fine).",
			"If it's right but its fix would cross a bound",
			"naming the finding and the bound",
			"If you disagree, don't change the code",
			"with your reason from the code",
		},
		"addressing-security": {
			"If it's right, fix it (a separate commit is fine).",
			"If it's right but its fix would cross a bound",
			"naming the finding and the bound",
			"If you disagree, don't change the code",
			"with your reason from the code",
		},
		"gathering-evidence": {
			"run what shows it holds on your committed branch (what shows it needn't be a test the suite keeps)",
			"So write it as you would on the PR: never mention the ledger, task files, agents or crew, and never give a path on your disk.",
			"then `To try:` and exactly what to try",
			"is yours to run, however hard it is to reach. When you can't, try the ways the project's AGENTS.md, docs and memory give (a clone, a dev server, a browser tool, say). If none works, never",
			"Screenshots, and other files a reviewer should open, never go on your branch.",
			"`crew evidence` publishes nothing from anywhere else.",
			"put each Markdown line it prints in the evidence it shows, as it is: an image's line shows it on the PR.",
		},
	} {
		name := "prompts/" + step + ".md"
		prompt, err := prompts.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, words := range shared {
			words = strings.TrimSpace(words)
			for file, text := range map[string]string{name: string(prompt), "agents/implementer.md": profile} {
				if !strings.Contains(text, words) {
					t.Errorf("%s lacks %q: change %s and agents/implementer.md together", file, words, name)
				}
			}
		}
	}
}
