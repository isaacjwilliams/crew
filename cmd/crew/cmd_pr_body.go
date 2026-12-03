package main

import (
	"fmt"
	"strings"
)

func init() {
	addCommand("pr-body", cmdPRBody)
	addHelp(helpEntry{
		section: helpTasks,
		order:   278,
		usage:   `crew pr-body TASK FILE`,
		text: `Record FILE as the task's PR body, all but its
Evidence: crew hand-over writes it to the PR, with
the Evidence list from the recorded evidence. The
last one recorded stands (used by workers)`,
	})
}

// crew pr-body TASK FILE: records the worker's part of its task's PR body, for
// crew hand-over to write to the PR with the Evidence list (writePRBody). A
// later record replaces it.
func cmdPRBody(c *Crew, args []string) error {
	if len(args) != 2 {
		return usage("crew pr-body TASK FILE")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	text, err := textForGitHub(args[1])
	if err != nil {
		return err
	}
	// Its own list would stay beside crew's, and go stale as the evidence changes.
	for l, fenced := range markdownLines(text) {
		if !fenced && strings.TrimRight(l, " \t\r") == evidenceHeading {
			return fail("%s has an %s section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence", args[1], evidenceHeading)
		}
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew pr-body", records)
	r.Payload = &PRBody{Text: text}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("pr-body " + t.ID())
	fmt.Printf("recorded %s's PR body: crew hand-over writes it to the PR, with the Evidence list\n", t.ID())
	return nil
}
