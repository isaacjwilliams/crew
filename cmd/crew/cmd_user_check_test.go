package main

import (
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// A user check can be recorded at brief time, or later as the user's decision.
func TestUserChecksReadBackAsRecorded(t *testing.T) {
	r := newRecorder(t, ledgerFormat)
	if out, err := r.run(t, cmdUserCheck, testTask, "1", "Only a live session shows it"); err != nil || out != "criterion 1 is a user check\n" {
		t.Errorf("user-check on the draft printed %q, %v", out, err)
	}
	if err := r.task.Set("status", "working"); err != nil {
		t.Fatal(err)
	}
	if out, err := r.run(t, cmdUserCheck, testTask, "3", "Needs  a real\nterminal"); err != nil || out != "criterion 3 is a user check\n" {
		t.Errorf("user-check on the task in flight printed %q, %v", out, err)
	}
	if got, _ := git(r.Home, "log", "-1", "--format=%s"); got != "user-check "+testTask {
		t.Errorf("the last commit is %q, want user-check's", got)
	}

	records, err := r.task.Records()
	if err != nil {
		t.Fatal(err)
	}
	today := time.Now().Format("2006-01-02")
	var got []string
	for _, rec := range records {
		u := rec.UserCheck()
		got = append(got, fmt.Sprintf("%s by %s on %q: %q", rec.At.Local().Format("2006-01-02"), rec.By, u.Criterion, u.Why))
	}
	want := []string{
		today + ` by crew user-check on "one": "Only a live session shows it"`,
		today + ` by crew user-check on "three": "Needs a real terminal"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("records =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if covered, gone := userChecks(r.task.AcceptanceCriteria(), records); !slices.Equal(slices.Sorted(maps.Keys(covered)), []int{1, 3}) || gone != nil {
		t.Errorf("user checks cover %v, and %d cover none; want criteria 1 and 3", slices.Sorted(maps.Keys(covered)), len(gone))
	}
}

func TestUserCheckRefusesWhatItCantRecord(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"a criterion past the last", []string{"4", "Needs a terminal"}, "001-task has no criterion 4: its Acceptance criteria has 3 '- ' item(s)"},
		{"criterion 0", []string{"0", "Needs a terminal"}, "001-task has no criterion 0: its Acceptance criteria has 3 '- ' item(s)"},
		{"a criterion that isn't a number", []string{"two", "Needs a terminal"}, "001-task has no criterion two: its Acceptance criteria has 3 '- ' item(s)"},
		{"a user check with no why", []string{"2", " "}, "say why only the user can check it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRecorder(t, ledgerFormat)
			if _, err := r.run(t, cmdUserCheck, append([]string{testTask}, c.args...)...); err == nil || err.Error() != c.want {
				t.Errorf("got %v, want %q", err, c.want)
			}
			r.unchanged(t, c.name)
		})
	}
}

// A user check names its criterion by its first line, so it can't be recorded
// for a criterion with the same first line as another.
func TestUserCheckRefusesACriterionWithAnothersFirstLine(t *testing.T) {
	r := newRecorder(t, ledgerFormat)
	file, _ := os.ReadFile(r.task.Path)
	os.WriteFile(r.task.Path, []byte(strings.Replace(string(file), "- three\n", "- one\n  in another way\n", 1)), 0o644)
	runIn(t, r.Home, "git", "commit", "-qam", "the task")
	want := `another criterion of 001-task has the same first line as criterion 3, "one": reword one, so a user check can tell them apart`
	if _, err := r.run(t, cmdUserCheck, testTask, "3", "Needs a terminal"); err == nil || err.Error() != want {
		t.Errorf("got %v, want %q", err, want)
	}
	r.unchanged(t, "user-check")
}

func TestUserCheckRefusesBeforeMigrate(t *testing.T) {
	refusesBeforeMigrate(t, "user-check", cmdUserCheck, "2", "Needs a terminal")
}
