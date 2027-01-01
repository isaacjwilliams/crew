package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// crew stats --compare shows a change in what a step costs a run, and in how many
// tasks it runs on, and no change anywhere else, though one side of the date has
// twice the tasks of the other. What a judging step found is beside its own
// calls' cost, though the step after it records what was taken. The tasks begun
// before crew ran tasks in steps are left out, even one that has made calls since.
func TestStatsCompareEachStepOnEitherSideOfADate(t *testing.T) {
	f := newTestCrew(t, "git")
	const opus, sonnet = "claude-opus-5-6", "claude-sonnet-5-6"
	on := func(model string, dollars float64) map[string]float64 { return map[string]float64{model: dollars} }
	task := func(id string) Task {
		writeFile(t, f.Crew, "---\nstatus: merged\n---\n## Log\n", "projects", "p", "tasks", id+".md")
		return Task{Doc{Path: f.path("projects", "p", "tasks", id+".md")}}
	}
	if err := writeLedgerFormat(f.path("projects", "p")); err != nil {
		t.Fatal(err)
	}
	took := func(findings ...int) worker.Addressed {
		var a worker.Addressed
		for _, n := range findings {
			a.Taken = append(a.Taken, worker.Taken{Finding: n, Commit: worker.Commit(strings.Repeat("a", 40))})
		}
		return a
	}
	// merged is a task that ran on that day, with what its first step spent, and
	// what fixing its CI did, if it had to.
	merged := func(id, day string, implementing, fixingCI float64) Task {
		at := func(clock string) string { return day + " " + clock }
		calls := []machineCall{
			called(at("09:00"), worker.Implementing{}, "w", on(opus, implementing)),
			called(at("09:20"), worker.Exhaling{}, "w", on(opus, 2)).returning(worker.Exhaled{Raised: 4, Taken: 3}),
			called(at("09:40"), worker.Observing{}, "o", on(sonnet, 1)).returning(worker.Observed{Findings: []string{"a name", "a comment"}}),
			called(at("10:00"), worker.AddressingObserver{}, "w", map[string]float64{opus: 3, sonnet: 1}).returning(took(2)),
			called(at("10:20"), worker.SecurityReviewing{}, "s", on(opus, 4)).returning(worker.SecurityReviewed{Findings: []string{"a path"}}),
			called(at("10:40"), worker.AddressingSecurity{}, "w", on(opus, 2)).returning(worker.SecurityAddressed{Addressed: took(1)}),
			called(at("11:00"), worker.Reviewing{}, "r1", on(opus, 6)),
			called(at("11:20"), worker.AddressingReview{}, "w", on(opus, 5)),
			called(at("11:40"), worker.Reviewing{}, "r2", on(sonnet, 2)),
		}
		if fixingCI > 0 {
			calls = append(calls, called(at("12:00"), worker.FixingCI{}, "w", on(opus, fixingCI)))
		}
		task := task(id)
		ranOnTheMachine(t, task, costsDay(t, at("08:00")), costsDay(t, at("13:00")), calls...)
		left := handled(Finding{Severity: SeverityMustFix, Title: "a race"}, OutcomeLeftForUser, worker.Handling{Why: "its fix is large"})
		again := handled(Finding{Severity: SeverityMustFix, Title: "the race"}, OutcomeLeftForUser, worker.Handling{StillOpenFrom: 1})
		return recordReviews(t, task,
			testReview{at: at("11:15"), findings: []testFinding{fixed(SeverityMustFix, "a leak"), fixed(SeverityNitpick, "a typo"), left}},
			testReview{at: at("11:55"), findings: []testFinding{again}})
	}
	merged("001-a", "2026-11-10", 10, 4)
	merged("002-b", "2026-11-11", 30, 4)
	merged("003-c", "2026-11-20", 6, 4)
	merged("004-d", "2026-11-21", 18, 0)
	merged("005-e", "2026-11-21", 12, 0)
	last := merged("006-f", "2026-11-22", 12, 0)
	stepped := add(t, last, Record{At: costsDay(t, "2026-11-22 12:10"), Payload: &Stepped{Step: worker.Answering{}.Name(), Move: "dispatch"}})
	stopped := add(t, last, Record{At: costsDay(t, "2026-11-22 12:10"), Payload: &Called{Step: stepped.ID, Session: "w", Host: "here"}})
	add(t, last, Record{At: costsDay(t, "2026-11-22 12:20"), Payload: &CallEnded{Call: stopped.ID, Outcome: callCutShort, Usage: agent.Usage{}}})

	old := task("007-old")
	recordStatus(t, old, Working, costsDay(t, "2026-11-10 08:00"))
	recordStatus(t, old, Merged, costsDay(t, "2026-11-12 12:00"))
	migrated := task("008-migrated")
	recordStatus(t, migrated, PROpen, costsDay(t, "2026-11-10 08:00"))
	f.movedAt(t, migrated, costsDay(t, "2026-11-17 08:00"), moveMigrated, worker.WithUser{})
	ran(t, migrated, called("2026-11-18 09:00", worker.Answering{}, "new", on(opus, 50)))
	recordStatus(t, migrated, Merged, costsDay(t, "2026-11-20 12:00"))

	got := crewPrints(t, f.Crew, "stats", "--project", "p", "--since", "2026-11-01", "--compare", "2026-11-20")
	_, got, _ = strings.Cut(got, "\n\nEach step's ")
	if want := `mean cost and findings per task, in the 2 merged before 2026-11-20 and the 4 merged from then on:

                         cost         raised          taken
  step                 before  after  before  after  before  after
  Implementing            $20    $12
    claude-opus-5-6       $20    $12
  Exhaling              $2.00  $2.00       4      4       3      3
    claude-opus-5-6     $2.00  $2.00
  Observing             $1.00  $1.00       2      2       1      1
    claude-sonnet-5-6   $1.00  $1.00
  Addressing observer   $4.00  $4.00
    claude-opus-5-6     $3.00  $3.00
    claude-sonnet-5-6   $1.00  $1.00
  Security reviewing    $4.00  $4.00       1      1       1      1
    claude-opus-5-6     $4.00  $4.00
  Addressing security   $2.00  $2.00
    claude-opus-5-6     $2.00  $2.00
  Reviewing             $8.00  $8.00       3      3       2      2
    claude-opus-5-6     $6.00  $6.00
    claude-sonnet-5-6   $2.00  $2.00
  Addressing review     $5.00  $5.00
    claude-opus-5-6     $5.00  $5.00
  Fixing CI             $4.00  $1.00
    claude-opus-5-6     $4.00  $1.00

  All                     $50    $39

A cost is what the step's calls' records hold, in Claude Code's own dollars. Codex's reviews have no cost on record.
Calls that were stopped or cut short: 1. Their records may hold less than they spent.
Left out: 2 tasks begun before crew recorded its steps.`; got != want {
		t.Errorf("crew stats --compare printed:\n%s\nwant:\n%s", got, want)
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
			fmt.Sprintf("--compare %s isn't after --since %s, so no task crew stats counts merged before it", today, today)},
	} {
		refuses(t, f, task, c.want, append([]string{"stats"}, c.args...)...)
	}
}
