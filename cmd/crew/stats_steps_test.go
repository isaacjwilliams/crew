package main

import (
	"bytes"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const comparedOpus, comparedSonnet = "claude-opus-5-6", "claude-sonnet-5-6"

// comparedTasks makes merged tasks for crew stats --compare to count.
type comparedTasks struct{ testCrew }

func newComparedTasks(t *testing.T) comparedTasks {
	t.Helper()
	return comparedTasks{newTestCrew(t, "git")}
}

func (f comparedTasks) task(t *testing.T, id string) Task {
	t.Helper()
	return reportTask(t, f.Crew, "p", id, false, "status: merged")
}

// merged is a task that ran those calls and merged, all on that day.
func (f comparedTasks) merged(t *testing.T, id, day string, calls ...machineCall) Task {
	t.Helper()
	task := f.task(t, id)
	ranOnTheMachine(t, task, costsDay(t, day+" 08:00"), costsDay(t, day+" 13:00"), calls...)
	return task
}

// A task is before the date or from then on by when it merged. The tasks begun
// before crew ran tasks in steps are on neither side, even one that has made
// calls since.
func TestCompareStepsPutsEachTaskOnItsSideOfTheDate(t *testing.T) {
	f := newComparedTasks(t)
	var merged []taskStats
	add := func(task Task, day string) {
		merged = append(merged, taskStats{task: task, merged: costsDay(t, day+" 13:00")})
	}
	for id, day := range map[string]string{"001-a": "2026-11-19", "002-b": "2026-11-20", "003-c": "2026-11-21"} {
		add(f.merged(t, id, day, called(day+" 09:00", worker.Implementing{}, "w", nil)), day)
	}
	old := f.task(t, "004-old")
	recordStatus(t, old, Working, costsDay(t, "2026-11-10 08:00"))
	recordStatus(t, old, Merged, costsDay(t, "2026-11-12 12:00"))
	add(old, "2026-11-12")
	migrated := f.task(t, "005-migrated")
	recordStatus(t, migrated, PROpen, costsDay(t, "2026-11-10 08:00"))
	f.movedAt(t, migrated, costsDay(t, "2026-11-17 08:00"), moveMigrated, worker.WithUser{})
	ran(t, migrated, called("2026-11-18 09:00", worker.Answering{}, "new", nil))
	recordStatus(t, migrated, Merged, costsDay(t, "2026-11-20 12:00"))
	add(migrated, "2026-11-20")

	c, err := compareSteps(merged, costsDay(t, "2026-11-20 00:00"))
	if err != nil {
		t.Fatal(err)
	}
	implementing, answering := stepRow(worker.Implementing{}.Name()), stepRow(worker.Answering{}.Name())
	got := fmt.Sprint(c.before.tasks, c.after.tasks, c.unrecorded,
		c.before.totals(implementing).calls, c.after.totals(implementing).calls, c.after.totals(answering).calls)
	if want := "1 2 2 1 2 0"; got != want {
		t.Errorf("tasks before and after, left out, and calls implementing before and after and answering: %s, want %s", got, want)
	}
}

// A step's totals are its calls and their spend by model, the tasks that ran it,
// and what it found. What a judging step found is its own, though the step after
// it records what was taken. A finding still open in a later review counts once,
// and one Codex raised too is among Codex's. A call that was stopped is counted
// apart.
func TestSideTotalsAddCountsAStepsCallsAndFindings(t *testing.T) {
	f := newComparedTasks(t)
	const day = "2026-11-10"
	on := func(model string, dollars float64) map[string]float64 { return map[string]float64{model: dollars} }
	took := func(numbers ...int) (a worker.Addressed) {
		for _, n := range numbers {
			a.Taken = append(a.Taken, worker.Taken{Finding: n, Commit: worker.Commit(strings.Repeat("a", 40))})
		}
		return a
	}
	stopped := called(day+" 12:00", worker.FixingCI{}, "w", nil)
	stopped.stopped = true
	task := f.merged(t, "001-a", day,
		called(day+" 09:20", worker.Exhaling{}, "w", on(comparedOpus, 2)).returning(worker.Exhaled{Raised: 4, Taken: 3}),
		called(day+" 09:40", worker.Observing{}, "o", on(comparedSonnet, 2)).returning(worker.Observed{Findings: []string{"a name", "a comment"}}),
		called(day+" 10:00", worker.AddressingObserver{}, "w", map[string]float64{comparedOpus: 3, comparedSonnet: 1}).returning(took(2)),
		called(day+" 10:20", worker.SecurityReviewing{}, "s", on(comparedOpus, 4)).returning(worker.SecurityReviewed{Findings: []string{"a path"}}),
		called(day+" 10:40", worker.AddressingSecurity{}, "w", on(comparedOpus, 2)).returning(worker.SecurityAddressed{Addressed: took(1)}),
		called(day+" 11:00", worker.Reviewing{}, "r1", on(comparedOpus, 6)),
		called(day+" 11:40", worker.Reviewing{}, "r2", on(comparedSonnet, 2)),
		stopped,
	)
	left := handled(Finding{Severity: SeverityMustFix, Title: "a race"}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"})
	again := handled(Finding{Severity: SeverityMustFix, Title: "the race"}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1})
	recordReviews(t, task,
		testReview{at: day + " 11:15", findings: []testFinding{
			fixed(SeverityMustFix, "a leak").by(reviewerClaude),
			fixed(SeverityMustFix, "the leak").by(reviewerCodex).sameAs(1),
			left.by(reviewerCodex),
			fixed(SeverityNitpick, "a typo").by(reviewerClaude),
		}},
		testReview{at: day + " 11:55", findings: []testFinding{again.by(reviewerCodex)}})
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}

	var side sideTotals
	side.add(records)
	side.add(records)
	got := map[string]string{}
	for row, step := range side.steps {
		dollars := map[string]float64{}
		for model, spent := range step.spent.Models {
			dollars[model] = spent.Dollars
		}
		got[row] = fmt.Sprintf("calls %d, tasks %d, %v, %+v", step.calls, step.tasksRan, dollars, step.found)
	}
	const none = "{raised:0 taken:0 byCodex:0}"
	want := map[string]string{
		"Exhaling":            "calls 2, tasks 2, map[claude-opus-5-6:4], {raised:8 taken:6 byCodex:0}",
		"Observing":           "calls 2, tasks 2, map[claude-sonnet-5-6:4], {raised:4 taken:2 byCodex:0}",
		"Addressing observer": "calls 2, tasks 2, map[claude-opus-5-6:6 claude-sonnet-5-6:2], " + none,
		"Security reviewing":  "calls 2, tasks 2, map[claude-opus-5-6:8], {raised:2 taken:2 byCodex:0}",
		"Addressing security": "calls 2, tasks 2, map[claude-opus-5-6:4], " + none,
		"Reviewing":           "calls 4, tasks 2, map[claude-opus-5-6:12 claude-sonnet-5-6:4], {raised:6 taken:4 byCodex:4}",
		"Fixing CI":           "calls 2, tasks 2, map[], " + none,
	}
	if !maps.Equal(got, want) || side.tasks != 2 || side.notExited != 2 {
		t.Errorf("%d tasks, %d calls not exited, and steps:\n%q\nwant 2, 2 and:\n%q", side.tasks, side.notExited, got, want)
	}
}

