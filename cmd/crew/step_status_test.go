package main

import (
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
		gathering-evidence fixing-evidence opening-pr shortening-evidence reviewing addressing-review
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
	observing := contents(t, Doc{Path: task.RecordsPath()})
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	wants(PROpen)
	if err := replaceFile(task.RecordsPath(), []byte(observing)); err != nil {
		t.Fatal(err)
	}
	wants(Working)
}

// Reading the records can fail once, with the file as it was before and will be after.
func TestAStatusItCouldntReadIsReadAgain(t *testing.T) {
	task := learnTask(t, sampleTask)
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	readable := makeUnreadable(t, task.RecordsPath())
	if got := task.Status(); got != Unknown {
		t.Fatalf("with its records unreadable, the task reads as %s, want %s", got, Unknown)
	}
	readable()
	if got := task.Status(); got != PROpen {
		t.Errorf("once its records can be read, the task reads as %s, want %s", got, PROpen)
	}
}

// A merge or an abandon gives the task its status at once, and leaves its step and the
// call its driver still runs, until the driver ends both.
func TestATaskThatEndsKeepsItsStepAndOpenCall(t *testing.T) {
	step := worker.Answering{}
	entry, call := movedAt(t, "09:10", "Comments", step), timed(t, "09:20", "crew drive", &Called{})
	for _, ended := range []Status{Merged, Abandoned} {
		s := statusFromRecords([]Record{entry, call, timed(t, "09:30", "crew sync", &StatusChanged{To: ended})})
		if s.status != ended || s.step != step || !s.entered.Equal(entry.At) || s.openCall == nil || s.openCall.ID != call.ID {
			t.Errorf("once %s, the task is %+v, want it in %s since 09:10 with its call open", ended, s, step.Name())
		}
	}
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

// timed is a record made at a clock time, "10:05", which is also its ID.
func timed(t *testing.T, clock, by string, what Payload) Record {
	t.Helper()
	return Record{ID: clock, At: localTime(t, "2026-12-02 "+clock), By: by, Payload: what}
}

// movedAt records at a clock time that move took the task to step.
func movedAt(t *testing.T, clock, move string, step worker.Step) Record {
	t.Helper()
	data, err := worker.Data(step)
	if err != nil {
		t.Fatal(err)
	}
	return timed(t, clock, "crew drive", &Stepped{Step: step.Name(), Move: move, Data: data})
}

// The status history has each change of status once, when it was recorded and by
// whom: the task's own status records until a driver runs it, then its steps, and
// its merge or abandon. It ends with the status the task has.
func TestADrivenTasksStatusHistory(t *testing.T) {
	set := func(clock, by string, to Status) Record { return timed(t, clock, by, &StatusChanged{To: to}) }
	moved := func(clock, move string, step worker.Step) Record { return movedAt(t, clock, move, step) }
	for _, c := range []struct {
		name    string
		records []Record
		want    []string
	}{
		{"a build, whose moves between two steps of one status change nothing, nor does the driver's last after its merge", []Record{
			set("09:00", "crew ready", Ready),
			moved("09:10", "dispatch", worker.Implementing{}),
			moved("09:20", "Asked", worker.Asked(worker.Implementing{}, "q")),
			moved("09:30", moveAnswered, worker.Implementing{}),
			moved("09:40", "Implemented", worker.Exhaling{}),
			moved("10:00", "HandedOver", worker.WithUser{}),
			moved("10:30", "Comments", worker.Answering{}),
			moved("10:40", "Answered", worker.HandingOver{}),
			moved("10:50", "HandedOver", worker.WithUser{}),
			set("11:20", "crew sync", Merged),
			moved("11:35", "Merged", worker.Delivered{}),
		}, []string{
			"09:00 ready by crew ready", "09:10 working by crew drive", "09:20 needs-input by crew drive", "09:30 working by crew drive",
			"10:00 pr-open by crew drive", "10:30 addressing-feedback by crew drive", "10:50 pr-open by crew drive", "11:20 merged by crew sync",
		}},
		{"a spike", []Record{
			moved("09:10", "dispatch", worker.Trying{}),
			moved("09:50", "Concluded", worker.WithReader{Reader: "user"}),
			moved("11:00", moveDismissed, worker.Delivered{}),
		}, []string{"09:10 working by crew drive", "09:50 reported by crew drive", "11:00 done by crew drive"}},
		{"a task handed over before a driver took it on", []Record{
			set("09:30", "crew hand-over", PROpen),
			set("09:00", "crew dispatch", Working), // merged in from another clone
			moved("10:00", "dispatch", worker.WithUser{}),
			moved("10:20", "CIRed", worker.FixingCI{}),
		}, []string{"09:00 working by crew dispatch", "09:30 pr-open by crew hand-over", "10:20 addressing-feedback by crew drive"}},
		{"a task that came from a machine with a fast clock", []Record{
			set("12:00", "crew hand-over", PROpen),
			moved("11:58", "dispatch", worker.WithUser{}),
			moved("10:10", "Comments", worker.Answering{}),
			moved("10:20", "HandedOver", worker.WithUser{}),
		}, []string{"12:00 pr-open by crew hand-over", "10:10 addressing-feedback by crew drive", "10:20 pr-open by crew drive"}},
		{"an abandon taken back", []Record{
			moved("09:10", "dispatch", worker.Implementing{}),
			set("09:20", "crew set", Abandoned),
			set("09:30", "crew set", Ready),
		}, []string{"09:10 working by crew drive", "09:20 abandoned by crew set", "09:30 working by crew set"}},
		{"a step this crew doesn't have", []Record{
			moved("09:10", "dispatch", worker.Implementing{}),
			timed(t, "09:20", "crew drive", &Stepped{Step: "since-dropped", Move: "Implemented"}),
			moved("09:30", "Found", worker.HandingOver{}),
		}, []string{"09:10 working by crew drive", "09:20 unknown by crew drive", "09:30 working by crew drive"}},
	} {
		records := setAfter(nil, c.records)
		history := statusHistory(records)
		var got []string
		for _, r := range history {
			got = append(got, r.At.Format("15:04 ")+string(r.StatusChanged().To)+" by "+r.By)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: the history is\n%q, want\n%q", c.name, got, c.want)
		}
		if last, now := history[len(history)-1].StatusChanged().To, statusFromRecords(records).status; last != now {
			t.Errorf("%s: the history ends with %s, and the task is %s", c.name, last, now)
		}
	}
}

// Drivers take a task from its first step through a question and its answer, a
// hand-over, a round, a second hand-over and its merge. At each point it has its
// step's status, and nobody has set one. The reading of answering
// is the test's, which replies to nothing, and so is the move into the round.
func TestADrivenTaskHasItsStepsStatusFromItsFirstStepToItsMerge(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	f.recordAll(t, task, sha) // its user check, and the body of its PR
	f.set(t, task, "risk", "medium", "pr_mode", "ready", "pre_pr_review", "no")
	nothingLeftRunning(t)
	wt := gitRepo{t, f.worktree()}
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
		return returning(worker.Implemented{Head: worker.Commit(wt.git("rev-parse", "HEAD")), NoPin: "all new", Purpose: "It pages."})
	}, during("in its first run", Working, asks))
	reads("at its question", NeedsInput)

	answerOpen(t, task, "Drop it.")
	drive(during("once it's answered", Working, gathers(checked(sha))()), during("before its hand-over", Working, prText))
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
	if set := statusRecords(recordsAfter(t, task, 0)); len(set) != 1 || set[0].StatusChanged().To != Merged {
		t.Errorf("the statuses on record are %+v, want crew sync's merged alone", set)
	}
}
