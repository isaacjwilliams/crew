package main

import (
	"os"
	"path/filepath"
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
	if want := "Adds paging and sorting.\n"; !ok || r.PRBody().Text != want {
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
		// A file with CRLF line endings: the fence closes before the heading.
		"Adds paging.\r\n\r\n~~~\r\nan example\r\n~~~\r\n\r\n## Evidence\r\n1. It pages.\r\n",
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
