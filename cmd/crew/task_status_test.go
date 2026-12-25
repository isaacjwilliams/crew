package main

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDoneIsFinishedAndDelivered(t *testing.T) {
	for _, s := range append(slices.Clone(taskStatuses), Unknown) {
		delivered := s == Merged || s == Done
		if s.Delivered() != delivered {
			t.Errorf("%s.Delivered() = %v", s, !delivered)
		}
		if s.Finished() != (delivered || s == Abandoned) {
			t.Errorf("%s.Finished() = %v", s, s.Finished())
		}
		if s.Finished() && s.InFlight() {
			t.Errorf("%s is both finished and in flight", s)
		}
	}
	if !Unknown.InFlight() {
		t.Error("a task whose status crew can't tell isn't in flight, so it would lose its slot")
	}
}

// Every status is one of three: before dispatch, in flight or work ended. A
// reported spike's work has ended, though the spike isn't finished.
func TestEachStatusIsBeforeDispatchInFlightOrWorkEnded(t *testing.T) {
	before := []Status{Draft, Ready}
	ended := []Status{Reported, Merged, Done, Abandoned}
	for _, s := range append(slices.Clone(taskStatuses), Unknown) {
		if want := slices.Contains(before, s); s.BeforeDispatch() != want {
			t.Errorf("%s.BeforeDispatch() = %v", s, !want)
		}
		if want := slices.Contains(ended, s); s.WorkEnded() != want {
			t.Errorf("%s.WorkEnded() = %v", s, !want)
		}
		if want := !slices.Contains(before, s) && !slices.Contains(ended, s); s.InFlight() != want {
			t.Errorf("%s.InFlight() = %v", s, !want)
		}
	}
}

func TestSetStatusRecordsAndLogsTheChange(t *testing.T) {
	task := learnTask(t, sampleTask)
	before := time.Now().Truncate(time.Second)
	if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	if err := task.SetStatus(Merged, "crew sync"); err != nil {
		t.Fatal(err)
	}
	if task.Status() != Merged {
		t.Errorf("Status = %s after SetStatus(merged)", task.Status())
	}
	if !regexp.MustCompile(` — status → pr-open\n.* — status → merged\n$`).MatchString(contents(t, task.Doc)) {
		t.Errorf("SetStatus didn't log the changes:\n%s", contents(t, task.Doc))
	}
	history, err := task.StatusHistory()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range history {
		got = append(got, string(r.StatusChanged().To)+" by "+r.By)
		if r.At.Before(before) || r.At.After(time.Now()) {
			t.Errorf("%s was recorded at %v, want the time of the change", r.StatusChanged().To, r.At)
		}
	}
	if want := []string{"pr-open by crew hand-over", "merged by crew sync"}; !slices.Equal(got, want) {
		t.Errorf("StatusHistory = %q, want %q", got, want)
	}
}

func TestSetStatusToTheSameStatusChangesNothing(t *testing.T) {
	task := learnTask(t, sampleTask)
	if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	before, records := contents(t, task.Doc), contents(t, Doc{task.RecordsPath()})
	if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("SetStatus(pr-open) on a pr-open task changed the file:\n%s", after)
	}
	if after := contents(t, Doc{task.RecordsPath()}); after != records {
		t.Errorf("SetStatus(pr-open) on a pr-open task changed its records:\n%s", after)
	}
}

// Before crew migrate, a task's status stays as it is, so the change it
// refused can be made once the ledger is migrated, and recorded then.
func TestSetStatusChangesNothingItCantRecord(t *testing.T) {
	task := learnTask(t, strings.Replace(sampleTask, "status: draft\n", "status: ready\ngo_ahead: 002-b pr-open\n", 1))
	if err := os.WriteFile(ledgerFormatPath(task.projectDir()), []byte(fmt.Sprintln(ledgerFormat-1)), 0o644); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)
	if err := task.SetStatus(Working, "crew dispatch"); !errors.Is(err, errNotMigrated) {
		t.Errorf("SetStatus before crew migrate = %v, want it to say to run crew migrate", err)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("SetStatus changed the file:\n%s", after)
	}
	if _, err := os.Stat(task.RecordsPath()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("SetStatus wrote records: %v", err)
	}
}

// No command writes a finished task's review rounds, so a round a stopped run
// recorded but didn't write is written as the task finishes.
func TestSetStatusWritesAStoppedRoundAsTheTaskFinishes(t *testing.T) {
	task := learnTask(t, strings.Replace(sampleTask, "status: draft\n", "status: pr-open\n", 1))
	recordRound(t, task, 1)
	if err := task.SetStatus(Abandoned, "crew set"); err != nil {
		t.Fatal(err)
	}
	if got := task.Get("review_rounds"); got != "1" {
		t.Errorf("review_rounds = %q once the task is abandoned, want 1", got)
	}
	if !strings.Contains(contents(t, task.Doc), "### Round 1 ") {
		t.Errorf("the stopped round isn't written:\n%s", contents(t, task.Doc))
	}
}

