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
// They're as crew made them, but for the names of commands it no longer has.

// All that a commented template holds under its headings is comment, so crew
// reads each section as empty and crew show leaves it out.
func TestCommentedTemplateSectionsReadAsEmpty(t *testing.T) {
	for _, name := range []string{"task.md", "goal.md", "proposal.md"} {
		d := docWith(t, filled(t, "testdata/commented-templates/"+name))
		for _, l := range d.lines() {
			if strings.HasPrefix(l, "## ") && d.Section(l) != "" {
				t.Errorf("%s: %s reads as %q, want it empty", name, l, d.Section(l))
			}
		}
		if shown, err := shownDoc(d.Path); err != nil || strings.Contains(shown, "\n## ") {
			t.Errorf("%s shows as\n%s\n%v; want no sections", name, shown, err)
		}
	}
}

// Migrate moves items out from under the comments, and leaves what it rewrites
// without one. It drops the retired keys, and keeps the rest of the file.
func TestMigrateCommentedTask(t *testing.T) {
	f := newTestCrew(t, "git")
	text := filled(t, "testdata/commented-templates/task.md")
	for heading, body := range map[string]string{
		learnHeading:     "- [x] Does the API page? Yes, by cursor.\nAsk about limits.",
		decisionsHeading: "- 2026-11-20 — Keep the index (user)\nA note typed by hand.",
	} {
		before, comment, after := cutSection(t, text, heading)
		text = before + comment + "\n" + body + after
	}
	path := f.path("projects", "p", "tasks", "001-a.md")
	writeFile(t, f.Crew, text, "projects", "p", "tasks", "001-a.md")

	crewPrints(t, f.Crew, "migrate")
	records, err := (Task{Doc{Path: path}}).readRecords()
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

	for heading, typed := range map[string]string{learnHeading: "Ask about limits.", decisionsHeading: "A note typed by hand."} {
		before, _, after := cutSection(t, text, heading)
		text = before + typed + after
	}
	text = regexp.MustCompile(`(?m)^(`+strings.Join(retiredKeys, "|")+`):.*\n`).ReplaceAllString(text, "")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != text {
		t.Errorf("crew migrate left the file as\n%s\nwant\n%s", b, text)
	}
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
