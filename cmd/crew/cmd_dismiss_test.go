package main

import (
	"fmt"
	"strings"
	"testing"
)

// newSpike is a home whose testTask is of the kind and in the status given, in
// a migrated ledger: a done spike is the one crew dismiss takes.
func newSpike(t *testing.T, kind, status string) recorder {
	t.Helper()
	r := newRecorder(t, ledgerFormat)
	writeFile(t, r.Crew, "---\nid: "+testTask+"\nproject: p\nkind: "+kind+"\nstatus: "+status+"\n---\n# Spike\n\n## Report\nAnswer: yes\n\n## Log\n",
		"projects", "p", "tasks", testTask+".md")
	runIn(t, r.Home, "git", "commit", "-qam", "the task")
	return r
}

func TestDismissTakesADoneSpikeOffStatus(t *testing.T) {
	r := newSpike(t, "spike", "done")
	if waits, err := r.task.AwaitsDismissal(); err != nil || !waits {
		t.Fatalf("before crew dismiss, AwaitsDismissal = %v, %v; want true", waits, err)
	}
	if out, err := r.run(t, cmdDismiss, testTask); err != nil || out != "dismissed "+testTask+": crew status no longer lists it\n" {
		t.Fatalf("crew dismiss = %q, %v", out, err)
	}
	if waits, err := r.task.AwaitsDismissal(); err != nil || waits {
		t.Errorf("after crew dismiss, AwaitsDismissal = %v, %v; want false", waits, err)
	}
	if got, _ := git(r.Home, "log", "-1", "--format=%s"); got != "dismiss "+testTask {
		t.Errorf("committed %q, want the dismissal", got)
	}
	if got, _ := git(r.Home, "status", "--porcelain", "--", "projects"); got != "" {
		t.Errorf("left the ledger with %q uncommitted", got)
	}
}

func TestDismissRefusesWhatIsntADoneSpike(t *testing.T) {
	for _, c := range []struct{ kind, status, want string }{
		{"build", "done", testTask + " is a build: only a done spike waits to be dismissed"},
		{"spike", "working", testTask + " is 'working': a spike waits to be dismissed only once it's done"},
		{"spike", "abandoned", testTask + " is 'abandoned': a spike waits to be dismissed only once it's done"},
	} {
		t.Run(c.kind+" "+c.status, func(t *testing.T) {
			r := newSpike(t, c.kind, c.status)
			if out, err := r.run(t, cmdDismiss, testTask); err == nil || err.Error() != c.want || out != "" {
				t.Errorf("got %q, %v; want nothing printed and %q", out, err, c.want)
			}
			r.unchanged(t, "dismiss")
		})
	}
}

func TestDismissRefusesASpikeDismissedAlready(t *testing.T) {
	r := newSpike(t, "spike", "done")
	if _, err := r.run(t, cmdDismiss, testTask); err != nil {
		t.Fatal(err)
	}
	out, err := r.run(t, cmdDismiss, testTask)
	if want := testTask + " was dismissed already, "; err == nil || !strings.HasPrefix(err.Error(), want) || !strings.HasSuffix(err.Error(), " by crew dismiss") || out != "" {
		t.Errorf("dismissed twice: %q, %v; want nothing printed and %q<when> by crew dismiss", out, err, want)
	}
	if records, _ := r.task.Records(); len(records) != 1 {
		t.Errorf("dismissed twice: %d records, want the first dismissal alone", len(records))
	}
}

func TestDismissRefusesBeforeMigrate(t *testing.T) {
	r := newSpike(t, "spike", "done")
	writeFile(t, r.Crew, fmt.Sprintln(ledgerFormat-1), "projects", "p", "ledger-format")
	runIn(t, r.Home, "git", "commit", "-qam", "the task")
	out, err := r.run(t, cmdDismiss, testTask)
	if want := "p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want || out != "" {
		t.Errorf("got %q, %v; want nothing printed and %q", out, err, want)
	}
	r.unchanged(t, "dismiss")
}

// Only a lead dismisses a done spike: crew migrate on a migrated ledger, crew
// sync and crew cleanup, which crew tick and crew upgrade run, leave it
// waiting on the user.
func TestNothingButCrewDismissDismissesADoneSpike(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "kind: spike", "status: done")
	writeFile(t, f.Crew, "# Task\n", "templates", "task.md")
	for _, c := range []struct {
		name string
		cmd  func(*Crew, []string) error
		args []string
	}{
		{"migrate", cmdMigrate, nil},
		{"sync", cmdSync, []string{"--quiet", "--all"}},
		{"cleanup", cmdCleanup, []string{testTask}},
	} {
		done := watchTerminal(t)
		err := c.cmd(f.Crew, c.args)
		if out := done(); err != nil {
			t.Fatalf("crew %s: %v\n%s", c.name, err, out)
		}
		if waits, err := task.AwaitsDismissal(); err != nil || !waits {
			t.Errorf("after crew %s, AwaitsDismissal = %v, %v; want it still waiting", c.name, waits, err)
		}
	}
}

// A row's crew dismiss dismisses the spike on that row, even when the default
// project has a spike of the same number.
func TestDismissalNoteNamesTheSpikeOnItsRow(t *testing.T) {
	r := newSpike(t, "spike", "done")
	writeFile(t, r.Crew, "---\nid: "+testTask+"\nproject: q\nkind: spike\nstatus: done\n---\n# Spike\n\n## Log\n",
		"projects", "q", "tasks", testTask+".md")
	writeFile(t, r.Crew, fmt.Sprintln(ledgerFormat), "projects", "q", "ledger-format")
	runIn(t, r.Home, "git", "add", "-A")
	runIn(t, r.Home, "git", "commit", "-qm", "q's spike")
	t.Setenv("CREW_PROJECT", "p")
	qs := Task{Doc{r.path("projects", "q", "tasks", testTask+".md")}}

	note := dismissalNote(r.Crew, qs).text
	arg, ok := strings.CutPrefix(note, "report to read, then crew dismiss ")
	if !ok {
		t.Fatalf("q's spike's note is %q, want a crew dismiss", note)
	}
	if _, err := r.run(t, cmdDismiss, strings.Trim(arg, "'")); err != nil {
		t.Fatalf("crew dismiss %s: %v", arg, err)
	}
	if waits, err := qs.AwaitsDismissal(); err != nil || waits {
		t.Errorf("crew dismiss %s left q's spike waiting: %v, %v", arg, waits, err)
	}
	if waits, err := r.task.AwaitsDismissal(); err != nil || !waits {
		t.Errorf("crew dismiss %s dismissed p's spike: AwaitsDismissal = %v, %v", arg, waits, err)
	}
}
