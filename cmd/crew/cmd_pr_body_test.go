package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// bodyFile is a file holding body, as a worker writes its PR body.
func bodyFile(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "pr-body.md")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPRBodyRecordsTheNewestBody(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	for _, body := range []string{"Adds paging.\n", "Adds paging and sorting.\n"} {
		if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, body)}); err != nil {
			t.Fatalf("pr-body %q: %v", body, err)
		}
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	r, ok := prBodyRecord(records)
	if want := "Adds paging and sorting."; !ok || r.PRBody().Text != want {
		t.Errorf("PR body recorded = %q, want the newest, %q", r.PRBody(), want)
	}
}

// An Evidence heading in a fenced block is an example, not a section.
func TestPRBodyTakesAFencedEvidenceHeading(t *testing.T) {
	f := newTestCrew(t, "git")
	f.task(t)
	body := "Adds paging.\n\n```\n## Evidence\n```\n"
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, body)}); err != nil {
		t.Errorf("pr-body with a fenced Evidence heading: %v", err)
	}
}

func TestPRBodyRefusesAnEvidenceSectionOfItsOwn(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	for _, body := range []string{
		"Adds paging.\n\n## Evidence \n\n1. It pages.\n",
		"Adds paging.\r\n\r\n## Evidence\r\n1. It pages.\r\n",
	} {
		path := bodyFile(t, body)
		err := cmdPRBody(f.Crew, []string{testTask, path})
		want := path + " has an ## Evidence section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence"
		if err == nil || err.Error() != want {
			t.Errorf("pr-body %q = %v, want %q", body, err, want)
		}
	}
	if records, _ := task.Records(); len(records) > 0 {
		t.Errorf("a refused pr-body recorded %v", records)
	}
}

// Where a project follows its repo's own PR conventions, the body is the
// worker's to shape: crew pr-body takes an Evidence section of its own, and
// says nothing of crew's list.
func TestPRBodyTakesAnEvidenceSectionUnderRepoConventions(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.setting(t, "PR_CONVENTIONS=repo")
	body := "## What\n\nAdds paging.\n\n## Evidence\n\n- `go test ./...` passes.\n"
	said := watchTerminal(t)
	err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, body)})
	if out := said(); err != nil || out != "recorded 001-task's PR body: crew hand-over writes it to the PR, with the attribution line\n" {
		t.Errorf("pr-body with an Evidence section of its own = %v, and said %q; want it recorded", err, out)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := prBodyRecord(records); !ok || r.PRBody().Text != strings.TrimRight(body, "\n") {
		t.Errorf("PR body recorded = %+v, want %q", r.Payload, body)
	}
}

// The worker opens its PR with the file it recorded, so crew pr-body ends the
// file with the attribution line, once however often it's recorded. The record
// leaves the line out, for hand-over to add after the Evidence list.
func TestPRBodyEndsTheFileWithTheAttributionLine(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	path := bodyFile(t, "Adds paging.\n")
	for range 2 {
		if err := cmdPRBody(f.Crew, []string{testTask, path}); err != nil {
			t.Fatal(err)
		}
	}
	file, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Adds paging.\n\n" + attribution + "\n"; string(file) != want {
		t.Errorf("the body file = %q, want %q", file, want)
	}
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := prBodyRecord(records); !ok || r.PRBody().Text != "Adds paging." {
		t.Errorf("PR body recorded = %+v, want the body without the line", r.Payload)
	}
}
