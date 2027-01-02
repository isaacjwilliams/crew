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
	// The calls that didn't exit, having been stopped or cut short, whose records
	// may hold less than they spent.
	notExited int
}

// stepTotals is what a step did in some tasks: its calls and what they spent, the
// tasks that ran it, and what it found.
type stepTotals struct {
	spent      agent.Usage
	calls, ran int // ran counts tasks
	found      findingCounts
}

// findingCounts are the findings a judging step raised, those of them that were
// taken, and those of them Codex raised, whose runs have no cost on record.
type findingCounts struct{ raised, taken, byCodex int }

// judgingSteps count what each step that judges the work found, by its row. Where
// the step after it records what was taken, that step's results give the count.
var judgingSteps = map[string]func(records []Record) findingCounts{
	stepRow(worker.Exhaling{}.Name()): func(records []Record) findingCounts {
		return findingCounts{
			raised: countIn(records, worker.Exhaling{}, func(e worker.Exhaled) int { return e.Raised }),
			taken:  countIn(records, worker.Exhaling{}, func(e worker.Exhaled) int { return e.Taken }),
		}
	},
	stepRow(worker.Observing{}.Name()): func(records []Record) findingCounts {
		return findingCounts{
			raised: countIn(records, worker.Observing{}, func(o worker.Observed) int { return len(o.Findings) }),
			taken:  countIn(records, worker.AddressingObserver{}, func(a worker.Addressed) int { return len(a.Taken) }),
		}
	},
	stepRow(worker.SecurityReviewing{}.Name()): func(records []Record) findingCounts {
		return findingCounts{
			raised: countIn(records, worker.SecurityReviewing{}, func(r worker.SecurityReviewed) int { return len(r.Findings) }),
			taken:  countIn(records, worker.AddressingSecurity{}, func(a worker.SecurityAddressed) int { return len(a.Taken) }),
		}
	},
	stepRow(worker.Reviewing{}.Name()): func(records []Record) (found findingCounts) {
		byCodex := func(f Finding) bool { return f.Reviewer == reviewerCodex }
		for _, review := range recordedReviews(records) {
			for _, f := range review.Findings {
				if f.StillOpen() {
					continue // counted in the review that first left it for the user
				}
				found.raised++
				if f.Outcome.Kind == OutcomeFixed {
					found.taken++
				}
				if slices.ContainsFunc(f.ofDefect(), byCodex) {
					found.byCodex++
				}
			}
		}
		return found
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
	ran := map[string]bool{}
	for _, call := range stepCalls(records) {
		step := m.step(call.step)
		step.calls++
		ran[call.step] = true
		for model, spent := range call.ended().Usage.Models {
			step.spent.Models[model] = step.spent.Models[model].Plus(spent)
		}
		if !call.ended().Exited {
			m.notExited++
		}
	}
	for row := range ran {
		m.step(row).ran++
	}
	for row, judge := range judgingSteps {
		if found := judge(records); found != (findingCounts{}) {
			total := &m.step(row).found
			total.raised += found.raised
			total.taken += found.taken
			total.byCodex += found.byCodex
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

// keysOfEither are the keys of a, of b or of both, sorted.
func keysOfEither[V any](a, b map[string]V) []string {
	keys := slices.Concat(slices.Collect(maps.Keys(a)), slices.Collect(maps.Keys(b)))
	slices.Sort(keys)
	return slices.Compact(keys)
}

// meanOf is a total's mean over n, in words, or "-" when n is none.
func meanOf(total float64, n int, words func(float64) string) string {
	if n == 0 {
		return "-"
	}
	return words(total / float64(n))
}

// stepComparison is the tasks merged before a date, and those merged from then
// on.
type stepComparison struct {
	date          time.Time
	before, after mergedTasks
	unrecorded    int // the tasks begun before crew ran tasks in steps, which neither counts
}

// compareSteps compares the steps of the merged tasks on either side of the date.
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
	{"", "step"}, {"a task", "before"}, {"", "after"}, {"ran on", "before"}, {"", "after"}, {"a run", "before"}, {"", "after"},
	{"raised", "before"}, {"", "after"}, {"taken", "before"}, {"", "after"},
}

// print writes a row for each step, and one under it for each model it ran on,
// then the cost of all the steps.
func (c stepComparison) print(w io.Writer) {
	day := c.date.Format("2006-01-02")
	fmt.Fprintf(w, "\nEach step in the %s merged before %s and the %d merged from then on:\n\n",
		plural(c.before.count, "task"), day, c.after.count)
	perTask := func(before, after float64, words func(float64) string) []string {
		return []string{meanOf(before, c.before.count, words), meanOf(after, c.after.count, words)}
	}
	var rows [][]string
	var allBefore, allAfter float64
	ran := keysOfEither(c.before.steps, c.after.steps)
	for _, name := range slices.Concat(callingSteps, droppedSteps(ran)) {
		if !slices.Contains(ran, name) {
			continue
		}
		before, after := c.before.step(name), c.after.step(name)
		perRun := func(beforeDollars, afterDollars float64) []string {
			return []string{meanOf(beforeDollars, before.calls, formatDollars), meanOf(afterDollars, after.calls, formatDollars)}
		}
		beforeAll, afterAll := before.spent.Total().Dollars, after.spent.Total().Dollars
		row := slices.Concat([]string{name},
			perTask(beforeAll, afterAll, formatDollars),
			perTask(100*float64(before.ran), 100*float64(after.ran), formatPercent),
			perRun(beforeAll, afterAll))
		if judgingSteps[name] != nil {
			row = slices.Concat(row,
				perTask(float64(before.found.raised), float64(after.found.raised), decimal),
				perTask(float64(before.found.taken), float64(after.found.taken), decimal))
		}
		rows = append(rows, row)
		for _, model := range keysOfEither(before.spent.Models, after.spent.Models) {
			beforeModel, afterModel := before.spent.Models[model].Dollars, after.spent.Models[model].Dollars
			rows = append(rows, slices.Concat([]string{"  " + model},
				perTask(beforeModel, afterModel, formatDollars), []string{"", ""}, perRun(beforeModel, afterModel)))
		}
		allBefore += beforeAll
		allAfter += afterAll
	}
	rows = append(rows, nil, slices.Concat([]string{"All"}, perTask(allBefore, allAfter, formatDollars)))
	printTable(w, comparisonHeadings, rows)
	c.printNotes(w)
}

// printNotes says how to read the table, and what its figures leave out.
func (c stepComparison) printNotes(w io.Writer) {
	fmt.Fprintln(w, "\nA task: the mean over every task merged on that side, as raised and taken are. Ran on: the share of\n"+
		"those tasks that ran the step. A run: the mean over the step's calls.")
	fmt.Fprintln(w, "A cost is what the records of the step's calls hold, in Claude Code's own dollars. Codex's reviews have no cost on record.")
	review := stepRow(worker.Reviewing{}.Name())
	before, after := c.before.step(review).found, c.after.step(review).found
	if before.byCodex+after.byCodex > 0 {
		fmt.Fprintf(w, "Codex raised %d of the %d findings %s raised before %s, and %d of the %d from then on, counting those\n"+
			"Claude raised too. None of Codex's cost is in %s's.\n",
			before.byCodex, before.raised, review, c.date.Format("2006-01-02"), after.byCodex, after.raised, review)
	}
	if n := c.before.notExited + c.after.notExited; n > 0 {
		fmt.Fprintf(w, "Calls that were stopped or cut short: %d. Their records may hold less than they spent.\n", n)
	}
	if c.unrecorded > 0 {
		fmt.Fprintf(w, "Left out: %s begun before crew recorded its steps.\n", plural(c.unrecorded, "task"))
	}
}
