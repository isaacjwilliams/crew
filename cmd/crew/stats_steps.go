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

// stepTotals is what a step cost by model, in the agent's own dollars, and how
// many findings it raised and how many of them were taken.
type stepTotals struct {
	dollars       map[string]float64
	raised, taken int
}

func (s stepTotals) cost() float64 {
	total := 0.0
	for _, dollars := range s.dollars {
		total += dollars
	}
	return total
}

// judgingSteps count what each step that judges the work found, by its row: how
// many findings it raised, and how many were taken, which the step after it
// records.
var judgingSteps = map[string]func(records []Record) (raised, taken int){
	stepRow(worker.Exhaling{}.Name()): func(records []Record) (raised, taken int) {
		for _, exhaled := range resultsOf[worker.Exhaled](records, worker.Exhaling{}) {
			raised += exhaled.result.Raised
			taken += exhaled.result.Taken
		}
		return raised, taken
	},
	stepRow(worker.Observing{}.Name()): func(records []Record) (raised, taken int) {
		for _, observed := range resultsOf[worker.Observed](records, worker.Observing{}) {
			raised += len(observed.result.Findings)
		}
		for _, addressed := range resultsOf[worker.Addressed](records, worker.AddressingObserver{}) {
			taken += len(addressed.result.Taken)
		}
		return raised, taken
	},
	stepRow(worker.SecurityReviewing{}.Name()): func(records []Record) (raised, taken int) {
		for _, reviewed := range resultsOf[worker.SecurityReviewed](records, worker.SecurityReviewing{}) {
			raised += len(reviewed.result.Findings)
		}
		for _, addressed := range resultsOf[worker.SecurityAddressed](records, worker.AddressingSecurity{}) {
			taken += len(addressed.result.Taken)
		}
		return raised, taken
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

// add counts a task with these records.
func (m *mergedTasks) add(records []Record) {
	m.count++
	for _, call := range stepCalls(records) {
		for model, spent := range call.usage().Models {
			m.step(call.step).dollars[model] += spent.Dollars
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
		m.steps[row] = &stepTotals{dollars: map[string]float64{}}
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
		row := costs(name, before.cost(), after.cost())
		if judgingSteps[name] != nil {
			row = append(row,
				c.before.perTask(float64(before.raised), decimal), c.after.perTask(float64(after.raised), decimal),
				c.before.perTask(float64(before.taken), decimal), c.after.perTask(float64(after.taken), decimal))
		}
		rows = append(rows, row)
		models := slices.Concat(slices.Collect(maps.Keys(before.dollars)), slices.Collect(maps.Keys(after.dollars)))
		slices.Sort(models)
		for _, model := range slices.Compact(models) {
			rows = append(rows, costs("  "+model, before.dollars[model], after.dollars[model]))
		}
		allBefore += before.cost()
		allAfter += after.cost()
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
