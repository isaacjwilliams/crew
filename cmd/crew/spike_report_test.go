package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// eachSpike runs check on a goal's spike whose report waits on its reader, and on
// one that's done, with no step on record: only that one is delivered.
func eachSpike(t *testing.T, check func(t *testing.T, f testCrew, g Goal, spike Task, delivered bool)) {
	t.Helper()
	for _, delivered := range []bool{false, true} {
		t.Run(fmt.Sprintf("delivered %v", delivered), func(t *testing.T) {
			f := newTestCrew(t, "git")
			g, spike := f.goalTask(t)
			f.set(t, spike, "kind", "spike")
			if delivered {
				f.set(t, spike, "status", "done")
			} else {
				reportWaits(t, f, spike)
			}
			check(t, f, g, spike, delivered)
		})
	}
}

// reportWaits puts a goal's spike in the step where its report waits on the goal
// lead.
func reportWaits(t *testing.T, f testCrew, spike Task) {
	t.Helper()
	add(t, spike, Record{Payload: &Concluded{"yes, by cursor"}})
	f.enter(t, spike, worker.WithReader{Reader: "goal-lead"})
}

// reportDismissed records that the spike's reader is through with its report.
func reportDismissed(t *testing.T, f testCrew, spike Task) {
	t.Helper()
	reportWaits(t, f, spike)
	f.dismiss(t, spike)
}

// dismiss runs crew dismiss on the spike.
func (f testCrew) dismiss(t *testing.T, spike Task) {
	t.Helper()
	said := watchTerminal(t)
	err := cmdDismiss(f.Crew, []string{spike.ID()})
	if out := said(); err != nil {
		t.Fatalf("crew dismiss: %v\n%s", err, out)
	}
}

// A spike whose driver has its conclusion reads as reported until its reader is
// through with it, then as done, whatever its front matter says.
func TestASpikesStatusFollowsItsReport(t *testing.T) {
	for _, tc := range []struct {
		name, frontMatter string
		place             func(*testing.T, testCrew, Task)
		want              Status
	}{
		{"its report waits", "working", reportWaits, Reported},
		{"its report waits, done before it had a step", "done", reportWaits, Reported},
		{"dismissed", "working", reportDismissed, Done},
		{"done, with no step on record", "done", func(*testing.T, testCrew, Task) {}, Done},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, "kind: spike", "status: "+tc.frontMatter)
			tc.place(t, f, task)
			if got := task.Status(); got != tc.want {
				t.Errorf("it reads as %s, want %s", got, tc.want)
			}
		})
	}
}

// Dismissing a spike from the wait records the dismissal and the move together,
// so no task is left dismissed and still waiting. It needs no worktree.
func TestDismissDeliversASpikeWhoseReportWaits(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.WithReader{Reader: "user"}, "kind: spike")
	f.set(t, task, "worktree", "/gone")
	from, _ := git(f.Home, "rev-parse", "HEAD")
	f.dismiss(t, task)
	if got, want := f.recordCommits(t, task, from), []string{"dismissed stepped "}; !slices.Equal(got, want) {
		t.Errorf("the ledger commits added %q, want %q", got, want)
	}
	if got := movesOf(t, task); !slices.Equal(got, []string{"Dismissed"}) || lastStep(t, task) != "delivered" {
		t.Errorf("it made the moves %q to %s, want Dismissed to delivered", got, lastStep(t, task))
	}
}

// A spike's goal lead is sent its report while it waits, with the line a done
// spike's gets, and isn't sent it again once it's dismissed.
func TestGoalFollowupSendsAReportThatWaitsOnce(t *testing.T) {
	f := newTestCrew(t, "git")
	g, spike := f.goalTask(t)
	f.set(t, spike, "kind", "spike")
	reportWaits(t, f, spike)
	followup := func() {
		t.Helper()
		f.fakes.claude.Jobs = []fakeJob{{ID: "g1", State: "idle", SessionID: "g1-session"}}
		said := watchTerminal(t)
		err := f.goalFollowup(g)
		said()
		if quiet := (*exitError)(nil); err != nil && !errors.As(err, &quiet) {
			t.Fatal(err)
		}
	}
	followup()
	if n := len(f.fakes.claude.Launches); n != 1 || !strings.Contains(strings.Join(f.fakes.claude.Launches[0], " "), testTask+" reported: yes, by cursor") {
		t.Fatalf("followup launched %d time(s), %q; want the report sent while it waits", n, f.fakes.claude.Launches)
	}
	f.dismiss(t, spike)
	followup()
	if n := len(f.fakes.claude.Launches); n != 1 {
		t.Errorf("once the spike was dismissed, followup sent its report again: %q", f.fakes.claude.Launches)
	}
}
