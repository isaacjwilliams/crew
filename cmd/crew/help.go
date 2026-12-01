package main

// crew help, put together from the entries each command's file adds with
// addHelp, so commands added on two branches never touch the same line.

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

func init() {
	addCommand("help", cmdHelp)
	addCommand("-h", cmdHelp)
	addCommand("--help", cmdHelp)
}

func cmdHelp(c *Crew, args []string) error {
	fmt.Print(helpText(helpEntries))
	return nil
}

const helpIntro = `crew — ledger CLI for the agent crew

A command works on one project: --project P, else CREW_PROJECT (set by crew lead
and for every session crew starts), else the repo you're in. Without
one, commands that list take every project, and --project all or --all asks
for every project.
`

// helpSection is a section of crew help, listed in this order.
type helpSection int

const (
	helpSetup helpSection = iota
	helpTasks
	helpGoals
	helpReview
	helpMemory
	helpReading
	helpMCP
	helpOther
)

var helpHeadings = [...]string{
	helpSetup:   "Setup",
	helpTasks:   `Tasks  (TASK = id, number like 7, unique substring, "#<pr-number>", or file path)`,
	helpGoals:   "Goals  (GOAL = id, number, unique substring, or file path)",
	helpReview:  "Review and proposals  (PROPOSAL = id, unique substring, or file path)",
	helpMemory:  "Project memory  (facts about a project you approved, which its agents load)",
	helpReading: "Reading the ledger  (with no type word, the argument is a task, as for any TASK)",
	helpMCP:     "MCP servers  (a project's own, from projects/<p>/mcp.json)",
	helpOther:   "Other",
}

// helpEntry is one usage of a command in crew help, and what it does. A
// section lists its entries by order, and entries with the same order by
// usage, so two commands added at the same place sit next to each other.
type helpEntry struct {
	section helpSection
	order   int
	usage   string // "crew ready TASK"; a second line is indented relative to the first
	text    string // as wrapped in the help's right-hand column
}

// The usage and text columns of crew help. A usage too long to leave two
// spaces before the text column gets a line of its own.
const (
	helpUsageColumn = 2
	helpTextColumn  = 35
)

var helpEntries []helpEntry

// addHelp adds an entry to crew help. Each command's file calls it from an
// init, beside the command's function.
func addHelp(e helpEntry) {
	helpEntries = append(helpEntries, e)
}

func helpText(entries []helpEntry) string {
	entries = slices.Clone(entries)
	slices.SortStableFunc(entries, func(a, b helpEntry) int {
		return cmp.Or(cmp.Compare(a.order, b.order), strings.Compare(a.usage, b.usage))
	})
	var b strings.Builder
	b.WriteString(helpIntro)
	for section, heading := range helpHeadings {
		b.WriteString("\n" + heading + "\n")
		for _, e := range entries {
			if e.section == helpSection(section) {
				e.writeTo(&b)
			}
		}
	}
	return b.String()
}

func (e helpEntry) writeTo(b *strings.Builder) {
	usage := strings.Split(e.usage, "\n")
	text := strings.Split(e.text, "\n")
	usageIndent := strings.Repeat(" ", helpUsageColumn)
	usageWidth := helpTextColumn - helpUsageColumn
	if len(usage) == 1 && len(usage[0])+2 <= usageWidth {
		fmt.Fprintf(b, "%s%-*s%s\n", usageIndent, usageWidth, usage[0], text[0])
		text = text[1:]
	} else {
		for _, line := range usage {
			b.WriteString(usageIndent + line + "\n")
		}
	}
	for _, line := range text {
		b.WriteString(strings.Repeat(" ", helpTextColumn) + line + "\n")
	}
}
