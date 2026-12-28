package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestSteppedRecordRefusals(t *testing.T) {
	checkPayloadRefusals(t, map[string]string{
		`"stepped":{"step":"","move":"Implemented"}`: "a stepped record needs its step and its move",
		`"stepped":{"step":"exhaling","move":""}`:    "a stepped record needs its step and its move",
	})
}

// crew writes no stepped record it couldn't go on from.
func TestWritingASteppedRecordRefusals(t *testing.T) {
	cases := map[string]Stepped{
		`no move is named "Raised"`:                   {Step: "observing", Move: "Raised"},
		`no step is named "waiting"`:                  {Step: "waiting", Move: "Implemented"},
		`step reviewing: json: unknown field "round"`: {Step: "reviewing", Move: "Opened", Data: json.RawMessage(`{"review":1,"round":1}`)},
		`step resolving: no step is named "waiting"`:  {Step: "resolving", Move: "Conflicted", Data: json.RawMessage(`{"then":{"step":"waiting"}}`)},
	}
	for want, s := range cases {
		task := learnTask(t, "## Log\n")
		n := newRecord("test", nil)
		n.Payload = &s
		if err := task.AddRecords(n); err == nil || err.Error() != want {
			t.Errorf("writing %+v = %v, want %s", s, err, want)
		}
		if records, err := task.Records(); err != nil || len(records) != 0 {
			t.Errorf("after refusing %+v the task has the records %v, %v; want none", s, records, err)
		}
	}
}

func TestFirstStepOfEachKind(t *testing.T) {
	for kind, want := range map[Kind]string{KindBuild: "implementing", KindFix: "implementing", KindSpike: "trying"} {
		first, err := firstStepped(kind, "aaa1111")
		if err != nil {
			t.Fatal(err)
		}
		add(t, learnTask(t, "## Log\n"), Record{Payload: first}) // which refuses a step or a move crew doesn't have
		if first.Step != want || first.Move != "dispatch" || first.Head != "aaa1111" {
			t.Errorf("a %s starts at %+v, want %s, by a dispatch, at aaa1111", kind, *first, want)
		}
	}
}

// addUnchecked adds a stepped record this crew may refuse to write, as an
// earlier or a newer crew wrote it.
func addUnchecked(t *testing.T, task Task, s Stepped) Record {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord("test", records)
	r.Payload, r.After = &s, latest(records)
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	addLine(t, task, string(line))
	return r
}

