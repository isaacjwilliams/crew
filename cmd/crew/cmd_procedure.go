package main

// Procedures: what the leads are told of a piece of work only when they're about
// to do it. The home's procedures/ has a file for each. Those in shared/ are for
// a goal lead as well as the lead, and the rest are for the lead alone. The leads'
// profiles say which to load when.
//
// They aren't skills: Claude Code would list those to every session given the
// home, and brings a skill back cut short after a compaction. They aren't in
// agents/ either, since crew install offers what's there to every session as an
// agent.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func init() {
	addCommand("procedure", cmdProcedure)
	addHelp(helpEntry{
		section: helpReading,
		order:   65,
		usage:   `crew procedure NAME...`,
		text: `Print the instructions for a piece of a lead's
work, which the leads load when they're about to
do it`,
	})
}

// crew procedure NAME...: prints the procedures with these names, in the order
// they're given.
func cmdProcedure(c *Crew, args []string) error {
	if len(args) == 0 {
		return usage("crew procedure NAME...")
	}
	files := c.procedures("lead") // the lead uses every one
	var texts []string
	for _, name := range args {
		i := slices.IndexFunc(files, func(f string) bool { return procedureName(f) == name })
		if i < 0 {
			var names []string
			for _, f := range files {
				names = append(names, procedureName(f))
			}
			slices.Sort(names)
			return fail("no procedure is called '%s': there's %s", name, strings.Join(names, ", "))
		}
		text, err := os.ReadFile(files[i])
		if err != nil {
			return err
		}
		texts = append(texts, string(text))
	}
	fmt.Print(strings.Join(texts, "\n"))
	return nil
}

// procedures are the files of the procedures that agent uses: every one for the
// lead, the shared ones for a goal lead, and none for any other agent.
func (c *Crew) procedures(agent string) []string {
	shared, _ := filepath.Glob(c.path("procedures", "shared", "*.md"))
	leadOnly, _ := filepath.Glob(c.path("procedures", "*.md"))
	switch agent {
	case "lead":
		return append(shared, leadOnly...)
	case "goal-lead":
		return shared
	}
	return nil
}

func procedureName(file string) string {
	return strings.TrimSuffix(filepath.Base(file), ".md")
}
