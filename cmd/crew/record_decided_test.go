package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecidedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"decided":{"text":" ","call":"user"}`:        "a decided record needs its text",
		`"decided":{"text":"Keep it","call":"Isaac"}`: `a decided record's call is user, lead or worker, not "Isaac"`,
		`"decided":{"text":"Keep it","call":""}`:      `a decided record's call is user, lead or worker, not ""`,
	})
}

// crew show gives each recorded decision under Decisions, with its date and
// whose call it was, and what's typed there below them, as not decisions crew
// counts.
func TestShownTaskDecisions(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	file := "# A\n\n## Decisions\n<!-- Dated. -->\n- 2026-11-20 — Typed by hand (user)\n\n## Log\n- x\n"
	task := learnTask(t, file)
	want := "# A\n\n## Decisions\n<!-- Dated. -->\n\nTyped into the file, so not decisions crew counts (crew decide records one):\n- 2026-11-20 — Typed by hand (user)\n\n## Log\n- x\n"
	if got, _ := shownTask(task.Path); got != want {
		t.Errorf("shownTask with no records =\n%s\nwant\n%s", got, want)
	}
	if err := task.AddRecords(
		Record{ID: "aaaaaaaa", At: at, By: "crew decide", Payload: &Decided{"Keep the cache", "user"}},
		Record{ID: "cccccccc", At: at.Add(time.Hour), By: "crew decide", Payload: &Decided{"Split the reader\nover two lines", "worker"}},
	); err != nil {
		t.Fatal(err)
	}
	want = "# A\n\n## Decisions\n<!-- Dated. -->\n- 2026-11-25 — Keep the cache (user)\n" +
		"- 2026-11-25 — Split the reader\n  over two lines (worker)\n\n" +
		"Typed into the file, so not decisions crew counts (crew decide records one):\n- 2026-11-20 — Typed by hand (user)\n\n## Log\n- x\n"
	if got, err := shownTask(task.Path); err != nil || got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}

	noSection := learnTask(t, "# B\n\n## Log\n- x\n")
	if got, _ := shownTask(noSection.Path); got != "# B\n\n## Log\n- x\n" {
		t.Errorf("shownTask of a task with no decisions and no section = %q; want the file as it is", got)
	}
	if err := noSection.AddRecords(Record{ID: "aaaaaaaa", At: at, By: "crew decide", Payload: &Decided{"Keep it", "lead"}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := shownTask(noSection.Path); got != "# B\n\n## Decisions\n- 2026-11-25 — Keep it (lead)\n\n## Log\n- x\n" {
		t.Errorf("shownTask of a task with decisions and no section = %q; want the section before Log", got)
	}

	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	want = "## Decisions\n<!-- Dated. -->\ncrew can't read the decisions recorded: 001-a.records.jsonl:1: not a record crew can read: invalid character 'o' looking for beginning of value\n\n" +
		"Typed into the file, so not decisions crew counts (crew decide records one):\n- 2026-11-20 — Typed by hand (user)\n"
	if got, _ := shownTask(task.Path); !strings.Contains(got, want) {
		t.Errorf("shownTask with an unreadable records file =\n%s\nwant it to hold\n%s", got, want)
	}

	// Before crew migrate, crew can't read the decisions, and says so above
	// what's typed, which is shown as it is.
	os.Remove(task.RecordsPath())
	os.WriteFile(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))), []byte("2\n"), 0o644)
	want = "## Decisions\n<!-- Dated. -->\ncrew can't read the decisions recorded: p's ledger isn't migrated to this crew's records yet: run crew migrate\n- 2026-11-20 — Typed by hand (user)\n"
	if got, _ := shownTask(task.Path); !strings.Contains(got, want) {
		t.Errorf("shownTask in a project not yet migrated =\n%s\nwant it to hold\n%s", got, want)
	}
}
