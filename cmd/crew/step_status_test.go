package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Each step's status before the task is first handed over, and after, as in the
// plan's table (plans/worker-state-machine.md, "Statuses").
var statusOfEachStep = map[string][2]Status{
	"implementing":        {Working, AddressingFeedback},
	"exhaling":            {Working, AddressingFeedback},
	"checking-size":       {Working, AddressingFeedback},
	"proposing-split":     {Working, AddressingFeedback},
	"observing":           {Working, AddressingFeedback},
	"addressing-observer": {Working, AddressingFeedback},
	"security-reviewing":  {Working, AddressingFeedback},
	"addressing-security": {Working, AddressingFeedback},
	"gathering-evidence":  {Working, AddressingFeedback},
	"fixing-evidence":     {Working, AddressingFeedback},
	"opening-pr":          {Working, AddressingFeedback},
	"reviewing":           {Working, AddressingFeedback},
	"addressing-review":   {Working, AddressingFeedback},
	"handing-over":        {Working, AddressingFeedback},
	"merging-base":        {Working, AddressingFeedback},
	"fixing-ci":           {Working, AddressingFeedback},
	"answering":           {Working, AddressingFeedback},
	"restacking":          {Working, AddressingFeedback},
	"resolving-restack":   {Working, AddressingFeedback},
	"judging-resolution":  {Working, AddressingFeedback},
	"retargeting":         {Working, AddressingFeedback},
	"resolving":           {Working, AddressingFeedback},
	"trying":              {Working, AddressingFeedback},
	"size-question":       {NeedsInput, NeedsInput},
	"blocked":             {NeedsInput, NeedsInput},
	"base-question":       {NeedsInput, NeedsInput},
	"split-chosen":        {NeedsInput, NeedsInput},
	"stopped":             {NeedsInput, NeedsInput},
	"with-user":           {PROpen, PROpen},
	"with-reader":         {Reported, Reported},
	"delivered":           {Merged, Merged},
	"abandoned":           {Abandoned, Abandoned},
}

func TestEachStepHasTheStatusOfThePlansTable(t *testing.T) {
	for _, step := range worker.EveryStep {
		want, ok := statusOfEachStep[step.Name()]
		if !ok {
			t.Errorf("the table has no status for the step %s", step.Name())
		}
		for i, handedOver := range []bool{false, true} {
			if got, err := statusAt(step, "", handedOver); err != nil || got != want[i] {
				t.Errorf("at %s, handed over %t, a task is %s (%v), want %s", step.Name(), handedOver, got, err, want[i])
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