// A task whose stopped rounds can't be written stays in flight, so crew tick
// still runs crew feedback for it, which says why.
func TestSetStatusKeepsATaskWhoseRoundsCantBeWritten(t *testing.T) {
	task := learnTask(t, strings.Replace(sampleTask, "status: draft\n", "status: pr-open\n", 1))
	recordRound(t, task, 2)
	err := task.SetStatus(Merged, "crew sync")
	if want := "001-a has review round 2 recorded, but no round 1"; err == nil || err.Error() != want {
		t.Errorf("SetStatus(merged) = %v, want %q", err, want)
	}
	if task.Status() != PROpen {
		t.Errorf("Status = %s, want it still pr-open", task.Status())
	}
}

// recordRound records review round number on task, as a run that stopped
// before writing it leaves it.
func recordRound(t *testing.T, task Task, number int) {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	r := newRecord("crew review", records)
	r.Payload = &Round{Number: number, PR: "7", ReviewRequests: []string{"crew review"}}
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
}

// Two clones' records, merged, may put a later change first.
func TestStatusHistoryGoesByWhenEachChangeWasMade(t *testing.T) {
	task := learnTask(t, sampleTask)
	at := time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC)
	lines := ""
	for i, s := range []Status{Merged, Working, PROpen} {
		minutes := []int{30, 0, 20}[i]
		lines += fmt.Sprintf(`{"id":"0000000%d","at":%q,"by":"crew set","status":{"to":%q}}`+"\n", i, at.Add(time.Duration(minutes)*time.Minute).Format(time.RFC3339), s)
	}
	if err := os.WriteFile(task.RecordsPath(), []byte(lines), 0o644); err != nil {
		t.Fatal(err)
	}
	history, err := task.StatusHistory()
	if err != nil {
		t.Fatal(err)
	}
	var got []Status
	for _, r := range history {
		got = append(got, r.StatusChanged().To)
	}
	if want := []Status{Working, PROpen, Merged}; !slices.Equal(got, want) {
		t.Errorf("StatusHistory = %v, want %v", got, want)
	}
}

func TestSetStatusEndsAGoAhead(t *testing.T) {
	task := learnTask(t, strings.Replace(sampleTask, "status: draft\n", "status: ready\ngo_ahead: 002-b pr-open\n", 1))
	if err := task.SetStatus(Working, "crew dispatch"); err != nil {
		t.Fatal(err)
	}
	if g := task.Get("go_ahead"); g != "" {
		t.Errorf("go_ahead = %q after SetStatus(working), want it ended", g)
	}
	if !strings.Contains(contents(t, task.Doc), "go-ahead (002-b pr-open) ended: the task is working now\n") {
		t.Errorf("the Log doesn't say the go-ahead ended:\n%s", contents(t, task.Doc))
	}
}

// Every status LEDGER.md documents is one crew knows, and the other way round.
func TestStatusesMatchLedgerDoc(t *testing.T) {
	b, err := os.ReadFile("../../LEDGER.md")
	if err != nil {
		t.Fatal(err)
	}
	table := func(heading string) []string {
		_, rest, _ := strings.Cut(string(b), heading+"\n")
		rest, _, _ = strings.Cut(rest, "\n## ")
		var vals []string
		for _, m := range regexp.MustCompile("(?m)^\\| `([a-z-]+)` \\|").FindAllStringSubmatch(rest, -1) {
			vals = append(vals, m[1])
		}
		return vals
	}
	documented := table("## Task lifecycle")
	var known []string
	for _, s := range taskStatuses {
		known = append(known, string(s))
	}
	if strings.Join(documented, " ") != strings.Join(known, " ") {
		t.Errorf("task statuses in LEDGER.md %v, in crew %v", documented, known)
	}
	documented = table("## Goals")
	known = nil
	for _, s := range goalStatuses {
		known = append(known, string(s))
	}
	if strings.Join(documented, " ") != strings.Join(known, " ") {
		t.Errorf("goal statuses in LEDGER.md %v, in crew %v", documented, known)
	}
}

// A task no driver has run has the status in its file, whether or not crew can
// read its records.
func TestATaskWithNoStepKeepsItsFilesStatus(t *testing.T) {
	for name, spoil := range map[string]func(*testing.T, Task){
		"its records read": func(*testing.T, Task) {},
		"a record from a newer crew": func(t *testing.T, task Task) {
			addLine(t, task, `{"id":"0000000a","at":"2026-12-25T10:00:00Z","by":"crew set","from_a_newer_crew":{}}`)
		},
		"a ledger not migrated": func(t *testing.T, task Task) {
			if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
				t.Fatal(err)
			}
		},
	} {
		task := learnTask(t, sampleTask)
		if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
			t.Fatal(err)
		}
		spoil(t, task)
		if got, err := task.readStatus(); got != PROpen || err != nil {
			t.Errorf("%s: the task is %s (%v), want its file's pr-open", name, got, err)
		}
	}
}
