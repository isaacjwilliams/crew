package main

import (
	"fmt"
	"slices"
	"strings"
)

func init() {
	addCommand("send-back", cmdSendBack)
	addHelp(helpEntry{
		section: helpTasks,
		order:   165,
		usage:   `crew send-back TASK TEXT`,
		text: `Send the task's worker back with your words, as
a review round with your new PR comments: sent now
if the worker is idle, else by crew tick`,
	})
}

// crew send-back TASK TEXT: the user sends the task's worker back through a
// lead, with their words. The words are a note in a review round, beside the
// user's PR comments crew feedback hasn't read yet, so the round holds what a
// round of PR comments holds, and everything that reads rounds counts it the
// same way. It reaches the worker the way every round does: now if the worker
// is idle, or from crew tick once it is.
func cmdSendBack(c *Crew, args []string) error {
	for _, tool := range []string{"gh", "claude"} {
		if err := c.tools.need(tool); err != nil {
			return err
		}
	}
	if len(args) != 2 {
		return usage("crew send-back TASK TEXT")
	}
	text := strings.Trim(strings.ReplaceAll(args[1], "\r", ""), "\n")
	if strings.TrimSpace(text) == "" {
		return fail("send-back text required")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	p, err := c.loadProject(t.Project())
	if err != nil {
		return err
	}
	// crew tick sends rounds only for tasks in flight.
	if !t.HasOpenPR() {
		return fail("%s has no open PR", t.ID())
	}
	written, err := c.feedback(p, t, "", "crew send-back", text)
	if err != nil {
		return err
	}
	// feedback always writes the note's round, so it's among written.
	i := slices.IndexFunc(written, func(r Record) bool { return r.Round().holdsPassedOn(text) })
	c.unlock()
	return c.sendRound(p, t, fmt.Sprintf("round %d passes your words on", written[i].Round().Number), "crew send-back")
}
