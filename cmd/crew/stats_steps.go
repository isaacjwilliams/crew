package main

// crew stats --compare: what each step cost and what the judging steps found,
// in the tasks merged before a date beside those merged from then on, so a
// change to a step shows in its figures.

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// mergedTasks is what the steps of some merged tasks cost and found.
type mergedTasks struct {
	count int
	steps map[string]*stepTotals // by the step's row (stepRow)
	// The calls that were stopped or died, whose records may hold less than they
	// spent.
	cutShort int
}

// stepTotals is what a step's calls spent, and how many findings it raised and
// how many of them were taken.
type stepTotals struct {
	spent         agent.Usage
	raised, taken int
}

// judgingSteps count what each step that judges the work found, by its row: how
// many findings it raised, and how many were taken, which the step after it
// records.
var judgingSteps = map[string]func(records []Record) (raised, taken int){
	stepRow(worker.Exhaling{}.Name()): func(records []Record) (raised, taken int) {
		return countIn(records, worker.Exhaling{}, func(e worker.Exhaled) int { return e.Raised }),
			countIn(records, worker.Exhaling{}, func(e worker.Exhaled) int { return e.Taken })
	},
	stepRow(worker.Observing{}.Name()): func(records []Record) (raised, taken int) {
		return countIn(records, worker.Observing{}, func(o worker.Observed) int { return len(o.Findings) }),
			countIn(records, worker.AddressingObserver{}, func(a worker.Addressed) int { return len(a.Taken) })
	},
	stepRow(worker.SecurityReviewing{}.Name()): func(records []Record) (raised, taken int) {
		return countIn(records, worker.SecurityReviewing{}, func(r worker.SecurityReviewed) int { return len(r.Findings) }),
			countIn(records, worker.AddressingSecurity{}, func(a worker.SecurityAddressed) int { return len(a.Taken) })
	},
	stepRow(worker.Reviewing{}.Name()): func(records []Record) (raised, taken int) {
		for _, review := range recordedReviews(records) {
			for _, f := range review.Findings {
				if f.StillOpen() {
					continue // counted in the review that first left it for the user
				}
				raised++
				if f.Outcome.Kind == OutcomeFixed {
					taken++
				}
			}
		}
		return raised, taken
	},
}

// countIn adds up a count over the results of step's calls.
func countIn[R any](records []Record, step worker.Step, count func(R) int) int {
	total := 0
	for _, r := range resultsOf[R](records, step) {
		total += count(r.result)
	}
	return total
}

// add counts a task with these records.
func (m *mergedTasks) add(records []Record) {
	m.count++
	for _, call := range stepCalls(records) {
		for model, spent := range call.usage().Models {
			models := m.step(call.step).spent.Models
			models[model] = models[model].Plus(spent)
		}
		if !call.exited() {
			m.cutShort++
		}
	}
	for row, found := range judgingSteps {
		raised, taken := found(records)
		if raised > 0 {
			m.step(row).raised += raised
			m.step(row).taken += taken
		}
	}
}

// step is the totals of the step with that row.
func (m *mergedTasks) step(row string) *stepTotals {
	if m.steps[row] == nil {
		if m.steps == nil {
			m.steps = map[string]*stepTotals{}
		}
		m.steps[row] = &stepTotals{spent: agent.Usage{Models: map[string]agent.Spend{}}}
	}
	return m.steps[row]
}

// perTask is a total's mean over the tasks, in words, or "-" when there are none.
func (m *mergedTasks) perTask(total float64, words func(float64) string) string {
	if m.count == 0 {
		return "-"
	}
	return words(total / float64(m.count))
}

// stepComparison is the tasks merged before a date, and those merged from then
// on.
type stepComparison struct {
	date          time.Time
	before, after mergedTasks
	unrecorded    int // the tasks begun before crew ran tasks in steps, which neither counts
}

// compareSteps compares the steps of the tasks on either side of the date.
func compareSteps(merged []taskStats, date time.Time) (stepComparison, error) {
	c := stepComparison{date: date}
	for _, s := range merged {
		records, err := s.task.Records()
		if err != nil {
			return c, fail("%s: %v", s.task.ID(), err)
		}
		switch {
		case !ranOnlyInSteps(records):
			c.unrecorded++
		case s.merged.Before(date):
			c.before.add(records)
		default:
			c.after.add(records)
		}
	}
	return c, nil
}

var comparisonHeadings = [][2]string{
	{"", "step"}, {"cost", "before"}, {"", "after"}, {"raised", "before"}, {"", "after"}, {"taken", "before"}, {"", "after"},
}

// print writes a row for each step, and one under it for each model it ran on,
// then the cost of all the steps.
func (c stepComparison) print(w io.Writer) {
	day := c.date.Format("2006-01-02")
	fmt.Fprintf(w, "\nEach step's mean cost and findings per task, in the %d merged before %s and the %d merged from then on:\n\n",
		c.before.count, day, c.after.count)
	costs := func(name string, before, after float64) []string {
		return []string{name, c.before.perTask(before, formatDollars), c.after.perTask(after, formatDollars)}
	}
	var rows [][]string
	var allBefore, allAfter float64
	ran := slices.Concat(slices.Collect(maps.Keys(c.before.steps)), slices.Collect(maps.Keys(c.after.steps)))
	for _, name := range slices.Concat(callingSteps, droppedSteps(ran, callingSteps)) {
		if !slices.Contains(ran, name) {
			continue
		}
		before, after := c.before.step(name), c.after.step(name)
		beforeAll, afterAll := before.spent.Total().Dollars, after.spent.Total().Dollars
		row := costs(name, beforeAll, afterAll)
		if judgingSteps[name] != nil {
			row = append(row,
				c.before.perTask(float64(before.raised), decimal), c.after.perTask(float64(after.raised), decimal),
				c.before.perTask(float64(before.taken), decimal), c.after.perTask(float64(after.taken), decimal))
		}
		rows = append(rows, row)
		models := slices.Concat(slices.Collect(maps.Keys(before.spent.Models)), slices.Collect(maps.Keys(after.spent.Models)))
		slices.Sort(models)
		for _, model := range slices.Compact(models) {
			rows = append(rows, costs("  "+model, before.spent.Models[model].Dollars, after.spent.Models[model].Dollars))
		}
		allBefore += beforeAll
		allAfter += afterAll
	}
	rows = append(rows, nil, costs("All", allBefore, allAfter))
	printTable(w, comparisonHeadings, rows)
	fmt.Fprintln(w, "\nA cost is what the step's calls' records hold, in Claude Code's own dollars. Codex's reviews have no cost on record.")
	if cut := c.before.cutShort + c.after.cutShort; cut > 0 {
		fmt.Fprintf(w, "Calls that were stopped or cut short: %d. Their records may hold less than they spent.\n", cut)
	}
	if c.unrecorded > 0 {
		fmt.Fprintf(w, "Left out: %s begun before crew recorded its steps.\n", plural(c.unrecorded, "task"))
	}
}
