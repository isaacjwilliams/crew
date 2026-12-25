package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

type statusRow struct {
	before, after Status
	steps         string
}

// The plan's table (plans/worker-state-machine.md, "Statuses"): the steps with
// each status, before the task is first handed over and after.
var stepsWithStatus = []statusRow{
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
	for _, step := range worker.EveryStep {
		i := slices.IndexFunc(stepsWithStatus, func(r statusRow) bool { return slices.Contains(strings.Fields(r.steps), step.Name()) })
		if i < 0 {
			t.Errorf("the table has no status for the step %s", step.Name())
			continue
		}
		for handedOver, want := range map[bool]Status{false: stepsWithStatus[i].before, true: stepsWithStatus[i].after} {
			if got, err := statusAt(step, "", handedOver); err != nil || got != want {
				t.Errorf("at %s, handed over %t, a task is %s (%v), want %s", step.Name(), handedOver, got, err, want)
			}
		}
	}
	if got, err := statusAt(worker.Delivered{}, moveDismissed, false); err != nil || got != Done {
		t.Errorf("once its report is dismissed, a spike is %s (%v), want done", got, err)
	}
}

// The status its file was left with never stands in for one crew can't tell.
func TestADrivenTaskWhoseRecordsDontReadIsUnknown(t *testing.T) {
	task := learnTask(t, sampleTask)
	add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	addLine(t, task, `{"id": 7}`)
	if got, err := task.readStatus(); got != Unknown || err == nil || !strings.Contains(err.Error(), "not a record crew can read") {
		t.Errorf("the task is %s because %v, want unknown, since its records don't read", got, err)
	}
}

// Every command that shows a status shows the one a driven task's step gives it,
// or unknown with why, and never the one in its file.
func TestEachCommandShowsADrivenTasksStatus(t *testing.T) {
	const why = `crew can't load the step it's in: no step is named "waiting"`
	f := newTestCrew(t, "git")
	f.taskAt(t, worker.WithUser{}, "status: ready")
	unknown := reportTask(t, f.Crew, "p", "002-unknown", false, "project: p", "status: ready")
	addUnchecked(t, unknown, Stepped{Step: "waiting", Move: "Implemented"})

	if got := crewPrints(t, f.Crew, "get", testTask, "status"); got != "pr-open" {
		t.Errorf("crew get prints %q, want pr-open", got)
	}
	if out, err := runCrew(t, f.Crew, "get", "002-unknown", "status"); err == nil || !strings.Contains(err.Error(), why) || out != "" {
		t.Errorf("crew get prints %q and fails with %v, want no status, and why: %s", out, err, why)
	}
	if out := crewPrints(t, f.Crew, "list", "--project", "p", "--status", "pr-open"); !strings.Contains(out, testTask) {
		t.Errorf("crew list --status pr-open leaves out %s:\n%s", testTask, out)
	}
	if out := crewPrints(t, f.Crew, "list", "--project", "p", "--status", "unknown"); !strings.Contains(out, " unknown") || !strings.Contains(out, why) {
		t.Errorf("crew list --status unknown prints\n%s\nwant 002-unknown, and why: %s", out, why)
	}
	report := readReport(f.Crew, "p")
	for id, want := range map[string]string{testTask: "pr-open", "002-unknown": "unknown"} {
		if out := crewPrints(t, f.Crew, "show", id); !strings.Contains(out, "\nstatus: "+want+"\n") {
			t.Errorf("crew show prints\n%s\nwant status: %s", out, want)
		}
		if row := rowText(t, report, id); !strings.Contains(row, want) {
			t.Errorf("crew status's row is\n%s\nwant %s", row, want)
		}
	}
	if row := rowText(t, report, "002-unknown"); strings.Count(row, why) != 1 {
		t.Errorf("crew status's row is\n%s\nwant why once: %s", row, why)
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
	if err := replaceFile(task.RecordsPath(), []byte(observing)); err != nil {
		t.Fatal(err)
	}
	wants(Working)
}

// A task is handed over from its first move into WithUser, or from the pr-open that crew
// hand-over records for a task that isn't driven.
func TestHandedOverFromTheFirstMoveIntoWithUser(t *testing.T) {
	step := func(name string) Record { return Record{Payload: &Stepped{Step: name, Move: "Under"}} }
	opened := Record{At: time.Now(), Payload: &StatusChanged{To: PROpen}}
	for name, c := range map[string]struct {
		records []Record
		want    bool
	}{
		"never":                {[]Record{step("observing")}, false},
		"with the user":        {[]Record{step("observing"), step("with-user")}, true},
		"in a round since":     {[]Record{step("with-user"), step("fixing-ci")}, true},
		"before it was driven": {[]Record{opened, step("fixing-ci")}, true},
	} {
		if got := handedOverIn(c.records); got != c.want {
			t.Errorf("%s: handed over is %t, want %t", name, got, c.want)
		}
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
	reads := func(at string, want Status) {
		t.Helper()
		if got := task.Status(); got != want {
			t.Errorf("%s, the task reads as %s, want %s", at, got, want)
		}
	}
	during := func(at string, want Status, returns string) func() string {
		return func() string {
			reads(at, want)
			return returns
		}
	}

	f.enter(t, task, worker.Implementing{})
	reads("at its first step", Working)
	drive(func() string {
		return returning(worker.Implemented{Head: worker.Commit(wt.git("rev-parse", "HEAD")), NoPin: "all new"})
	}, during("in its first run", Working, asks))
	reads("at its question", NeedsInput)

	answerOpen(t, task, "Drop it.")
	drive(during("once it's answered", Working, foundNone), during("in its first run", Working, foundNone),
		gathers(checked(sha)), during("before its hand-over", Working, prText))
	reads("handed over", PROpen)

	f.enter(t, task, worker.Answering{})
	drive(during("in a round", AddressingFeedback, returning(worker.Answered{Replies: []worker.Reply{}})))
	reads("handed over again", PROpen)

	f.fakes.gh.PRs[0].State = "MERGED"
	f.sync(t)
	reads("merged", Merged)
	drive()
	reads("after its driver's last move", Merged)
	if at := lastStep(t, task); at != "delivered" {
		t.Errorf("the task ends at %s, want delivered", at)
	}
	if set := statusHistory(recordsAfter(t, task, 0)); len(set) != 1 || set[0].StatusChanged().To != Merged {
		t.Errorf("the statuses on record are %+v, want crew sync's merged alone", set)
	}
}
