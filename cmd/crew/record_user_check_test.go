package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestUserCheckRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"user_check":{"criterion":"one","why":""}`: "a user_check record needs its criterion and its why",
		`"user_check":{"criterion":" ","why":"W"}`:  "a user_check record needs its criterion and its why",
	})
}

// A user check follows the criterion it was recorded for, by its words, however
// the criteria are renumbered, and covers none once those words change or
// another criterion has the same first line.
func TestUserChecksFollowTheirCriterion(t *testing.T) {
	check := func(criterion string) Record { return Record{Payload: &UserCheck{criterion, "Needs a terminal"}} }
	records := []Record{check("one"), check("three")}
	for _, c := range []struct {
		name     string
		criteria []string
		covered  []int
		gone     []string
	}{
		{"as recorded", []string{"one", "two", "three"}, []int{1, 3}, nil},
		{"reordered", []string{"two", "three", "one"}, []int{2, 3}, nil},
		{"one inserted ahead", []string{"zero", "one", "two", "three"}, []int{2, 4}, nil},
		{"one reworded", []string{"zero", "one, reworded", "two", "three"}, []int{4}, []string{"one"}},
		{"another with the same first line inserted", []string{"one", "two", "one", "three"}, []int{4}, []string{"one"}},
	} {
		covered, gone := userChecks(c.criteria, records)
		var goneCriteria []string
		for _, r := range gone {
			goneCriteria = append(goneCriteria, r.UserCheck().Criterion)
		}
		if got := slices.Sorted(maps.Keys(covered)); !slices.Equal(got, c.covered) || !slices.Equal(goneCriteria, c.gone) {
			t.Errorf("%s: checks cover %v, and %v cover none; want %v and %v", c.name, got, goneCriteria, c.covered, c.gone)
		}
	}
	// Recorded again for the reworded criterion, a check covers it.
	covered, _ := userChecks([]string{"zero", "one, reworded"}, append(records, check("one, reworded")))
	if got := slices.Sorted(maps.Keys(covered)); !slices.Equal(got, []int{2}) {
		t.Errorf("after the check is recorded again, checks cover %v; want 2", got)
	}
}

// A task's user checks are the criteria its user_check records cover, whether
// recorded at brief time or later, when the user decides it. Text typed into
// the file makes none: a "User check:" criterion, or a Decision of the user's
// that names one.
func TestUserChecksAreTheRecordedOnes(t *testing.T) {
	task := learnTask(t, "## Acceptance criteria\n- one\n- two\n- User check: three\n- four\n\n"+
		"## Decisions\n- 2026-11-24 — Criterion 4 is a user check: needs a terminal (user)\n\n## Log\n")
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	if err := task.AddRecords(
		Record{ID: "aaaaaaaa", At: at, By: "crew user-check", Payload: &UserCheck{"one", "Needs a live session"}},
		Record{ID: "bbbbbbbb", At: at.Add(time.Hour), By: "crew user-check", Payload: &UserCheck{"two", "The user decided it"}},
	); err != nil {
		t.Fatal(err)
	}
	userChecks := func(what string, want ...int) {
		t.Helper()
		got, err := task.UserChecks()
		if err != nil || !slices.Equal(slices.Sorted(maps.Keys(got)), want) {
			t.Errorf("%s: UserChecks = %v, %v; want %v", what, got, err, want)
		}
	}
	userChecks("as recorded", 1, 2)

	rewrite := func(from, to string) {
		b, _ := os.ReadFile(task.Path)
		os.WriteFile(task.Path, []byte(strings.Replace(string(b), from, to, 1)), 0o644)
	}
	rewrite("- one\n", "- zero\n- one\n")
	userChecks("with a criterion inserted ahead", 2, 3)
	rewrite("- two\n", "- two, reworded\n")
	userChecks("with a criterion reworded", 2)
	add(t, task, Record{Payload: &UserCheck{"two, reworded", "The user decided it again"}})
	userChecks("once it's recorded again", 2, 3)

	os.WriteFile(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))), []byte("2\n"), 0o644)
	if _, err := task.UserChecks(); !errors.Is(err, errNotMigrated) {
		t.Errorf("UserChecks in a project not yet migrated: %v; want it refused, naming crew migrate", err)
	}
}

// A criterion ends at the last indented line under it, across blank lines (a
// fenced block's, say) and blanked comments, and nothing but an indented line
// continues it.
func TestCriterionEnds(t *testing.T) {
	lines := []string{
		"- one",
		"  ```",
		"  crew show 001",
		"",
		"  crew status",
		"  ```",
		"",
		"- two",
		"",
		"",
		"- three",
		"Not a criterion, so not three's either",
		"  nor this",
	}
	if got := criterionEnds(lines); !slices.Equal(got, []int{5, 7, 10}) {
		t.Errorf("criterionEnds = %v; want [5 7 10]", got)
	}
}

// crew show gives each user check under the criterion it covers, or below the
// criteria when it covers none.
func TestShownTaskUserChecks(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	file := "# A\n\n## Acceptance criteria\n<!-- One each. -->\n- one\n  and more of one\n  - nested, not a criterion\n- two\n- three\n\n## Log\n- x\n"
	task := learnTask(t, file)
	if got, _ := shownTask(task.Path); got != file {
		t.Errorf("shownTask with no records = %q; want the file as it is", got)
	}
	if err := task.AddRecords(
		Record{ID: "bbbbbbbb", At: at, By: "crew user-check", Payload: &UserCheck{"one", "Needs a live session"}},
		Record{ID: "dddddddd", At: at.Add(time.Hour), By: "crew user-check", Payload: &UserCheck{"gone", "Needs a terminal"}},
	); err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Acceptance criteria\n<!-- One each. -->\n- one\n  and more of one\n  - nested, not a criterion\n" +
		"  - User check, recorded 2026-11-25 10:00 by crew user-check: Needs a live session\n- two\n- three\n\n" +
		"The user check recorded 2026-11-25 11:00 by crew user-check covers no criterion: no single criterion of the brief has the first line \"gone\".\n\n" +
		"## Log\n- x\n"
	if got, err := shownTask(task.Path); err != nil || got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}

	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	want = "## Acceptance criteria\ncrew can't read the user checks recorded: 001-a.records.jsonl:1: not a record crew can read"
	if got, _ := shownTask(task.Path); !strings.Contains(got, want) {
		t.Errorf("shownTask with an unreadable records file =\n%s\nwant it to hold\n%s", got, want)
	}

	// Before crew migrate, crew can't read the user checks, and says so.
	os.Remove(task.RecordsPath())
	os.WriteFile(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))), []byte("2\n"), 0o644)
	want = "## Acceptance criteria\ncrew can't read the user checks recorded: p's ledger isn't migrated to this crew's records yet: run crew migrate\n<!-- One each. -->\n- one\n"
	if got, _ := shownTask(task.Path); !strings.Contains(got, want) {
		t.Errorf("shownTask in a project not yet migrated =\n%s\nwant it to hold\n%s", got, want)
	}
}
