package main

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWithoutDelivered(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "p", "001-merged", false, "status: merged")
	reportTask(t, c, "p", "002-done-spike", false, "status: done", "kind: spike")
	reportTask(t, c, "p", "003-abandoned", false, "status: abandoned")
	reportTask(t, c, "p", "004-working", false, "status: working")
	reportTask(t, c, "p", "005-twin-a", false, "status: working")
	reportTask(t, c, "p", "006-twin-b", false, "status: working")
	reportTask(t, c, "q", "001-merged-elsewhere", false, "status: merged")
	reportTask(t, c, "q", "002-working-elsewhere", false, "status: working")
	task := reportTask(t, c, "p", "010-waiting", false, "status: ready")

	for _, tc := range []struct{ name, value, want string }{
		{"drops merged and done, keeping the order of the rest", "004-working 001-merged 003-abandoned 002-done-spike", "004-working 003-abandoned"},
		{"reads short numbers", "4 1 2 3", "4 3"},
		{"reads commas", "004-working, 001-merged,002-done-spike", "004-working"},
		{"reads brackets", "[001-merged 003-abandoned]", "003-abandoned"},
		{"clears a list of only delivered tasks", "1, 2", ""},
		{"keeps a list with nothing to drop as written", "[4, 3]", "[4, 3]"},
		{"keeps an entry that names no task", "nonesuch 1 4", "nonesuch 4"},
		{"keeps an entry that names several tasks", "twin 1", "twin"},
		{"reads only the task's own project", "001-merged-elsewhere 1", "001-merged-elsewhere"},
		{"drops a merged task in another project", "q/1 4", "4"},
		{"keeps a task in another project that isn't delivered", "q/2, q/1", "q/2"},
		{"keeps an empty value", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.withoutDelivered(task, tc.value); got != tc.want {
				t.Errorf("withoutDelivered(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

// What crew decides from a task's statuses, on changes crew's own commands
// made: crew set, and crew hand-over's change to pr-open (crew set refuses it).
func TestStatusAnswersFromChangesCrewCommandsMake(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: draft")
	if err := os.WriteFile(task.Path, []byte(strings.Replace(contents(t, task.Doc), "## Log\n",
		"## Automated reviews\n### Automated review 1 — 2026-11-06 10:00\n- Reviewers: Claude reviewer\nNo findings.\n\n"+
			"## Review rounds\n### Round 1 — 2026-11-06 11:00 (PR #3)\n**Conversation comments**\n- [x] comment 5 — [link](u5)\n  > rename it\n\n"+
			"## Log\n", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	set := func(s Status) {
		t.Helper()
		if err := cmdSet(f.Crew, []string{task.Path, "status", string(s)}); err != nil {
			t.Fatal(err)
		}
	}
	handOver := func() {
		t.Helper()
		if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
			t.Fatal(err)
		}
	}
	onPROpen := GoAhead{After: task, Status: PROpen}
	// handedOver says whether the task has been handed over, and whether a
	// go-ahead on its pr-open is met.
	handedOver := func() (bool, bool) {
		t.Helper()
		handedOver, err := task.HandedOver()
		if err != nil {
			t.Fatal(err)
		}
		met, err := onPROpen.Met()
		if err != nil {
			t.Fatal(err)
		}
		return handedOver, met
	}
	start := time.Now().Truncate(time.Minute)

	set(Ready)
	set(Working)
	if handedOver, met := handedOver(); handedOver || met {
		t.Errorf("before its hand-over: handed over %v, a go-ahead on pr-open met %v; want neither", handedOver, met)
	}
	handOver()
	set(AddressingFeedback)
	set(NeedsInput)
	if handedOver, met := handedOver(); !handedOver || !met {
		t.Errorf("after its hand-over: handed over %v, a go-ahead on pr-open met %v; want both", handedOver, met)
	}
	if got, err := statusBeforeNeedsInput(task); err != nil || got != AddressingFeedback {
		t.Errorf("statusBeforeNeedsInput = %s, %v; want addressing-feedback", got, err)
	}
	set(AddressingFeedback)
	handOver()
	set(Merged)
	end := time.Now().Truncate(time.Minute)

	stats, err := statsOf(task, history{})
	if err != nil {
		t.Fatal(err)
	}
	merged := stats.merged
	if merged.Before(start) || merged.After(end) {
		t.Errorf("stats' merge time = %v, want the minute of the merge, between %v and %v", merged, start, end)
	}
	if got := finishedAt(task); !got.Equal(merged) {
		t.Errorf("costs' finish time = %v, want the merge time %v", got, merged)
	}
	picked, newest := tasksToSort([]Task{task}, start.Add(-time.Minute), end.Add(time.Minute))
	if len(picked) != 1 || !newest.Equal(merged) {
		t.Errorf("the gardener picked %d task(s), newest merge %v; want the task, merged %v", len(picked), newest, merged)
	}
}

// logLikeCrew writes, with crew log, the Log lines crew once read as changes of
// the task's status.
func logLikeCrew(t *testing.T, f testCrew) {
	t.Helper()
	for _, line := range []string{"status → pr-open", "status → merged", "PR merged", "dispatched: worker w2", "followup (resume): worker w2"} {
		if err := cmdLog(f.Crew, []string{testTask, line}); err != nil {
			t.Fatal(err)
		}
	}
}

// A line crew log writes is the Log's alone, even one that reads like crew's
// own: it changes neither the status nor its history.
func TestALogLineLikeCrewsOwnChangesNoStatus(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	logLikeCrew(t, f)
	history, err := task.StatusHistory()
	if err != nil || len(history) != 1 || history[0].StatusChanged().To != PROpen || task.Status() != PROpen {
		t.Errorf("after crew log: status %s, history %+v, %v; want pr-open, by crew hand-over alone", task.Status(), history, err)
	}
}

// Nor does it change what crew decides from the status history.
func TestALogLineLikeCrewsOwnChangesNoDecision(t *testing.T) {
	t.Run("whether the task has been handed over", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.task(t)
		logLikeCrew(t, f)
		if handedOver, err := task.HandedOver(); err != nil || handedOver {
			t.Errorf("a working task's HandedOver = %v, %v; want false", handedOver, err)
		}
	})
	t.Run("whether a go-ahead is met", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.task(t)
		logLikeCrew(t, f)
		for _, s := range []Status{PROpen, Merged} {
			if met, err := (GoAhead{After: task, Status: s}).Met(); err != nil || met {
				t.Errorf("a go-ahead on a working task's %s: met %v, %v; want unmet", s, met, err)
			}
		}
	})
	t.Run("the status before needs-input", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.task(t)
		for _, s := range []Status{AddressingFeedback, NeedsInput} {
			if err := task.SetStatus(s, "crew tick"); err != nil {
				t.Fatal(err)
			}
		}
		logLikeCrew(t, f)
		if got, err := statusBeforeNeedsInput(task); err != nil || got != AddressingFeedback {
			t.Errorf("statusBeforeNeedsInput = %s, %v; want addressing-feedback", got, err)
		}
	})
}

// Before crew migrate, crew can't read the status history, so each decision
// from it fails rather than answer as if the history were empty.
func TestStatusDecisionsFailBeforeMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	for _, s := range []Status{PROpen, NeedsInput} {
		if err := task.SetStatus(s, "crew tick"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	if handedOver, err := task.HandedOver(); !errors.Is(err, errNotMigrated) {
		t.Errorf("HandedOver = %v, %v; want %v", handedOver, err, errNotMigrated)
	}
	if met, err := (GoAhead{After: task, Status: PROpen}).Met(); !errors.Is(err, errNotMigrated) {
		t.Errorf("a go-ahead on its pr-open: met %v, %v; want %v", met, err, errNotMigrated)
	}
	if got, err := statusBeforeNeedsInput(task); !errors.Is(err, errNotMigrated) {
		t.Errorf("statusBeforeNeedsInput = %s, %v; want %v", got, err, errNotMigrated)
	}
}

// Before crew migrate, crew set can't record a new status, so it refuses and
// leaves the task as it was.
func TestCrewSetRefusesAStatusItCantRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: working")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)

	err := cmdSet(f.Crew, []string{task.Path, "status", "needs-input"})
	if want := "p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("crew set status before crew migrate = %v, want %q", err, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("crew set changed the task file to\n%s\nfrom\n%s", after, before)
	}
}

func TestCheckGoAheadOnATaskInAnotherProject(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "q", "001-checkout", false, "status: working")
	reportTask(t, c, "q", "002-dropped", false, "status: abandoned")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready")
	for _, tc := range []struct{ name, value, want, refusal string }{
		{"records it with the project", "q/1 merged", "q/001-checkout merged", ""},
		{"refuses a status the task's kind never reaches", "q/1 done", "",
			"a go-ahead can wait for q/001-checkout to be pr-open or merged, not 'done'"},
		{"refuses an abandoned task", "q/2 merged", "",
			"q/002-dropped is abandoned, so a go-ahead waiting on it would never be met"},
		{"refuses a task the project doesn't have", "q/9 merged", "",
			"go_ahead: 'q/9' doesn't match exactly one task in q"},
		{"refuses a project that doesn't exist", "nowhere/1 merged", "",
			"go_ahead: 'nowhere/1' doesn't match exactly one task in p"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.checkGoAhead(waiting, tc.value)
			if tc.refusal != "" {
				if err == nil || err.Error() != tc.refusal {
					t.Errorf("checkGoAhead(%q) = %q, %v; want the refusal %q", tc.value, got, err, tc.refusal)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("checkGoAhead(%q) = %q, %v; want %q", tc.value, got, err, tc.want)
			}
		})
	}
}
