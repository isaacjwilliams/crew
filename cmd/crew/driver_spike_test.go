package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// spikeAt is a spike in Trying, whose branch only this machine has.
func (f testCrew) spikeAt(t *testing.T, fields ...string) Task {
	t.Helper()
	task := f.taskAt(t, worker.Trying{}, append([]string{"kind: spike"}, fields...)...)
	gitRepo{t, task.Worktree()}.git("push", "-q", "origin", "--delete", testBranch)
	return task
}

// conclusionsOf are the conclusions the task's records hold, oldest first.
func conclusionsOf(t *testing.T, task Task) (conclusions []string) {
	t.Helper()
	for _, r := range recordsAfter(t, task, 0) {
		if c := r.Concluded(); c != nil {
			conclusions = append(conclusions, c.Conclusion)
		}
	}
	return conclusions
}

// A spike's conclusion goes on record with the move to the step where its report
// waits, which names its reader, and the lead hears that it's handed over.
func TestDriverTakesASpikesConclusion(t *testing.T) {
	for name, c := range map[string]struct {
		spike  func(t *testing.T, f testCrew) Task
		reader string
	}{
		"a goal's spike": {func(t *testing.T, f testCrew) Task { f.goalTask(t); return f.spikeAt(t, "goal: 001-g") }, "goal-lead"},
		"any other":      {func(t *testing.T, f testCrew) Task { return f.spikeAt(t) }, "user"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := c.spike(t, f)
			began := time.Now()
			from, _ := git(f.Home, "rev-parse", "HEAD")
			f.driveTurns(t, task, takingTurns(t, func() string {
				gitRepo{t, task.Worktree()}.commit("try it", "try.txt", "tried")
				return returning(worker.Concluded{Conclusion: "yes,\n by cursor "})
			}))
			if got, want := f.recordCommits(t, task, from), []string{"called ", "call_ended concluded stepped "}; !slices.Equal(got, want) {
				t.Errorf("the ledger commits added %q, want %q", got, want)
			}
			if got := conclusionsOf(t, task); !slices.Equal(got, []string{"yes, by cursor"}) {
				t.Errorf("crew recorded the conclusions %q, want the returned one in a line", got)
			}
			if _, step, err := stepIn(recordsAfter(t, task, 0)); err != nil || step != (worker.WithReader{Reader: c.reader}) {
				t.Errorf("the spike is in %#v (%v), want its report waiting on %s", step, err, c.reader)
			}
			if news := f.newsSince(began); len(news) != 1 || news[0].text != testTask+": handed over (reported)" {
				t.Errorf("the news is %v, want the hand-over once", news)
			}
		})
	}
}

// A conclusion crew couldn't commit isn't news: the spike is still in Trying.
func TestDriverTellsNoNewsOfAConclusionItCouldntRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.spikeAt(t)
	a := watched(t, agenttest.Returns(returning(worker.Concluded{Conclusion: "yes"})))
	a.during = func() { uncommittable["git refuses the commit"].breaks(t, f) }
	began := time.Now()
	if err := f.driveWith(task, a); err == nil {
		t.Error("the driver says nothing, want it to say it couldn't record the move")
	}
	if news := f.newsSince(began); len(news) > 0 {
		t.Errorf("the news is %v, want none", news)
	}
}

func TestCheckConcluded(t *testing.T) {
	onOrigin := "origin has the spike's branch, " + testBranch + ", and a spike is never pushed: ask for it to be deleted there"
	const noConclusion = "it gives no conclusion (conclusion)"
	push := func(wt gitRepo) { wt.git("push", "-q", "origin", testBranch) }
	for name, c := range map[string]struct {
		leaves     func(wt gitRepo)
		conclusion string
		whys       []string
	}{
		"a conclusion, its branch only here":      {func(gitRepo) {}, "yes", nil},
		"its branch on origin":                    {push, "yes", []string{onOrigin}},
		"no conclusion":                           {func(gitRepo) {}, " \n", []string{noConclusion}},
		"no conclusion, and its branch on origin": {push, "", []string{noConclusion, onOrigin}},
		// crew goes by origin as it last fetched it.
		"origin out of reach": {cutOff, "yes", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.spikeAt(t)
			c.leaves(gitRepo{t, task.Worktree()})
			wantRefusal(t, checkConcluded(driver{Crew: f.Crew, task: task}, nil, worker.Concluded{Conclusion: c.conclusion}), c.whys...)
		})
	}
}

// A conclusion that fails its check isn't recorded, and the call runs again.
func TestDriverRefusesASpikesReturn(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.spikeAt(t)
	f.wantRefused(t, task, worker.Trying{}, agenttest.Returns(`{"result":{"conclusion":" \n"}}`), "it gives no conclusion (conclusion)")
	if got := conclusionsOf(t, task); len(got) > 0 {
		t.Errorf("crew recorded the conclusions %q from a return it refused", got)
	}
}

// crew sets a spike's call no limit. One that started hours ago, and works on in
// the background after its turn, goes on until it returns for the last time.
func TestDriverLetsASpikesCallRunPastItsTimeBox(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.spikeAt(t)
	if err := task.AppendToSection("## Plan", "Page through the API. Time box: one hour."); err != nil {
		t.Fatal(err)
	}
	working := make(chan struct{})
	a := watched(t, agenttest.ReturnsThenAgain(returning(worker.Concluded{Conclusion: "half-way"}), returning(worker.Concluded{Conclusion: "yes"}), working))
	a.starting = onlyOneStarts(a)
	const enoughLooks = 5 // times the driver sees the call still running, and leaves it
	looks := 0
	var look func()
	look = func() {
		if looks++; looks == 1 {
			startedHoursAgo(t, task)
		}
		if looks < enoughLooks {
			a.during = look
			return
		}
		if !a.running {
			t.Error("the call ended while it worked on")
		}
		onlyStarted(t, task)
		close(working)
	}
	a.during = look

	if err := f.drive(task, a, stepPrompt); err != nil {
		t.Fatal(err)
	}
	if looks < enoughLooks {
		t.Fatalf("the driver looked at the call %d times, too few to see it work on", looks)
	}
	if !strings.Contains(a.started[0].Prompt, "Time box: one hour.") {
		t.Errorf("the call's prompt doesn't give the brief's time box:\n%s", a.started[0].Prompt)
	}
	if wait := a.started[0].BackgroundWait; wait != 0 {
		t.Errorf("the call's background work is given %s, want no limit", wait)
	}
	if got := conclusionsOf(t, task); !slices.Equal(got, []string{"yes"}) {
		t.Errorf("crew recorded the conclusions %q, want only the last return's", got)
	}
}

// startedHoursAgo has the task's newest record, its call's, say that it was made
// five hours ago.
func startedHoursAgo(t *testing.T, task Task) {
	t.Helper()
	dateAhead(t, task, -5*time.Hour, func(records []Record, r Record) bool { return r.ID == records[len(records)-1].ID })
}

// A spike that asks a question waits for its answer, as from any step, with no
// conclusion on record.
func TestDriverAsksASpikesQuestion(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.spikeAt(t)
	f.driveTurns(t, task, takingTurns(t, func() string { return asks }))
	if got := movesOf(t, task); !slices.Equal(got, []string{"Asked"}) || len(conclusionsOf(t, task)) > 0 {
		t.Errorf("the spike made the moves %q with the conclusions %q, want only Asked", got, conclusionsOf(t, task))
	}
}
