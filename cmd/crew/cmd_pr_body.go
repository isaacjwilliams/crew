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
		text: `Record FILE as the task's PR body: crew hand-over
writes it to the PR, with the Evidence list from the
recorded evidence, or alone when the project's
PR_CONVENTIONS is repo. The last one recorded
stands (used by workers)`,
	})
}

// crew pr-body TASK FILE: records the PR body its task's worker wrote, for
// crew hand-over to write to the PR (writePRBody). A later record replaces it.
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
	// Only the project's settings are needed here, not its clone.
	p, err := c.ledgerProject(t.Project())
	if err != nil {
		return err
	}
	// Its own list would stay beside crew's, and go stale as the evidence
	// changes. Where the repo's conventions hold, crew adds no list, and the
	// body is the worker's to shape.
	if !p.FollowsRepoPRConventions() {
		for l, fenced := range markdownLines(text) {
			if !fenced && strings.TrimRight(l, " \t\r") == evidenceHeading {
				return fail("%s has an %s section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence", args[1], evidenceHeading)
			}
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
	if p.FollowsRepoPRConventions() {
		fmt.Printf("recorded %s's PR body: crew hand-over writes it to the PR as it is\n", t.ID())
	} else {
		fmt.Printf("recorded %s's PR body: crew hand-over writes it to the PR, with the Evidence list\n", t.ID())
	}
	return nil
}
