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

// While the report of a spike the driver ran waits, crew status shows it as it
// does a done spike with no step on record, but for its status word.
func TestStatusShowsAReportedSpikeAsADoneOne(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fields []string // the spike's front matter
		asks   bool     // the spike has an open question
	}{
		{name: "in a goal, informing its draft", fields: []string{"goal: 001-g", "informs: 010-goal-draft"}},
		{name: "in no goal"},
		// The draft folds into the count of drafts, as it has no spike to wait for.
		{name: "informing a draft with nothing else to learn", fields: []string{"informs: 011-draft"}},
		// Its row says nothing of the dependency.
		{name: "dispatched ahead of a task it depends on", fields: []string{"depends_on: 012-ready"}},
		{name: "with an open question", asks: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// shown is what status prints, each run of spaces as one.
			shown := func(status string) string {
				f := newTestCrew(t, "git")
				f.goalTask(t) // for its goal: the spike replaces its task
				reportTask(t, f.Crew, "p", "010-goal-draft", false, "status: draft", "goal: 001-g")
				reportTask(t, f.Crew, "p", "011-draft", false, "status: draft")
				reportTask(t, f.Crew, "p", "012-ready", false, "status: ready")
				spike := f.task(t, append([]string{"kind: spike"}, tc.fields...)...)
				if tc.asks {
					opened(t, spike, Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Which way?"})
				}
				if status == "reported" {
					f.enter(t, spike, worker.WithReader{Reader: "user"})
				} else {
					f.set(t, spike, "status", status)
				}
				text := plainText(buildReport(f.Crew, []string{"p"}, othersWaiting, false, statusReads{}))
				return regexp.MustCompile(` +`).ReplaceAllString(text, " ")
			}
			reported, done := shown("reported"), shown("done")
			if !strings.Contains(reported, testTask+" reported ") {
				t.Errorf("status has no row for the reported spike:\n%s", reported)
			}
			if strings.ReplaceAll(reported, " reported", " done") != done {
				t.Errorf("status prints\n%s\nwant, but for the word reported,\n%s", reported, done)
			}
		})
	}
}

// Once a reported spike is dismissed or abandoned, status lists it only with
// --done. The draft it informs still names it, with its status.
func TestAReportedSpikeLeavesStatusOnceItsWaitEnds(t *testing.T) {
	for _, tc := range []struct {
		status string // the spike's, once its wait has ended
		end    func(testCrew, Task) error
	}{
		{"done", func(f testCrew, spike Task) error { return cmdDismiss(f.Crew, []string{spike.ID()}) }},
		{"abandoned", func(f testCrew, spike Task) error {
			return cmdSet(f.Crew, []string{spike.ID(), "status", "abandoned"})
		}},
	} {
		t.Run(tc.status, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.goalTask(t) // for its goal: the spike replaces its task
			reportTask(t, f.Crew, "p", "010-draft", false, "status: draft", "goal: 001-g")
			spike := f.taskAt(t, worker.WithReader{Reader: "user"}, "kind: spike", "goal: 001-g", "informs: 010-draft")
			if err := tc.end(f, spike); err != nil {
				t.Fatal(err)
			}
			status := func(doneToo bool) string {
				return plainText(buildReport(f.Crew, []string{"p"}, othersWaiting, doneToo, statusReads{}))
			}
			text := status(false)
			for _, gone := range []string{testTask, "to read"} {
				if strings.Contains(text, gone) {
					t.Errorf("status still says %q:\n%s", gone, text)
				}
			}
			if !strings.Contains(text, "001 "+tc.status) {
				t.Errorf("the draft doesn't name its spike as %s:\n%s", tc.status, text)
			}
			if text := status(true); !strings.Contains(text, testTask) {
				t.Errorf("status --done doesn't list the spike:\n%s", text)
			}
		})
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
