package main

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// recorder is a home with one draft, testTask, whose criteria are "one"
// (running over two lines), "two" and "three", and a decision typed under
// Decisions. Its project's ledger is in format 3, as crew migrate left it
// before decisions and user checks were records: they need no migration.
type recorder struct {
	testCrew
	task Task
}

func newRecorder(t *testing.T, ledgerFormat string) recorder {
	t.Helper()
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "---\nid: "+testTask+"\nproject: p\nstatus: draft\n---\n# Task\n\n"+
		"## Acceptance criteria\n<!-- One each. -->\n- one\n  and more of one\n- two\n- three\n\n"+
		"## Decisions\n- 2026-11-20 — Typed by hand (user)\n\n## Log\n", "projects", "p", "tasks", testTask+".md")
	writeFile(t, f.Crew, ledgerFormat+"\n", "projects", "p", "ledger-format")
	runIn(t, f.Home, "git", "add", "-A")
	runIn(t, f.Home, "git", "commit", "-qm", "the task")
	return recorder{f, Task{Doc{f.path("projects", "p", "tasks", testTask+".md")}}}
}

// run runs the crew command cmd with args, and gives what it printed.
func (r recorder) run(t *testing.T, cmd func(*Crew, []string) error, args ...string) (string, error) {
	t.Helper()
	done := watchTerminal(t)
	err := cmd(r.Crew, args)
	return done(), err
}

// unchanged fails the test unless the ledger is as newRecorder left it: no
// records, the task file as written, and no commit since.
func (r recorder) unchanged(t *testing.T, what string) {
	t.Helper()
	if _, err := os.Stat(r.task.RecordsPath()); err == nil {
		t.Errorf("%s wrote records", what)
	}
	if out, _ := git(r.Home, "status", "--porcelain", "--", "projects"); out != "" {
		t.Errorf("%s changed the ledger: %s", what, out)
	}
	if out, _ := git(r.Home, "log", "-1", "--format=%s"); out != "the task" {
		t.Errorf("%s committed %q", what, out)
	}
}

// userCheckNumbers are the criteria the task's recorded user checks cover now.
func (r recorder) userCheckNumbers(t *testing.T) []int {
	t.Helper()
	records, err := r.task.Records()
	if err != nil {
		t.Fatal(err)
	}
	checks := userChecks(r.task.AcceptanceCriteria(), records)
	delete(checks, 0)
	return slices.Sorted(maps.Keys(checks))
}

