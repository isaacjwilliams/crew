package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// The plan's table (plans/worker-state-machine.md, "Statuses"): the steps with
// each status, before the task is first handed over and after.
var stepsWithStatus = []struct {
	before, after Status
	steps         string
}{
	{Working, AddressingFeedback, `implementing exhaling checking-size proposing-split
		observing addressing-observer security-reviewing addressing-security
		gathering-evidence fixing-evidence opening-pr reviewing addressing-review
		handing-over merging-base fixing-ci answering restacking resolving-restack
		judging-resolution retargeting resolving trying`},
	{NeedsInput, NeedsInput, "size-question blocked base-question split-chosen stopped"},
	{PROpen, PROpen, "with-user"},
	{Reported, Reported, "with-reader"},
	{Merged, Merged, "delivered"},
	{Abandoned, Abandoned, "abandoned"},
}

func TestEachStepHasTheStatusOfThePlansTable(t *testing.T) {
	want := map[string][2]Status{}
	for _, row := range stepsWithStatus {
		for _, name := range strings.Fields(row.steps) {
			want[name] = [2]Status{row.before, row.after}
		}
	}
	for _, step := range worker.EveryStep {
		statuses, ok := want[step.Name()]
		if !ok {
			t.Errorf("the table has no status for the step %s", step.Name())
		}
		for i, handedOver := range []bool{false, true} {
			if got, err := statusAt(step, "", handedOver); err != nil || got != statuses[i] {
				t.Errorf("at %s, handed over %t, a task is %s (%v), want %s", step.Name(), handedOver, got, err, statuses[i])
			}
		}
	}
	if got, err := statusAt(worker.Delivered{}, moveDismissed, false); err != nil || got != Done {
		t.Errorf("once its report is dismissed, a spike is %s (%v), want done", got, err)
	}
}