// A judging step that didn't run gets no row, from a task that ran others.
func TestSideTotalsAddGivesNoRowToAStepThatDidntRun(t *testing.T) {
	f := newComparedTasks(t)
	records, err := f.merged(t, "001-a", "2026-11-10", called("2026-11-10 09:00", worker.Implementing{}, "w", nil)).Records()
	if err != nil {
		t.Fatal(err)
	}
	var side sideTotals
	side.add(records)
	if got, want := slices.Collect(maps.Keys(side.steps)), []string{"Implementing"}; !slices.Equal(got, want) {
		t.Errorf("steps %q, want %q", got, want)
	}
}

// A step that got cheaper each time it ran reads apart from one that ran on fewer
// tasks, though one side has twice the tasks of the other, and a note says what
// the figures can get wrong or leave out. A step this crew no longer has keeps its
// row, and its cost in All.
func TestStepComparisonPrintsEachStepsMeansAndNotes(t *testing.T) {
	step := func(tasksRan, calls int, found findingCounts, dollars map[string]float64) *stepTotals {
		usage := agent.Usage{Models: map[string]agent.Spend{}}
		for model, d := range dollars {
			usage.Models[model] = agent.Spend{Dollars: d}
		}
		return &stepTotals{spent: usage, calls: calls, tasksRan: tasksRan, found: found}
	}
	c := stepComparison{
		date: time.Date(2026, 11, 20, 0, 0, 0, 0, time.Local),
		before: sideTotals{tasks: 2, notExited: 1, steps: map[string]*stepTotals{
			"Observing": step(2, 2, findingCounts{raised: 4, taken: 2}, map[string]float64{comparedSonnet: 4}),
			"Reviewing": step(2, 4, findingCounts{raised: 6, taken: 4, byCodex: 2}, map[string]float64{comparedOpus: 12, comparedSonnet: 4}),
			"Fixing CI": step(2, 2, findingCounts{}, map[string]float64{comparedOpus: 16}),
		}},
		after: sideTotals{tasks: 4, steps: map[string]*stepTotals{
			"Observing": step(4, 4, findingCounts{raised: 8, taken: 4}, map[string]float64{comparedSonnet: 4}),
			"Reviewing": step(4, 8, findingCounts{raised: 12, taken: 8, byCodex: 8}, map[string]float64{comparedOpus: 24, comparedSonnet: 8}),
			"Fixing CI": step(1, 1, findingCounts{}, map[string]float64{comparedOpus: 8}),
			"Polishing": step(1, 1, findingCounts{}, map[string]float64{comparedOpus: 4}),
		}},
		unrecorded: 2,
	}
	var out bytes.Buffer
	c.print(&out)
	if got, want := out.String(), `
Each step in the 2 tasks merged before 2026-11-20 and the 4 merged from then on:

                       a task         ran on         a call         raised          taken
  step                 before  after  before  after  before  after  before  after  before  after
  Observing             $2.00  $1.00    100%   100%   $2.00  $1.00       2      2       1      1
    claude-sonnet-5-6   $2.00  $1.00                  $2.00  $1.00
  Reviewing             $8.00  $8.00    100%   100%   $4.00  $4.00       3      3       2      2
    claude-opus-5-6     $6.00  $6.00                  $3.00  $3.00
    claude-sonnet-5-6   $2.00  $2.00                  $1.00  $1.00
  Fixing CI             $8.00  $2.00    100%    25%   $8.00  $8.00
    claude-opus-5-6     $8.00  $2.00                  $8.00  $8.00
  Polishing             $0.00  $1.00      0%    25%       -  $4.00
    claude-opus-5-6     $0.00  $1.00                      -  $4.00

  All                     $18    $12

A task, raised and taken: means over every task merged on that side. Ran on: the share of those
tasks that ran the step. A call: the mean over all the step's calls, failed ones too. Taken: the work was changed for it.
A cost is what the records of the step's calls hold, in Claude Code's own dollars. Codex's reviews have no dollar cost on record.
What a call spent but didn't record can show up in a later call of its session, under that call's step.
All is the steps' calls alone, not all a task cost: brief reviews, the evidence judge's calls and other sessions aren't in it.
Codex raised 2 of the 6 findings Reviewing raised before 2026-11-20, and 8 of the 12 from then on, counting those
Claude raised too. None of Codex's cost is in Reviewing's.
Calls that were stopped or cut short: 1. Their records may hold less than they spent.
Left out: 2 tasks begun before crew recorded its steps.
`; got != want {
		t.Errorf("print wrote:\n%s\nwant:\n%s", got, want)
	}
}

