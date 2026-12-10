package main

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// A ledger keeps the files crew made while its templates held guidance
// comments, in testdata/commented-templates. These tests pin how crew reads one.

// commented is a new file of the commented template of that name, filled in,
// with body written under each heading of sections, below its comment.
func commented(t *testing.T, name string, sections map[string]string) string {
	t.Helper()
	text := filled(t, "testdata/commented-templates/"+name)
	for heading, body := range sections {
		before, comment, after := cutSection(t, text, heading)
		text = before + comment + "\n" + body + after
	}
	return text
}

// cutSection cuts a commented file's text around what the section under heading
// holds, which ends at the blank line before the next heading.
func cutSection(t *testing.T, text, heading string) (before, body, after string) {
	t.Helper()
	before, rest, found := strings.Cut(text, "\n"+heading+"\n")
	body, after, followed := strings.Cut(rest, "\n\n## ")
	if !found || !followed {
		t.Fatalf("no %s with a section after it in\n%s", heading, text)
	}
	return before + "\n" + heading + "\n", body, "\n\n## " + after
}

// A task made with the comments migrates, shows and readies as it did while the
// template held them, though migrate leaves what it rewrites without one.
func TestCommentedTaskReadsAsBefore(t *testing.T) {
	f := newTestCrew(t, "git")
	text := strings.Replace(commented(t, "task.md", map[string]string{
		"## Goal":                "> \"Search is slow.\"\n\nThe search page loads in under a second.",
		"## Context":             "Filters live in `FilterPanel`.",
		"## Still to learn":      "- [x] Does the API page? Yes, by cursor.\nAsk about limits.",
		"## Acceptance criteria": "- p95 is under 1s\n  - Check: the benchmark.\n- the filters still apply",
		"## Size":                "About 40 lines: search.",
		"## Out of scope":        "Caching.",
		"## Decisions":           "- 2026-11-20 — Keep the index (user)\nA note typed by hand.",
	}), "\nrisk:\n", "\nrisk: low\n", 1)
	path := f.path("projects", "p", "tasks", "001-a.md")
	writeFile(t, f.Crew, text, "projects", "p", "tasks", "001-a.md")
	task := Task{Doc{path}}

	crewPrints(t, f.Crew, "migrate")
	records, err := task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range records {
		switch {
		case r.ToLearn() != nil:
			got = append(got, "to learn: "+r.ToLearn().Text)
		case r.Learned() != nil:
			got = append(got, "learned: "+r.Learned().Answer)
		case r.Decided() != nil:
			got = append(got, fmt.Sprintf("decided by %s: %s", r.Decided().Call, r.Decided().Text))
		default:
			got = append(got, fmt.Sprintf("%+v", r.Payload))
		}
	}
	want := []string{
		"to learn: Does the API page?",
		"learned: Yes, by cursor.",
		"decided by user: Keep the index",
	}
	if !slices.Equal(got, want) {
		t.Errorf("crew migrate recorded %q, want %q", got, want)
	}

	// Migrate rewrites the two sections it moved items out of, and leaves the
	// rest of the file as it was.
	for heading, typed := range map[string]string{learnHeading: "Ask about limits.", decisionsHeading: "A note typed by hand."} {
		before, _, after := cutSection(t, text, heading)
		text = before + typed + after
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != text {
		t.Errorf("crew migrate left the file as\n%s\nwant\n%s", b, text)
	}

	if got, want := task.AcceptanceCriteria(), []string{"p95 is under 1s", "the filters still apply"}; !slices.Equal(got, want) {
		t.Errorf("the criteria are %q, want %q", got, want)
	}
	// Show before ready, whose log line holds the time.
	shown, err := runCrew(t, f.Crew, "show", "001-a")
	if shown = migratedNow.ReplaceAllString(shown, "<now>"); err != nil || shown != commentedTaskShown {
		t.Errorf("crew show = %v,\n%s\nwant\n%s", err, shown, commentedTaskShown)
	}
	crewPrints(t, f.Crew, "ready", "001-a")
	if task.Status() != Ready {
		t.Errorf("crew ready left the task %s, want it ready", task.Status())
	}
}

// migratedNow matches what differs from run to run in what crew migrate
// recorded: a record's ID and its time.
var migratedNow = regexp.MustCompile(`[0-9a-f]{8}, added \d{4}-\d\d-\d\d \d\d:\d\d|settled \d{4}-\d\d-\d\d \d\d:\d\d`)

const commentedTaskShown = `---
id: 001-a
project: p
status: draft
kind: build
base: main
branch: agent/a
risk: low
pre_pr_review: yes
pr_mode: draft
---
# A

## Goal
> "Search is slow."

The search page loads in under a second.

## Context
Filters live in ` + "`FilterPanel`" + `.

## Still to learn
- [x] Does the API page? (<now> by crew migrate)
  - <now> by crew migrate: Yes, by cursor.

Typed into the file, so not items crew counts (crew to-learn adds one):
Ask about limits.

## Acceptance criteria
- p95 is under 1s
  - Check: the benchmark.
- the filters still apply

## Size
About 40 lines: search.

## Out of scope
Caching.

## Decisions
- 2026-11-20 — Keep the index (user)

Typed into the file, so not decisions crew counts (crew decide records one):
A note typed by hand.
`

// A goal or proposal made with the comments shows without them, as it did.
func TestCommentedGoalAndProposalShowAsBefore(t *testing.T) {
	for template, c := range map[string]struct {
		sections map[string]string
		want     string
	}{
		"goal.md": {
			map[string]string{"## Goal": "> \"Ship the season.\"", "## Items": "- [A card](u) → 071-a", "## Decisions": "2026-12-10 — Filters first."},
			"---\nid: 001-a\nproject: p\nstatus: draft\n---\n# A\n\n## Goal\n> \"Ship the season.\"\n\n## Items\n- [A card](u) → 071-a\n\n" +
				"## Decisions\n2026-12-10 — Filters first.\n",
		},
		"proposal.md": {
			map[string]string{"## Friction observed": "Retries are copied.", "## Evidence": "- `api/client.go:12`", "## Why it matters": "New jobs retry the same way.", "## Proposal": "One helper.", "## First step": "Move one.", "## Risks and coordination": "None."},
			"---\nid: 001-a\nproject: p\nstatus: open\nsource: lead\n---\n# A\n\n## Friction observed\nRetries are copied.\n\n## Evidence\n- `api/client.go:12`\n\n" +
				"## Why it matters\nNew jobs retry the same way.\n\n## Proposal\nOne helper.\n\n## First step\nMove one.\n\n## Risks and coordination\nNone.\n",
		},
	} {
		got, err := shownDoc(docWith(t, commented(t, template, c.sections)).Path)
		if err != nil || got != c.want {
			t.Errorf("%s shows as\n%s\nwant\n%s", template, got, c.want)
		}
	}
}