// A task whose status crew can't tell reads as unknown wherever crew shows it,
// with why, and the tick leaves it alone. The status its file was left with
// shows nowhere.
func TestATaskWhoseStatusCrewCantTellShowsWhy(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(t *testing.T, task Task)
		why   string
	}{
		"at a step crew lacks": {
			func(t *testing.T, task Task) { addUnchecked(t, task, Stepped{Step: "waiting", Move: "Implemented"}) },
			`crew can't load the step it's in: no step is named "waiting"`,
		},
		"with records crew can't read": {
			func(t *testing.T, task Task) { addLine(t, task, `{"id": 7}`) },
			"not a record crew can read",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.WithUser{}, "status: ready")
			c.spoil(t, task)

			if out, err := runCrew(t, f.Crew, "get", testTask, "status"); err == nil || !strings.Contains(err.Error(), c.why) || out != "" {
				t.Errorf("crew get prints %q and fails with %v, want no status, and why: %s", out, err, c.why)
			}
			if out := crewPrints(t, f.Crew, "list", "--project", "p"); !strings.Contains(out, " unknown") || !strings.Contains(out, c.why) {
				t.Errorf("crew list prints\n%s\nwant the task as unknown, and why: %s", out, c.why)
			}
			if out := crewPrints(t, f.Crew, "show", testTask); !strings.Contains(out, "\nstatus: unknown\n") || !strings.Contains(out, c.why) {
				t.Errorf("crew show prints\n%s\nwant status: unknown, and why: %s", out, c.why)
			}
			if row := rowText(t, readReport(f.Crew, "p"), testTask); !strings.Contains(row, "unknown") || strings.Count(row, c.why) != 1 {
				t.Errorf("crew status's row is\n%s\nwant unknown, and why once: %s", row, c.why)
			}
			before := ledgerFiles(t, task)
			said := watchTerminal(t)
			f.tick(t)
			if out := said(); !strings.Contains(out, testTask+": crew tick does nothing for it, since crew can't tell its status: ") || !strings.Contains(out, c.why) {
				t.Errorf("crew tick says\n%s\nwant that it leaves %s, and why: %s", out, testTask, c.why)
			}
			if after := ledgerFiles(t, task); after != before {
				t.Errorf("crew tick changed the task to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// A task keeps its place in its goal, and what depends on it waits, while crew
// can't tell its status.
func TestAnUnknownStatusIsInFlight(t *testing.T) {
	if !Unknown.InFlight() || Unknown.Finished() || Unknown.Delivered() {
		t.Error("unknown isn't in flight, or is finished")
	}
}

// A status read once is read again when the records change, whether they grew or
// another file took their place.
func TestAStatusFollowsTheRecords(t *testing.T) {
	task := learnTask(t, sampleTask)
	wants := func(want Status) {
		t.Helper()
		if got := task.Status(); got != want {
			t.Errorf("the task reads as %s, want %s", got, want)
		}
	}
	add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	wants(Working)
	observing := contents(t, Doc{task.RecordsPath()})
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	wants(PROpen)
	replacement := filepath.Join(t.TempDir(), "records")
	if err := os.WriteFile(replacement, []byte(observing), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, task.RecordsPath()); err != nil {
		t.Fatal(err)
	}
	wants(Working)
}

// HandedOver looks for the first move into WithUser, or for the pr-open that crew
// hand-over records for a task that isn't on the machine.
func TestHandedOverFromTheFirstMoveIntoWithUser(t *testing.T) {
	step := func(name string) Record { return Record{Payload: &Stepped{Step: name, Move: "Under"}} }
	opened := Record{Payload: &StatusChanged{To: PROpen}}
	for name, c := range map[string]struct {
		records []Record
		want    bool
	}{
		"never":                           {[]Record{step("observing")}, false},
		"with the user":                   {[]Record{step("observing"), step("with-user")}, true},
		"in a round since":                {[]Record{step("with-user"), step("fixing-ci")}, true},
		"before it was on the machine":    {[]Record{opened, step("fixing-ci")}, true},
		"and it was never on the machine": {[]Record{opened}, true},
	} {
		t.Run(name, func(t *testing.T) {
			task := learnTask(t, sampleTask)
			for _, r := range c.records {
				add(t, task, r)
			}
			if got, err := task.HandedOver(); err != nil || got != c.want {
				t.Errorf("HandedOver() = %t, %v, want %t", got, err, c.want)
			}
		})
	}
}

// showsStatus checks that the task has the status want wherever crew shows it, and
// that crew status says waiting of what waits on the user.
func showsStatus(t *testing.T, c *Crew, task Task, at string, want Status, waiting string) {
	t.Helper()
	if got := crewPrints(t, c, "get", task.ID(), "status"); got != string(want) {
		t.Errorf("%s: crew get prints %q, want %s", at, got, want)
	}
	if out := crewPrints(t, c, "list", "--project", "p", "--status", string(want)); !strings.Contains(out, task.ID()) {
		t.Errorf("%s: crew list --status %s leaves the task out:\n%s", at, want, out)
	}
	if out := crewPrints(t, c, "show", task.ID()); !strings.Contains(out, "\nstatus: "+string(want)+"\n") {
		t.Errorf("%s: crew show prints\n%s\nwant status: %s", at, out, want)
	}
	report := readReport(c, "p")
	if got := report.Projects[0].Waiting.String(); got != waiting {
		t.Errorf("%s: crew status says %q waits on the user, want %q", at, got, waiting)
	}
	if want.Finished() {
		return // crew status has no row for it
	}
	if row := rowText(t, report, task.ID()); !strings.Contains(row, string(want)) {
		t.Errorf("%s: crew status's row is\n%s\nwant %s", at, row, want)
	}
}

// Drivers take a task from its first step through a question and its answer, a
// hand-over, a round, a second hand-over and its merge. At each point it has its
// step's status, and nobody has set one. The readings of opening-pr and
// answering, still to come, are the test's, and so is the move into the round.
func TestADrivenTaskHasItsStepsStatusFromItsFirstStepToItsMerge(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	f.recordAll(t, task, sha) // its user check, and the body of its PR
	f.set(t, task, "risk", "medium", "pr_mode", "ready", "pre_pr_review", "no")
	nothingLeftRunning(t)
	wt := gitRepo{t, f.worktree()}
	swapReading(t, func(s worker.OpeningPR) reading {
		return func(b json.RawMessage) (returned, error) {
			got, err := readAs(func(r worker.PRText) stepMove { return stepMove{"NoReview", s.NoReview(r)} })(b)
			got.work = func(d driver) error {
				f.fakes.gh.PRs = []fakePR{prOpen()}
				f.set(t, task, "pr", testPR)
				return nil
			}
			return got, err
		}
	})
	swapReading(t, func(s worker.Answering) reading {
		return readAs(func(r worker.Answered) stepMove { return stepMove{"Answered", s.Answered(r)} })
	})
	drive := func(turns ...func() string) {
		t.Helper()
		if err := f.driveWith(task, takingTurns(t, turns...)); err != nil {
			t.Fatal(err)
		}
	}
	during := func(at string, want Status, returns string) func() string {
		return func() string {
			showsStatus(t, f.another(), task, at, want, "")
			return returns
		}
	}

	f.enter(t, task, worker.Implementing{})
	showsStatus(t, f.Crew, task, "at its first step", Working, "")
	drive(func() string {
		return returning(worker.Implemented{Head: worker.Commit(wt.git("rev-parse", "HEAD")), NoPin: "all new"})
	}, during("in its first run", Working, asks))
	showsStatus(t, f.Crew, task, "at its question", NeedsInput, "1 task(s) with open questions")

	answerOpen(t, task, "Drop it.")
	drive(during("once it's answered", Working, foundNone), during("in its first run", Working, foundNone),
		gathers(checked(sha)), during("before its hand-over", Working, prText))
	showsStatus(t, f.Crew, task, "handed over", PROpen, "1 PR(s) awaiting review")

	f.enter(t, task, worker.Answering{})
	drive(during("in a round", AddressingFeedback, returning(worker.Answered{Replies: []worker.Reply{}})))
	showsStatus(t, f.Crew, task, "handed over again", PROpen, "1 PR(s) awaiting review")

	f.fakes.gh.PRs[0].State = "MERGED"
	f.sync(t)
	showsStatus(t, f.Crew, task, "merged", Merged, "")
	drive()
	showsStatus(t, f.Crew, task, "after its driver's last move", Merged, "")
	if at := lastStep(t, task); at != "delivered" {
		t.Errorf("the task ends at %s, want delivered", at)
	}
	if set := statusHistory(recordsAfter(t, task, 0)); len(set) != 1 || set[0].StatusChanged().To != Merged {
		t.Errorf("the statuses on record are %+v, want crew sync's merged alone", set)
	}
}
