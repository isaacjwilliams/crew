package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// recorder is a home with one draft, testTask, whose criteria are "one"
// (running over two lines), "two" and "three", and a decision typed under
// Decisions. Its project's ledger is in the format given: 3 is as crew migrate
// left it before decisions and user checks were records, which need no
// migration; 2 is a home that upgraded but hasn't run crew migrate.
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

// refusesBeforeMigrate checks that, in a home that upgraded but hasn't run crew
// migrate, cmd run on testTask with args refuses, naming crew migrate, and
// writes nothing: the project's records can't be read.
func refusesBeforeMigrate(t *testing.T, name string, cmd func(*Crew, []string) error, args ...string) {
	t.Helper()
	r := newRecorder(t, "2")
	out, err := r.run(t, cmd, append([]string{testTask}, args...)...)
	if want := "p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want || out != "" {
		t.Errorf("got %q, %v; want nothing printed and %q", out, err, want)
	}
	r.unchanged(t, name)
}

func TestDecisionsReadBackAsRecorded(t *testing.T) {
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

	records, err := r.task.Records()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rec := range records {
		d := rec.Decided()
		got = append(got, fmt.Sprintf("%s %s by %s: %q", rec.At.Local().Format("2006-01-02"), d.Call, rec.By, d.Text))
	}
	want := []string{
		today + ` user by crew decide: "Keep the cache"`,
		today + ` lead by crew decide: "Use Redis"`,
		today + ` worker by crew decide: "Split the reader out,\n\nand test it alone"`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("records =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestDecideRefusesWhatItCantRecord(t *testing.T) {
	for _, c := range []struct {
		name string
		args []string
		want string
	}{
		{"an empty decision", []string{"user", " \n "}, "say what was decided"},
		{"an unknown whose-call", []string{"Isaac", "Keep it"}, "whose call was it: user, lead or worker? Not 'Isaac'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRecorder(t, "3")
			if _, err := r.run(t, cmdDecide, append([]string{testTask}, c.args...)...); err == nil || err.Error() != c.want {
				t.Errorf("got %v, want %q", err, c.want)
			}
			r.unchanged(t, c.name)
		})
	}
}

func TestDecideRefusesBeforeMigrate(t *testing.T) {
	refusesBeforeMigrate(t, "decide", cmdDecide, "user", "Keep it")
}
