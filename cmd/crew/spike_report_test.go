package main

import (
	"errors"
	"fmt"
	"regexp"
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

// crew status shows a spike the driver ran as it does one with no step on record:
// as a report to read until it's dismissed or abandoned, and then only with
// --done. While the report waits, the two differ only in their status word.
func TestStatusListsAReportedSpikeLikeADoneOne(t *testing.T) {
	ends := map[string]func(*testing.T, testCrew, Task){
		"dismissed": func(t *testing.T, f testCrew, spike Task) { f.dismiss(t, spike) },
		"abandoned": func(t *testing.T, f testCrew, spike Task) {
			if err := cmdSet(f.Crew, []string{spike.ID(), "status", "abandoned"}); err != nil {
				t.Fatal(err)
			}
		},
	}
	for _, tc := range []struct {
		name   string
		fields []string // the spike's front matter
		asks   bool     // the spike has an open question
	}{
		{name: "in a goal, informing its draft", fields: []string{"goal: 001-g", "informs: 010-goal-draft"}},
		{name: "in no goal"},
		{name: "informing a draft with nothing else to learn", fields: []string{"informs: 011-draft"}},
		{name: "dispatched ahead of a task it depends on", fields: []string{"depends_on: 012-ready"}},
		{name: "with an open question", asks: true},
	} {
		for ended, end := range ends {
			t.Run(tc.name+", then "+ended, func(t *testing.T) {
				// shown is what status prints while the report waits, once the wait
				// has ended, and then with --done, each run of spaces as one.
				shown := func(driven bool) (waiting, after, withDone string) {
					f := newTestCrew(t, "git")
					f.goalTask(t)
					reportTask(t, f.Crew, "p", "010-goal-draft", false, "status: draft", "goal: 001-g")
					reportTask(t, f.Crew, "p", "011-draft", false, "status: draft")
					reportTask(t, f.Crew, "p", "012-ready", false, "status: ready")
					spike := f.task(t, append([]string{"kind: spike"}, tc.fields...)...)
					if tc.asks {
						opened(t, spike, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which way?"})
					}
					if driven {
						f.enter(t, spike, worker.WithReader{Reader: "user"})
					} else {
						f.set(t, spike, "status", "done")
					}
					status := func(doneToo bool) string {
						text := plainText(buildReport(f.Crew, []string{"p"}, othersWaiting, doneToo, statusReads{}))
						return regexp.MustCompile(` +`).ReplaceAllString(text, " ")
					}
					waiting = status(false)
					end(t, f, spike)
					return waiting, status(false), status(true)
				}
				waiting, after, withDone := shown(true)
				wantWaiting, wantAfter, wantWithDone := shown(false)
				if !strings.Contains(waiting, testTask+" reported ") || !strings.Contains(waiting, "spikes to read or dismiss in p: ") {
					t.Errorf("while its report waits, status doesn't list it as a report to read:\n%s", waiting)
				}
				if got := strings.ReplaceAll(waiting, " reported", " done"); got != wantWaiting {
					t.Errorf("while its report waits, status prints\n%s\nwant, but for the word reported,\n%s", waiting, wantWaiting)
				}
				if strings.Contains(after, testTask) || strings.Contains(after, "spikes to read") {
					t.Errorf("once it's %s, status still lists it:\n%s", ended, after)
				}
				if after != wantAfter {
					t.Errorf("once it's %s, status prints\n%s\nwant\n%s", ended, after, wantAfter)
				}
				if withDone != wantWithDone {
					t.Errorf("once it's %s, status --done prints\n%s\nwant\n%s", ended, withDone, wantWithDone)
				}
			})
		}
	}
}

// A spike dispatched ahead of what it depends on no longer waits for it once its
// report waits: no other task's row says it does, and it holds up nothing.
func TestAReportedSpikeWaitsForNoTask(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	reportTask(t, f.Crew, "q", "020-elsewhere", false, "status: ready")
	spike := f.taskAt(t, worker.WithReader{Reader: "user"}, "kind: spike", "depends_on: q/020-elsewhere")
	view := statusView{Crew: f.Crew}
	if notes := view.waitedFromElsewhere(); len(notes) > 0 {
		t.Errorf("status says a task in q is waited on: %v", notes)
	}
	if ahead := newDependencies(f.Crew, f.branches("p")).ahead(spike); len(ahead) > 0 {
		t.Errorf("%v stand between the spike and its dispatch, want nothing", ahead)
	}
}
