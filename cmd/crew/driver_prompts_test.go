package main

import (
	"encoding/json"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// stepPrompt is what step's call for task is asked to do.
func (f testCrew) stepPrompt(t *testing.T, task Task, step worker.Caller) string {
	t.Helper()
	p, err := f.ledgerProject(task.Project())
	if err != nil {
		t.Fatal(err)
	}
	prompt, err := stepPrompt(p, task, step)
	if err != nil {
		t.Fatal(err)
	}
	return prompt
}

// The schema a call is held to names its result's fields but doesn't explain
// them, so each step's prompt has an entry for every one.
func TestStepPromptsExplainEveryField(t *testing.T) {
	f, task, _ := addressingTask(t, nil, everyKind...)
	f.failsChecks(t, task, worker.FixingEvidence{}, 2) // which FixingEvidence's prompt gives
	implemented(t, task)                               // which Observing's gives the purpose of
	judging := worker.JudgingResolution{Conflict: worker.Conflict{Was: "HEAD"}, Then: worker.HandingOver{}}
	f.enter(t, task, judging) // whose prompt gives how the branch here was settled
	for _, step := range []worker.Caller{worker.Implementing{}, worker.Exhaling{}, worker.ProposingSplit{}, worker.Observing{}, worker.AddressingObserver{}, worker.AddressingReview{},
		worker.SecurityReviewing{}, worker.AddressingSecurity{}, worker.GatheringEvidence{}, worker.FixingEvidence{}, worker.OpeningPR{}, worker.Answering{}, worker.FixingCI{},
		worker.Resolving{Then: worker.HandingOver{}}, worker.ResolvingRestack{}, judging, worker.Trying{}} {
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

// The reviewers crew runs and the pr-review skill's judge by one rubric. Only
// what it says of the report differs, since crew's reviewers return fields.
// Delete this test when the skill is removed.
func TestReviewRubricIsTheSkillsButForItsReport(t *testing.T) {
	read := func(b []byte, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(b)), " ")
	}
	ours, skills := read(prompts.ReadFile("prompts/review-rubric.md")), read(os.ReadFile("../../.claude/skills/pr-review/rubric.md"))
	from := func(heading string) string { // the skill's rubric from heading on
		return skills[strings.Index(skills, heading):]
	}
	conclusion, _, _ := strings.Cut(from("## Review conclusion"), "## Derived intent")
	// Each is one difference crew's rubric may have.
	for _, change := range []struct{ skill, ours string }{
		{" Your report names the guides you read, or says that the project has none.", ""},
		{conclusion, ""},
		{"commit it to writing as `Derived intent` before", "write it down before"},
		{"Record it as `Stated intent` and compare:", "Compare the two:"},
		{"say so in one line.", "there's nothing to report."},
		{"`earlier-reviews.md`, beside the briefing, holds its earlier reviews: each one's", "your prompt may name a file of its earlier reviews. It holds each one's"},
		{"Mark it `Earlier: repeat of review <N> #<k>` when", "Mark it a repeat of `<N>.<k>` when"},
		{"review N, and `Earlier: new` otherwise. When", "review N. When"},
		{"With no earlier-reviews file, every finding is `new`.", "With no such file, no finding is a repeat."},
		{" The same goes for findings you first raise in a rebuttal round.", ""},
		{from("## Report"), "## Report Your prompt gives your report's format. It holds your findings and nothing else: no intents, no conclusion and no list of what you read."},
	} {
		if strings.Count(skills, change.skill) != 1 {
			t.Errorf("the skill's rubric doesn't say this once, so change what this test expects of it: %q", change.skill)
		}
		skills = strings.Replace(skills, change.skill, change.ours, 1)
	}
	if ours != skills {
		at := 0
		for at < min(len(ours), len(skills)) && ours[at] == skills[at] {
			at++
		}
		t.Errorf("crew's rubric and the skill's part at\n%.200q\nand\n%.200q", ours[max(0, at-40):], skills[max(0, at-40):])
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
		worker.Answering{}:         {"`crew react " + testTask + " rocket <id>`"},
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

// A step's prompt and agents/implementer.md give the same instructions, for as
// long as workers run from that file. These are some that both word the same: when
// one side changes its words, the other's need the same change.
func TestStepPromptsAgreeWithTheImplementersProfile(t *testing.T) {
	f, task, _ := addressingTask(t, nil, everyKind...)
	f.setting(t, "AUTO_REVIEWS=1") // so review 2 is the last its pass may run
	diagnosing, err := driver{Crew: f.Crew, task: task}.diagnosisTold(recordsAfter(t, task, 0))
	if err != nil {
		t.Fatal(err)
	}
	f.failsChecks(t, task, worker.FixingEvidence{}, 2) // which FixingEvidence's prompt gives
	profile := implementerMD(t)
	_, after, _ := strings.Cut(profile, "**Write tests to the narrowest-layer rule.** ")
	testRules, _, found := strings.Cut(after, "Then implement in logical commits")
	if !found {
		t.Fatal("agents/implementer.md has no test rules")
	}
	changingCode := append(strings.Split(testRules, "\n"),
		"your first commit adds tests that pass on the code as it is",
		"whose assertions later commits update so the diff shows what changed. Run them and see them pass before you commit.",
		"Commit a test that reproduces the defect and fails on the code as it is, before the fix commit: run it and keep the failing output. The fix commit then makes it pass.",
		"failing test takes the place of pinning the defective behaviour",
		"`git push -u origin HEAD` the first time and `git push` after that",
		"AGENTS.md has you run a review agent of the project's own",
	)
	onFindings := []string{
		"If it's right, fix it (a separate commit is fine).",
		"If it's right but its fix would cross a bound",
		"naming the finding and the bound",
		"If you disagree, don't change the code",
		"with your reason from the code",
	}
	agrees := func(name, prompt string, shared []string) {
		t.Helper()
		for _, words := range shared {
			words = strings.TrimSpace(words)
			for file, text := range map[string]string{name: prompt, "agents/implementer.md": profile} {
				if !strings.Contains(text, words) {
					t.Errorf("%s lacks %q: change %s and agents/implementer.md together", file, words, name)
				}
			}
		}
	}
	for step, shared := range map[worker.Caller][]string{
		worker.Implementing{}:   append(changingCode, "it still comes before the fix commit"),
		worker.FixingEvidence{}: changingCode,
		worker.Exhaling{}: {
			"`/simplify the changes in <fork>..HEAD`",
			"start each one with `model: \"sonnet\"`. This is for these agents only.",
			"anything that changes behaviour, touches lines your branch didn't change, or crosses a bound",
			"commit what's left on its own (`Simplify …`, in the project's commit style)",
		},
		worker.ProposingSplit{}: {
			"a sequence of smaller tasks that together replace this branch",
			"what a person gets from it, described as the task's Goal would, not by what the code changes",
			"a piece starts from the code already written rather than rebuilding it",
			"why it should come back clean on its own: it has one concern, and it's under `MAX_PR_LINES`",
		},
		worker.AddressingObserver{}: onFindings,
		worker.AddressingSecurity{}: onFindings,
		worker.AddressingReview{}: {
			"changes no sensitive file the PR doesn't already change",
			"its fix would cross <the bound>",
			"fix every instance of the finding's class that fails because of this change: the ones the reviewer listed, and any others you find (`git grep`, read the callers), in lines the change adds or in old code it newly reaches.",
			"An instance that already failed the same way at the fork point isn't this change's doing. Unless a pre-existing finding covers it, handle it as the pre-existing bullet says, in the same commit when you fix it.",
			"Only a code change that removes the failure fixes a must fix. A deploy step, a note in the docs or a paragraph in the PR description doesn't.",
			"first ask whether the objective can be met without that mechanism: patching only grows it, and the next review finds the next hole.",
			"fix it when its fix is small, or when it's in lines this PR changed and crosses no bound",
			// The call for the last review its pass may run is told these too.
			"That's a sign something is wrong in the brief or the design",
			"the mechanism or assumption they keep breaking",
			"whether a line of the brief steered you into it, even one that didn't ask for it (quote it), or the design alone did (name the code)",
			"a way out of that cause, which may be another approach rather than another fix",
		},
		// All of the profile's spike workflow but its two crew commands.
		worker.Trying{}: {
			"A spike answers a question that another task's objective or gates rest on, by trying a path. Its code is thrown away: what lasts is your report in the task file, which whoever owns that draft (the task's `informs`) reads beside any other spikes' conclusions. The brief's Plan says what to try and its time box; its Acceptance criteria say what would answer the question.",
			"in your worktree, within the time box.",
			"Commit as you go, but only locally: never push. A spike leaves nothing in the shared repo. Write the quickest code that answers the question. Tests, the observer, a PR, automated review and `## Evidence` are for builds, so skip them. If the time box runs out, stop and report what you have.",
			"a `## Report` section in your task file, before `## Automated reviews` (or before `## Log` if that's missing): what you tried, the evidence (the commands you ran and their output, trimmed to what shows the result), what it means for the task it informs, and anything that surprised you.",
			"the spike's answer to its question",
			"in a line",
			"`yes, the API pages by cursor, 100 rows a page`",
			"`not answered in the time box: …`",
			"with a pointer to",
		},
		worker.GatheringEvidence{}: {
			"run what shows it holds on your committed branch (what shows it needn't be a test the suite keeps)",
			"So write it as you would on the PR: never mention the ledger, task files, agents or crew, and never give a path on your disk.",
			"then `To try:` and exactly what to try",
			"is yours to run, however hard it is to reach. When you can't, try the ways the project's AGENTS.md, docs and memory give (a clone, a dev server, a browser tool, say). If none works, never",
			"Screenshots, and other files a reviewer should open, never go on your branch.",
			"`crew evidence` publishes nothing from anywhere else.",
			"put each Markdown line it prints in the evidence it shows, as it is: an image's line shows it on the PR.",
		},
		worker.OpeningPR{}: {
			"every factual claim in",
			"against the code or the data",
			"since those two decide how closely the user reads your diff",
			"for the user's human collaborators too: don't mention the ledger, task files, or agent machinery",
			"\"Generated with Claude Code\" line",
		},
		worker.FixingCI{}: {
			"`gh run view <run> --log-failed` shows what failed.",
			"For any other CI, read its logs the way the project's AGENTS.md or memory says. When nothing says how, reproduce the failure locally from the CI config in the repo.",
			"If your branch caused it, fix it, run the checks",
			"If it didn't (a flaky test, a problem with the CI service, the base branch already red), change no code.",
		},
		worker.Answering{}: {
			"make the change: once you've decided to, and before you start on it, react 🚀 with `crew react ",
			"if it's praise or otherwise asks for nothing, enjoy it and thank them in your reply.",
			"A comment that decides a finding of automated review that you didn't fix is recorded on it too",
			"one commit per comment or per coherent group, with messages that reference what they address",
			// The profile has the worker name its commit there; crew names it itself.
			"why you didn't change anything, or a short, genuine thank-you for praise",
		},
	} {
		prompt := f.stepPrompt(t, task, step)
		if step == (worker.AddressingReview{}) {
			prompt += "\n\n" + diagnosing
		}
		agrees(step.Name()+"'s prompt", prompt, shared)
	}
	f.setting(t, "PR_CONVENTIONS=repo")
	agrees("opening-pr's prompt, with the repo's own PR conventions,", f.stepPrompt(t, task, worker.OpeningPR{}), []string{
		"so write its title and body the way the repo's own PRs are written. Learn how from the repo itself: its PR template (such as `.github/pull_request_template.md`), its contributing docs, its AGENTS.md, and its recent merged PRs (`gh pr list --state merged --limit 20`, then `gh pr view` on a few). Follow their sections and their order, how they name and link issues, and how their titles read.",
		"Report the checks you ran where those PRs report theirs, in their form.",
		"Address nothing to the user: no risk tier, and no look it asks for.",
	})
}
