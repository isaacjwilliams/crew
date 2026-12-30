package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A file crew makes holds no guidance comments: crew show is for people, and
// each writer's rules are in its instructions. The gardener and misses copy the
// proposal template themselves.
func TestNewFilesHoldNoComments(t *testing.T) {
	f := newTestCrew(t, "git")
	for _, name := range []string{"task.md", "goal.md", "proposal.md"} {
		b, err := os.ReadFile("../../templates/" + name)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "<!--") {
			t.Errorf("templates/%s holds a comment", name)
		}
		writeFile(t, f.Crew, string(b), "templates", name)
	}

	crewPrints(t, f.Crew, "new", "A build", "--project", "p")
	files, err := filepath.Glob(f.path("projects", "p", "tasks", "*.md"))
	if err != nil || len(files) != 1 {
		t.Fatalf("tasks holds %q, %v; want the new one", files, err)
	}
	if text := contents(t, Doc{Path: files[0]}); strings.Contains(text, "<!--") {
		t.Errorf("the new task holds a comment:\n%s", text)
	}
}
