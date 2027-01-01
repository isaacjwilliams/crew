package main

// crew followup sends a task's worker a note, through its driver.

import "strings"

func init() {
	addCommand("followup", cmdFollowup)
	addHelp(helpEntry{
		section: helpTasks,
		order:   110,
		usage:   followupUsage,
		text: `Send the task's worker a note: into the call it
runs, or else with its next one. --now stops its
call and starts it again with the note, and has a
stopped task go on`,
	})
}

const followupUsage = "crew followup TASK [--now] --note TEXT"

// crew followup TASK [--now] --note TEXT: has the task's driver tell the worker a
// note (steer).
func cmdFollowup(c *Crew, args []string) error {
	var note string
	var now, fresh bool
	words, err := parseArgs(args, map[string]*string{"--note": &note}, map[string]*bool{"--now": &now, "--fresh": &fresh}, followupUsage)
	switch {
	case err != nil:
		return err
	case fresh:
		return fail("crew chooses when a worker starts a fresh session, so crew followup has no --fresh; usage: %s", followupUsage)
	case len(words) != 1:
		return usage(followupUsage)
	case strings.TrimSpace(note) == "":
		return fail("crew followup only sends a note: crew tick sends a task's review rounds; usage: %s", followupUsage)
	}
	do := doNote
	if now {
		do = doNow
	}
	return c.steerFrom(words[0], order{Do: do, Note: note})
}