// addLine puts a line in the task's records file as it is, such as one a newer
// crew wrote.
func addLine(t *testing.T, task Task, line string) {
	t.Helper()
	f, err := os.OpenFile(task.RecordsPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

// A stepped record is read whole, whatever this crew lacks of what it names, and
// the task still takes other records.
func TestSteppedRecordsNamingWhatCrewLacksAreRead(t *testing.T) {
	for lacks, s := range map[string]Stepped{
		"the step":            {Step: "waiting", Move: "Implemented"},
		"the move":            {Step: "observing", Move: "Raised"},
		"a field of its data": {Step: "reviewing", Move: "Opened", Data: json.RawMessage(`{"round":1}`)},
	} {
		task := learnTask(t, "## Log\n")
		addUnchecked(t, task, s)
		if records, err := task.Records(); err != nil || len(records) != 1 || !reflect.DeepEqual(records[0].Stepped(), &s) {
			t.Errorf("without %s, the records read as %v, %v; want %+v", lacks, records, err, s)
		}
		if _, err := task.ask("test", Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "What now?"}); err != nil {
			t.Errorf("without %s, the task takes no question: %v", lacks, err)
		}
	}
}

// stuckTask is a task in a ledger, at a step crew can't load, and why it's stuck.
func stuckTask(t *testing.T) (c *Crew, task Task, why string) {
	t.Helper()
	c, task = nowLedger(t)
	addUnchecked(t, task, Stepped{Step: "waiting", Move: "Implemented"})
	return c, task, `crew can't load the step it's in: no step is named "waiting"`
}

// Only the step the task is in now can hold it up, and only until it's finished.
func TestATaskIsStuckOnlyAtAStepCrewLacks(t *testing.T) {
	_, task, why := stuckTask(t)
	if _, err := task.readStatus(); err == nil || err.Error() != why {
		t.Errorf("at a step crew lacks, the task is stuck because %v, want %s", err, why)
	}
	end(t, task, Abandoned)
	if _, err := task.readStatus(); err != nil {
		t.Errorf("once finished, the task is still stuck because %v", err)
	}

	_, task, _ = stuckTask(t)
	add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	if _, err := task.readStatus(); err != nil {
		t.Errorf("at a step crew has, the task is still stuck because %v", err)
	}
}

// It's the step the task entered last that counts, though an earlier one's
// record is timed later.
func TestTheLastStepOnRecordSaysWhetherATaskIsStuck(t *testing.T) {
	_, task, why := stuckTask(t)
	dateAhead(t, task, time.Hour, currentStep)
	add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	if _, err := task.readStatus(); err != nil {
		t.Errorf("past a step crew lacks, the task is still stuck because %v", err)
	}

	dateAhead(t, task, 2*time.Hour, currentStep)
	addUnchecked(t, task, Stepped{Step: "waiting", Move: "Implemented"})
	if _, err := task.readStatus(); err == nil || err.Error() != why {
		t.Errorf("back at a step crew lacks, the task is stuck because %v, want %s", err, why)
	}
}

func TestShowSaysWhyATaskIsStuck(t *testing.T) {
	_, task, why := stuckTask(t)
	text, err := taskWithRecords(task.Path)
	if want := "## Step\n001-task goes no further: " + why + "\n"; err != nil || !strings.Contains(text, want) {
		t.Errorf("crew show gives %v and\n%s\nwant %q in it", err, text, want)
	}
}

func TestStatusSaysWhyATaskIsStuck(t *testing.T) {
	c, _, why := stuckTask(t)
	if row := rowText(t, reportOn(c), "001-task"); !strings.Contains(row, why) {
		t.Errorf("001's row = %q, want %q in it", row, why)
	}
}

func TestStepWords(t *testing.T) {
	for want, step := range map[string]worker.Step{
		"addressing observer": worker.AddressingObserver{},
		"opening the PR":      worker.OpeningPR{},
		"reviewing, review 2": worker.Reviewing{Review: 2},
		"addressing review 2": worker.AddressingReview{Review: 2},
		"stopped by you":      worker.Stopped{Then: worker.Implementing{}},
	} {
		if got := stepWords(step); got != want {
			t.Errorf("the words for %s are %q, want %q", step.Name(), got, want)
		}
	}
}

// Records that don't read hide both the task's step and its questions. The row
// gives the reason once, not for each.
func TestStatusSaysOnceThatADrivenTasksRecordsDontRead(t *testing.T) {
	c, task := nowLedger(t)
	add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	addLine(t, task, `{"id": 7}`)
	if row := rowText(t, reportOn(c), "001-task"); strings.Count(row, "not a record crew can read") != 1 {
		t.Errorf("001's row = %q, want it to say once that its records don't read", row)
	}
}

// A stepped record gives back the step it was written for, with the step that
// one goes back to.
func TestASteppedRecordLoadsTheStepItWasWrittenFor(t *testing.T) {
	want := worker.Blocked{Question: "q1", Then: worker.Resolving{Then: worker.Reviewing{Review: 2}}}
	data, err := worker.Data(want)
	if err != nil {
		t.Fatal(err)
	}
	task := learnTask(t, "## Log\n")
	add(t, task, Record{Payload: &Stepped{Step: want.Name(), Move: "Asked", Data: data}})

	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := records[0].Stepped().Load(); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the record loads as %#v, %v; want %#v", got, err, want)
	}
}

// origin held a commit once any record says it was at that commit or a later one.
func TestOriginHeldWhatItsBranchWasAtOnRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	repo := gitRepo{t, f.repo}
	first := repo.commit("first", "first.txt", "a")
	second := repo.commit("second", "second.txt", "b")
	third := repo.commit("third", "third.txt", "c")
	records := []Record{
		{Payload: &StatusChanged{To: Working}},
		{Payload: &Stepped{OriginHead: second}},
		{Payload: &Stepped{Head: third}}, // origin had no such branch then
	}
	for commit, want := range map[string]bool{first: true, second: true, third: false} {
		if got := originHeld(f.repo, records, commit); got != want {
			t.Errorf("originHeld for %q = %v, want %v", repo.git("log", "-1", "--format=%s", commit), got, want)
		}
	}
}
