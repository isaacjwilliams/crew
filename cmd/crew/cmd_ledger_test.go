package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestWithoutDelivered(t *testing.T) {
	c := &Crew{Home: t.TempDir()}
	reportTask(t, c, "p", "001-merged", false, "status: merged")
	reportTask(t, c, "p", "002-done-spike", false, "status: done", "kind: spike")
	reportTask(t, c, "p", "003-abandoned", false, "status: abandoned")
	reportTask(t, c, "p", "004-working", false, "status: working")
	reportTask(t, c, "p", "005-twin-a", false, "status: working")
	reportTask(t, c, "p", "006-twin-b", false, "status: working")
	reportTask(t, c, "q", "001-merged-elsewhere", false, "status: merged")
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
	onPROpen := GoAhead{task, PROpen}
	start := time.Now().Truncate(time.Minute)

	set(Ready)
	set(Working)
	if task.HandedOver() || onPROpen.Met() {
		t.Errorf("before its hand-over: handed over %v, a go-ahead on pr-open met %v; want neither", task.HandedOver(), onPROpen.Met())
	}
	handOver()
	set(AddressingFeedback)
	set(NeedsInput)
	if !task.HandedOver() || !onPROpen.Met() {
		t.Errorf("after its hand-over: handed over %v, a go-ahead on pr-open met %v; want both", task.HandedOver(), onPROpen.Met())
	}
	if got := statusBeforeNeedsInput(task); got != AddressingFeedback {
		t.Errorf("statusBeforeNeedsInput = %s, want addressing-feedback", got)
	}
	set(AddressingFeedback)
	handOver()
	set(Merged)
	end := time.Now().Truncate(time.Minute)

	merged := statsOf(task, history{}).merged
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
