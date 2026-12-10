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
	run := func(cmd func(*Crew, []string) error, args ...string) {
		t.Helper()
		done := watchTerminal(t)
		err := cmd(f.Crew, args)
		done()
		if err != nil {
			t.Fatalf("%q: %v", args, err)
		}
	}
	idea := proposal(t, f, "2026-12-10-an-idea", "status: open")

	run(cmdNew, "A build", "--project", "p")
	run(cmdNew, "A fix", "--project", "p", "--kind", "fix")
	run(cmdNew, "A refine", "--project", "p", "--kind", "refine")
	run(cmdNew, "A spike", "--project", "p", "--kind", "spike")
	run(cmdPromote, idea.Path)
	run(cmdGoal, "new", "A goal", "--project", "p")
	run(cmdPropose, "Another idea", "--project", "p", "--why", "It's worth it.")

	for dir, want := range map[string]int{"tasks": 5, "goals": 1, "proposals": 2} {
		files, err := filepath.Glob(f.path("projects", "p", dir, "*.md"))
		if err != nil || len(files) != want {
			t.Fatalf("%s holds %q, %v; want %d files", dir, files, err, want)
		}
		for _, file := range files {
			if text := contents(t, Doc{file}); strings.Contains(text, "<!--") {
				t.Errorf("%s holds a comment:\n%s", filepath.Base(file), text)
			}
		}
	}
}
