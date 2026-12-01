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
