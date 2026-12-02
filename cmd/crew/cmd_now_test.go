package main

import (
	"strings"
	"testing"
)

func TestNowRecordsTheWorkersLine(t *testing.T) {
	r := newRecorder(t, ledgerFormat)
	if err := r.task.Set("status", "working"); err != nil {
		t.Fatal(err)
	}
	full := strings.Repeat("é", nowLineCap) // the cap counts characters, not bytes
	for _, line := range []string{"waiting for CI\n  on 1a2b3c4", full} {
		if out, err := r.run(t, cmdNow, testTask, line); err != nil || out != "recorded what 001-task's worker is doing; crew status shows it\n" {
			t.Errorf("crew now %q printed %q, %v", line, out, err)
		}
	}
	if got, _ := git(r.Home, "log", "-1", "--format=%s"); got != "now "+testTask {
		t.Errorf("the last commit is %q, want crew now's", got)
	}
	records, err := r.task.Records()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, rec := range records {
		got = append(got, rec.By+": "+rec.NowLine().Line)
	}
	if want := []string{"crew now: waiting for CI on 1a2b3c4", "crew now: " + full}; strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("records =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestNowRefusesALineItCantShow(t *testing.T) {
	for _, c := range []struct {
		name, line, want string
	}{
		{"an empty line", " \n ", "say what 001-task's worker is doing in 1 to 120 characters, not 0"},
		{"a line over the cap", strings.Repeat("é", nowLineCap+1), "say what 001-task's worker is doing in 1 to 120 characters, not 121"},
		{"a task not in flight", "writing the brief", "001-task is 'draft': only a task in flight has a worker to say what it's doing"},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRecorder(t, ledgerFormat) // its task is a draft
			if _, err := r.run(t, cmdNow, testTask, c.line); err == nil || err.Error() != c.want {
				t.Errorf("got %v, want %q", err, c.want)
			}
			r.unchanged(t, c.name)
		})
	}
}
