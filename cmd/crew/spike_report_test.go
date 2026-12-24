package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// What crew does around a goal's spike goes by whether its report has been
// delivered: a task that depends on it, its goal, and the tick that cleans up.
func TestWhatFollowsASpikeWaitsUntilItIsDelivered(t *testing.T) {
	for _, tc := range []struct {
		name      string
		spike     func(t *testing.T, f testCrew, spike Task)
		delivered bool
	}{
		{"working, with no record of a step", func(*testing.T, testCrew, Task) {}, false},
		{"done, with no record of a step", func(t *testing.T, f testCrew, spike Task) { f.set(t, spike, "status", "done") }, true},
		{"in the wait for its reader", reportWaits, false},
		{"in that wait, and done before it had a step", func(t *testing.T, f testCrew, spike Task) {
			f.set(t, spike, "status", "done")
			reportWaits(t, f, spike)
		}, false},
		{"dismissed from that wait", func(t *testing.T, f testCrew, spike Task) {
			reportWaits(t, f, spike)
			f.dismiss(t, spike)
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			g, spike := f.goalTask(t)
			f.set(t, spike, "kind", "spike")
			f.fakes.claude.Jobs = append(f.fakes.claude.Jobs, fakeJob{ID: "w1", State: "idle", SessionID: "w1-session"})
			tc.spike(t, f, spike)
			waiting := taskOnMain(t, f.Crew, "002-waiting", Ready, "depends_on: "+testTask)

			deps, err := f.pendingDeps(f.branches("p"), waiting)
			if err != nil {
				t.Fatal(err)
			}
			if released := len(deps) == 0; released != tc.delivered {
				t.Errorf("the task that depends on it can be dispatched: %v, want %v", released, tc.delivered)
			}
			if dropped := f.withoutDelivered(waiting, testTask) == ""; dropped != tc.delivered {
				t.Errorf("crew set drops it from a depends_on: %v, want %v", dropped, tc.delivered)
			}
			if finished := f.goalFinished(g); finished != tc.delivered {
				t.Errorf("its goal is finished: %v, want %v", finished, tc.delivered)
			}

			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			as, err := f.listAgents()
			if err != nil {
				t.Fatal(err)
			}
			steps := recordSteps(t)
			f.tickTask(p, f.branches("p"), spike, as, false, &tickNews{c: f.Crew})
			if cleans := slices.Contains(steps(), "cleanup "+spike.Path); cleans != tc.delivered {
				t.Errorf("crew tick cleans up after it: %v, want %v", cleans, tc.delivered)
			}
			f.cleanupWith(t, testTask)
			if gone := !isDir(f.worktree()); gone != tc.delivered {
				t.Errorf("crew cleanup removed its worktree: %v, want %v", gone, tc.delivered)
			}
			if gone := !gitOK(f.repo, "rev-parse", "-q", "--verify", "refs/heads/"+testBranch); gone != tc.delivered {
				t.Errorf("crew cleanup deleted its branch here: %v, want %v", gone, tc.delivered)
			}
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
// through with it, then as done, whatever its front matter says. Only an abandon
// comes before that.
func TestASpikesStatusFollowsItsReport(t *testing.T) {
	for _, tc := range []struct {
		name, frontMatter, kind string
		step                    worker.Step
		want                    Status
	}{
		{"its report waits", "working", "spike", worker.WithReader{Reader: "user"}, Reported},
		{"its report waits, done before it had a step", "done", "spike", worker.WithReader{Reader: "user"}, Reported},
		{"delivered", "working", "spike", worker.Delivered{}, Done},
		{"abandoned while its report waited", "abandoned", "spike", worker.WithReader{Reader: "user"}, Abandoned},
		{"still trying", "needs-input", "spike", worker.Trying{}, NeedsInput},
		{"a build delivered", "merged", "build", worker.Delivered{}, Merged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, tc.step, "kind: "+tc.kind, "status: "+tc.frontMatter)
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

// A spike whose report waits is sent to its goal lead once, with the line a done
// spike's report gets, whether it's dismissed before then or after.
func TestGoalFollowupSendsAReportThatWaitsOnce(t *testing.T) {
	for _, dismissedFirst := range []bool{false, true} {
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
		if dismissedFirst {
			f.dismiss(t, spike)
		}
		followup()
		sent := len(f.fakes.claude.Launches)
		if !dismissedFirst {
			f.dismiss(t, spike)
		}
		followup()
		if n := len(f.fakes.claude.Launches); sent != 1 || n != 1 || !strings.Contains(strings.Join(f.fakes.claude.Launches[0], " "), testTask+" reported: yes, by cursor") {
			t.Errorf("dismissed first %v: the first followup launched %d time(s) and both %d, %q; want the report sent by the first alone", dismissedFirst, sent, n, f.fakes.claude.Launches)
		}
	}
}
