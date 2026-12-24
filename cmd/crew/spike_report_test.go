package main

import (
	"slices"
	"testing"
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