func TestDecisionsAndUserChecksReadBackAsRecorded(t *testing.T) {
	r := newRecorder(t, "3")
	today := time.Now().Format("2006-01-02")
	for _, d := range []struct{ call, text, printed string }{
		{"user", "Keep the cache", "- " + today + " — Keep the cache (user)\n"},
		{"lead", "  Use Redis\n", "- " + today + " — Use Redis (lead)\n"},
		{"worker", "Split the reader out,\n\nand test it alone", "- " + today + " — Split the reader out,\n\n  and test it alone (worker)\n"},
	} {
		if out, err := r.run(t, cmdDecide, testTask, d.call, d.text); err != nil || out != d.printed {
			t.Errorf("decide %s %q printed %q, %v; want %q", d.call, d.text, out, err, d.printed)
		}
	}
	if got, _ := git(r.Home, "log", "-1", "--format=%s"); got != "decide "+testTask {
		t.Errorf("the last commit is %q, want decide's", got)
	}
	// One user check at brief time, and one once the task is in flight.
	if out, err := r.run(t, cmdUserCheck, testTask, "1", "Only a live session shows it"); err != nil || out != "criterion 1 is a user check\n" {
		t.Errorf("user-check on the draft printed %q, %v", out, err)
	}
	if err := r.task.Set("status", "working"); err != nil {
		t.Fatal(err)
	}
	if out, err := r.run(t, cmdUserCheck, testTask, "3", "Needs  a real\nterminal"); err != nil || out != "criterion 3 is a user check\n" {
		t.Errorf("user-check on the task in flight printed %q, %v", out, err)
	}

	records, err := r.task.Records()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rec := range records {
		day := rec.At.Local().Format("2006-01-02")
		switch {
		case rec.Decided != nil:
			got = append(got, fmt.Sprintf("%s %s by %s: %q", day, rec.Decided.Call, rec.By, rec.Decided.Text))
		case rec.UserCheck != nil:
			got = append(got, fmt.Sprintf("%s check by %s on %q: %q", day, rec.By, rec.UserCheck.Criterion, rec.UserCheck.Why))
		}
	}
	want := []string{
		today + ` user by crew decide: "Keep the cache"`,
		today + ` lead by crew decide: "Use Redis"`,
		today + ` worker by crew decide: "Split the reader out,\n\nand test it alone"`,
		today + ` check by crew user-check on "one": "Only a live session shows it"`,
		today + ` check by crew user-check on "three": "Needs a real terminal"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("records =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if got := r.userCheckNumbers(t); !slices.Equal(got, []int{1, 3}) {
		t.Errorf("user checks = %v, want criteria 1 and 3", got)
	}

	// A criterion inserted ahead: the checks follow theirs to 2 and 4.
	edit := func(old, new string) {
		t.Helper()
		b, _ := os.ReadFile(r.task.Path)
		if err := os.WriteFile(r.task.Path, []byte(strings.Replace(string(b), old, new, 1)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	edit("- one\n", "- zero\n- one\n")
	if got := r.userCheckNumbers(t); !slices.Equal(got, []int{2, 4}) {
		t.Errorf("user checks after a criterion was inserted ahead = %v, want 2 and 4", got)
	}
	// Criterion one reworded: its check covers nothing until it's recorded again.
	edit("- one\n", "- one, reworded\n")
	if got := r.userCheckNumbers(t); !slices.Equal(got, []int{4}) {
		t.Errorf("user checks after criterion 2 was reworded = %v, want 4 alone", got)
	}
	if _, err := r.run(t, cmdUserCheck, testTask, "2", "Only a live session shows it"); err != nil {
		t.Fatal(err)
	}
	if got := r.userCheckNumbers(t); !slices.Equal(got, []int{2, 4}) {
		t.Errorf("user checks once criterion 2 is recorded again = %v, want 2 and 4", got)
	}
}

func TestDecideAndUserCheckRefuseWhatTheyCantRecord(t *testing.T) {
	for _, c := range []struct {
		name string
		cmd  func(*Crew, []string) error
		args []string
		want string
	}{
		{"an empty decision", cmdDecide, []string{"user", " \n "}, "say what was decided"},
		{"an unknown whose-call", cmdDecide, []string{"Isaac", "Keep it"}, "whose call was it: user, lead or worker? Not 'Isaac'"},
		{"a criterion past the last", cmdUserCheck, []string{"4", "Needs a terminal"}, "001-task has no criterion 4: its Acceptance criteria has 3 '- ' item(s)"},
		{"criterion 0", cmdUserCheck, []string{"0", "Needs a terminal"}, "001-task has no criterion 0: its Acceptance criteria has 3 '- ' item(s)"},
		{"a criterion that isn't a number", cmdUserCheck, []string{"two", "Needs a terminal"}, "001-task has no criterion two: its Acceptance criteria has 3 '- ' item(s)"},
		{"a user check with no why", cmdUserCheck, []string{"2", " "}, "say why only the user can check it"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRecorder(t, "3")
			if _, err := r.run(t, c.cmd, append([]string{testTask}, c.args...)...); err == nil || err.Error() != c.want {
				t.Errorf("got %v, want %q", err, c.want)
			}
			r.unchanged(t, c.name)
		})
	}
}

// user-decisions gives the pr-review skill's briefing the user's recorded
// decisions alone, with their dates: not a lead's or a worker's, and not what's
// typed under Decisions.
func TestUserDecisionsListsTheUsersRecordedDecisions(t *testing.T) {
	r := newRecorder(t, "3")
	for _, d := range [][2]string{{"lead", "Use Redis"}, {"user", "Keep the cache"}, {"worker", "Split the reader out"}, {"user", "Ship it\nbehind no flag"}} {
		if _, err := r.run(t, cmdDecide, testTask, d[0], d[1]); err != nil {
			t.Fatal(err)
		}
	}
	today := time.Now().Format("2006-01-02")
	want := "- " + today + " — Keep the cache (user)\n- " + today + " — Ship it\n  behind no flag (user)\n"
	if out, err := r.run(t, cmdUserDecisions, testTask); err != nil || out != want {
		t.Errorf("user-decisions = %q, %v; want %q", out, err, want)
	}
}

// In a home that upgraded but hasn't run crew migrate, the project's records
// can't be read, so each command refuses, naming crew migrate, and writes
// nothing.
func TestDecisionCommandsRefuseBeforeMigrate(t *testing.T) {
	for _, c := range []struct {
		name string
		cmd  func(*Crew, []string) error
		args []string
	}{
		{"decide", cmdDecide, []string{"user", "Keep it"}},
		{"user-check", cmdUserCheck, []string{"2", "Needs a terminal"}},
		{"user-decisions", cmdUserDecisions, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRecorder(t, "2")
			out, err := r.run(t, c.cmd, append([]string{testTask}, c.args...)...)
			if want := "p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want || out != "" {
				t.Errorf("got %q, %v; want nothing printed and %q", out, err, want)
			}
			r.unchanged(t, c.name)
		})
	}
}

// crew show gives each recorded decision after what's typed under Decisions,
// with its date and whose call it was, and each user check under the criterion
// it covers, or below the criteria when it covers none.
func TestShownTaskDecisionsAndUserChecks(t *testing.T) {
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.Local)
	file := "# A\n\n## Acceptance criteria\n<!-- One each. -->\n- one\n  and more of one\n  - nested, not a criterion\n- two\n- three\n\n" +
		"## Decisions\n<!-- Dated. -->\n- 2026-11-20 — Typed by hand (user)\n\n## Log\n- x\n"
	task := learnTask(t, file)
	if got, _ := shownTask(task.Path); got != file {
		t.Errorf("shownTask with no records = %q; want the file as it is", got)
	}
	if err := task.AddRecords(
		Record{ID: "aaaaaaaa", At: at, By: "crew decide", Decided: &Decided{"Keep the cache", "user"}},
		Record{ID: "bbbbbbbb", At: at, By: "crew user-check", UserCheck: &UserCheck{"one", "Needs a live session"}},
		Record{ID: "cccccccc", At: at.Add(time.Hour), By: "crew decide", Decided: &Decided{"Split the reader\nover two lines", ""}},
		Record{ID: "dddddddd", At: at.Add(time.Hour), By: "crew user-check", UserCheck: &UserCheck{"gone", "Needs a terminal"}},
	); err != nil {
		t.Fatal(err)
	}
	want := "# A\n\n## Acceptance criteria\n<!-- One each. -->\n- one\n  and more of one\n  - nested, not a criterion\n" +
		"  - User check, recorded 2026-11-25 10:00 by crew user-check: Needs a live session\n- two\n- three\n\n" +
		"The user check recorded 2026-11-25 11:00 by crew user-check covers no criterion: the brief no longer has \"gone\".\n\n" +
		"## Decisions\n<!-- Dated. -->\n- 2026-11-20 — Typed by hand (user)\n- 2026-11-25 — Keep the cache (user)\n" +
		"- 2026-11-25 — Split the reader\n  over two lines (whose call wasn't recorded)\n\n## Log\n- x\n"
	if got, err := shownTask(task.Path); err != nil || got != want {
		t.Errorf("shownTask =\n%s\nwant\n%s", got, want)
	}

	noSection := learnTask(t, "# B\n\n## Log\n- x\n")
	if err := noSection.AddRecords(Record{ID: "aaaaaaaa", At: at, By: "crew decide", Decided: &Decided{"Keep it", "lead"}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := shownTask(noSection.Path); got != "# B\n\n## Decisions\n- 2026-11-25 — Keep it (lead)\n\n## Log\n- x\n" {
		t.Errorf("shownTask of a task with decisions and no section = %q; want the section before Log", got)
	}

	os.WriteFile(task.RecordsPath(), []byte("oops\n"), 0o644)
	got, _ := shownTask(task.Path)
	for _, s := range []string{
		"## Acceptance criteria\ncrew can't read the user checks recorded: 001-a.records.jsonl:1: not a record crew can read",
		"- 2026-11-20 — Typed by hand (user)\ncrew can't read the decisions recorded: 001-a.records.jsonl:1: not a record crew can read",
	} {
		if !strings.Contains(got, s) {
			t.Errorf("shownTask with an unreadable records file =\n%s\nwant it to hold\n%s", got, s)
		}
	}

	// Before crew migrate, nothing can have been recorded: what's typed is shown as it is.
	os.Remove(task.RecordsPath())
	os.WriteFile(ledgerFormatPath(filepath.Dir(filepath.Dir(task.Path))), []byte("2\n"), 0o644)
	if got, _ := shownTask(task.Path); !strings.Contains(got, file[strings.Index(file, "## Acceptance"):strings.Index(file, "\n\n## Log")]) {
		t.Errorf("shownTask in a project not yet migrated =\n%s\nwant its criteria and decisions as typed", got)
	}
}