// crew stats --compare compares the steps of the tasks it reports.
func TestStatsCompareAddsTheStepsOfTheMergedTasks(t *testing.T) {
	f := newComparedTasks(t)
	for id, day := range map[string]string{"001-a": "2026-11-19", "002-b": "2026-11-20"} {
		f.merged(t, id, day, called(day+" 09:00", worker.Implementing{}, "w", map[string]float64{comparedOpus: 10}))
	}
	got := crewPrints(t, f.Crew, "stats", "--project", "p", "--since", "2026-11-01", "--compare", "2026-11-20")
	for _, want := range []string{
		"Each step in the 1 task merged before 2026-11-20 and the 1 merged from then on:",
		"\n  Implementing          $10    $10    100%   100%     $10    $10\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("crew stats --compare printed:\n%s\nwant it to hold:\n%s", got, want)
		}
	}
}

// crew stats --compare adds nothing to the report of a project with no merged
// task to compare.
func TestStatsCompareSaysNothingWithNoTaskMerged(t *testing.T) {
	f := newComparedTasks(t)
	reportTask(t, f.Crew, "p", "001-a", false, "status: working")
	got := crewPrints(t, f.Crew, "stats", "--project", "p", "--since", "2026-11-01", "--compare", "2026-11-20")
	if !strings.Contains(got, "no tasks merged since 2026-11-01") || strings.Contains(got, "Each step") {
		t.Errorf("crew stats --compare printed:\n%s\nwant no comparison", got)
	}
}

// crew stats refuses a date it can't read, and one to compare from that leaves
// nothing on its first side.
func TestStatsRefusesADateItCantUse(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	today := time.Now().Format(time.DateOnly)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--since", "11/05"}, "--since takes a date, YYYY-MM-DD, not '11/05'"},
		{[]string{"--compare", "11/05"}, "--compare takes a date, YYYY-MM-DD, not '11/05'"},
		{[]string{"--since", today, "--compare", today},
			fmt.Sprintf("--compare %s must be after --since %s (default: 30 days ago): pass an earlier --since", today, today)},
	} {
		refuses(t, f, task, c.want, append([]string{"stats"}, c.args...)...)
	}
}
