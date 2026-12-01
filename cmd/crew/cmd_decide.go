package main

import (
	"fmt"
	"slices"
	"strings"
)

func init() {
	addCommand("decide", cmdDecide)
	addHelp(helpEntry{
		section: helpTasks,
		order:   83,
		usage:   `crew decide TASK user|lead|worker "<decision>"`,
		text: `Record a decision on the task, dated today, and
whose call it was`,
	})
}

// crew decide TASK user|lead|worker "<decision>": records a decision about the
// task, dated today, and whose call it was. Like crew to-learn, it leaves the
// task file be: crew show lists the decisions under Decisions.
func cmdDecide(c *Crew, args []string) error {
	if len(args) != 3 {
		return usage(`crew decide TASK user|lead|worker "<decision>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	call, text := args[1], strings.TrimSpace(args[2])
	if !slices.Contains(decisionCalls, call) {
		return fail("whose call was it: %s? Not '%s'", orList(decisionCalls), call)
	}
	if text == "" {
		return fail("say what was decided")
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew decide", records)
	r.Payload = &Decided{Text: text, Call: call}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("decide " + t.ID())
	fmt.Println(strings.Join(decisionLines([]Record{r}), "\n"))
	return nil
}
