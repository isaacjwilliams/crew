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
a review round with your new PR comments`,
	})
}

// crew send-back TASK TEXT: the user sends the task's worker back through a
// lead, with their words. The words are a note in a review round, beside the
// user's PR comments crew feedback hasn't read yet, so the round holds what a
// round of PR comments holds, and everything that reads rounds counts it the
// same way. It doesn't wait for a crew tick (sendRound).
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
	// Rounds are only for tasks in flight.
	if !t.HasOpenPR() {
		return fail("%s has no open PR", t.ID())
	}
	sent, err := c.feedback(p, t, "", "crew send-back", text)
	if err != nil {
		return err
	}
	// feedback always writes the note's round, so it's among those it wrote.
	i := slices.IndexFunc(sent.rounds, func(r Record) bool { return r.Round().holdsPassedOn(text) })
	c.unlock()
	c.sendRound(p, t, fmt.Sprintf("round %d passes your words on", sent.rounds[i].Round().Number))
	return nil
}
