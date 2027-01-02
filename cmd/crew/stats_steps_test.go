package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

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

// compare is what crew stats prints of the steps of the tasks merged either side
// of 2026-11-20.
func (f comparedTasks) compare(t *testing.T) string {
	t.Helper()
	got := crewPrints(t, f.Crew, "stats", "--project", "p", "--since", "2026-11-01", "--compare", "2026-11-20")
	_, got, _ = strings.Cut(got, "\n\nEach step ")
	return got
}

// crew stats --compare shows a step that got cheaper each time it ran apart from
// one that ran on fewer tasks, and no change anywhere else, though one side of
// the date has twice the tasks of the other. What a judging step found is beside
// its own calls' cost, though the step after it records what was taken. Codex's
// findings are among those raised and taken, and a note says how many they are. The tasks begun before crew ran tasks
// in steps are left out, even one that has made calls since.
func TestStatsCompareEachStepOnEitherSideOfADate(t *testing.T) {
	f := newComparedTasks(t)
	const opus, sonnet = "claude-opus-5-6", "claude-sonnet-5-6"
	on := func(model string, dollars float64) map[string]float64 { return map[string]float64{model: dollars} }
	tookFindings := func(numbers ...int) worker.Addressed {
		var a worker.Addressed
		for _, n := range numbers {
			a.Taken = append(a.Taken, worker.Taken{Finding: n, Commit: worker.Commit(strings.Repeat("a", 40))})
		}
		return a
	}
	// merged is a task that ran on that day, with what observing cost, and what
	// fixing its CI did, if it had to.
	merged := func(id, day string, observing, fixingCI float64) {
		at := func(clock string) string { return day + " " + clock }
		calls := []machineCall{
			called(at("09:00"), worker.Implementing{}, "w", on(opus, 10)),
			called(at("09:20"), worker.Exhaling{}, "w", on(opus, 2)).returning(worker.Exhaled{Raised: 4, Taken: 3}),
			called(at("09:40"), worker.Observing{}, "o", on(sonnet, observing)).returning(worker.Observed{Findings: []string{"a name", "a comment"}}),
			called(at("10:00"), worker.AddressingObserver{}, "w", map[string]float64{opus: 3, sonnet: 1}).returning(tookFindings(2)),
			called(at("10:20"), worker.SecurityReviewing{}, "s", on(opus, 4)).returning(worker.SecurityReviewed{Findings: []string{"a path"}}),
			called(at("10:40"), worker.AddressingSecurity{}, "w", on(opus, 2)).returning(worker.SecurityAddressed{Addressed: tookFindings(1)}),
			called(at("11:00"), worker.Reviewing{}, "r1", on(opus, 6)),
			called(at("11:20"), worker.AddressingReview{}, "w", on(opus, 5)),
			called(at("11:40"), worker.Reviewing{}, "r2", on(sonnet, 2)),
		}
		if fixingCI > 0 {
			calls = append(calls, called(at("12:00"), worker.FixingCI{}, "w", on(opus, fixingCI)))
		}
		task := f.task(t, id)
		ranOnTheMachine(t, task, costsDay(t, at("08:00")), costsDay(t, at("13:00")), calls...)
		left := handled(Finding{Severity: SeverityMustFix, Title: "a race"}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"})
		again := handled(Finding{Severity: SeverityMustFix, Title: "the race"}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1})
		recordReviews(t, task,
			testReview{at: at("11:15"), findings: []testFinding{
				fixed(SeverityMustFix, "a leak").by(reviewerClaude),
				fixed(SeverityMustFix, "the leak").by(reviewerCodex).sameAs(1),
				left.by(reviewerCodex),
				fixed(SeverityNitpick, "a typo").by(reviewerClaude),
			}},
			testReview{at: at("11:55"), findings: []testFinding{again.by(reviewerCodex)}})
	}
	merged("001-a", "2026-11-10", 2, 8)
	merged("002-b", "2026-11-11", 2, 8)
	merged("003-c", "2026-11-20", 1, 8)
	merged("004-d", "2026-11-21", 1, 0)
	merged("005-e", "2026-11-21", 1, 0)
	merged("006-f", "2026-11-22", 1, 0)

	old := f.task(t, "007-old")
	recordStatus(t, old, Working, costsDay(t, "2026-11-10 08:00"))
	recordStatus(t, old, Merged, costsDay(t, "2026-11-12 12:00"))
	migrated := f.task(t, "008-migrated")
	recordStatus(t, migrated, PROpen, costsDay(t, "2026-11-10 08:00"))
	f.movedAt(t, migrated, costsDay(t, "2026-11-17 08:00"), moveMigrated, worker.WithUser{})
	ran(t, migrated, called("2026-11-18 09:00", worker.Answering{}, "new", on(opus, 50)))
	recordStatus(t, migrated, Merged, costsDay(t, "2026-11-20 12:00"))

	if got, want := f.compare(t), `in the 2 tasks merged before 2026-11-20 and the 4 merged from then on:

                       a task         ran on         a call         raised          taken
  step                 before  after  before  after  before  after  before  after  before  after
  Implementing            $10    $10    100%   100%     $10    $10
    claude-opus-5-6       $10    $10                    $10    $10
  Exhaling              $2.00  $2.00    100%   100%   $2.00  $2.00       4      4       3      3
    claude-opus-5-6     $2.00  $2.00                  $2.00  $2.00
  Observing             $2.00  $1.00    100%   100%   $2.00  $1.00       2      2       1      1
    claude-sonnet-5-6   $2.00  $1.00                  $2.00  $1.00
  Addressing observer   $4.00  $4.00    100%   100%   $4.00  $4.00
    claude-opus-5-6     $3.00  $3.00                  $3.00  $3.00
    claude-sonnet-5-6   $1.00  $1.00                  $1.00  $1.00
  Security reviewing    $4.00  $4.00    100%   100%   $4.00  $4.00       1      1       1      1
    claude-opus-5-6     $4.00  $4.00                  $4.00  $4.00
  Addressing security   $2.00  $2.00    100%   100%   $2.00  $2.00
    claude-opus-5-6     $2.00  $2.00                  $2.00  $2.00
  Reviewing             $8.00  $8.00    100%   100%   $4.00  $4.00       3      3       2      2
    claude-opus-5-6     $6.00  $6.00                  $3.00  $3.00
    claude-sonnet-5-6   $2.00  $2.00                  $1.00  $1.00
  Addressing review     $5.00  $5.00    100%   100%   $5.00  $5.00
    claude-opus-5-6     $5.00  $5.00                  $5.00  $5.00
  Fixing CI             $8.00  $2.00    100%    25%   $8.00  $8.00
    claude-opus-5-6     $8.00  $2.00                  $8.00  $8.00

  All                     $45    $38

A task, raised and taken: means over every task merged on that side. Ran on: the share of those
tasks that ran the step. A call: the mean over all the step's calls, failed ones too. Taken: the work was changed for it.
A cost is what the records of the step's calls hold, in Claude Code's own dollars. Codex's reviews have no cost on record.
What a call spent but didn't record can show up in a later call of its session, under that call's step.
Brief reviews, and other sessions that were no step's call, aren't counted, in All either: crew costs has them.
Codex raised 4 of the 6 findings Reviewing raised before 2026-11-20, and 8 of the 12 from then on, counting those
Claude raised too. None of Codex's cost is in Reviewing's.
Left out: 2 tasks begun before crew recorded its steps.`; got != want {
		t.Errorf("crew stats --compare printed:\n%s\nwant:\n%s", got, want)
	}
}

// crew stats --compare says how many calls were cut short, whose records may hold
// less than they spent.
func TestStatsCompareSaysHowManyCallsWereCutShort(t *testing.T) {
	f := newComparedTasks(t)
	stopped := called("2026-11-21 09:00", worker.Implementing{}, "w", nil)
	stopped.stopped = true
	ranOnTheMachine(t, f.task(t, "001-a"), costsDay(t, "2026-11-21 08:00"), costsDay(t, "2026-11-21 12:00"), stopped)
	want := "\nCalls that were stopped or cut short: 1. Their records may hold less than they spent."
	if got := f.compare(t); !strings.HasSuffix(got, want) {
		t.Errorf("crew stats --compare printed:\n%s\nwant it to end:%s", got, want)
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
