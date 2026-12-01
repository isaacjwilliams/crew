package main

import "fmt"

func init() {
	addCommand("user-decisions", cmdUserDecisions)
	addHelp(helpEntry{
		section: helpTasks,
		order:   87,
		usage:   `crew user-decisions TASK`,
		text:    `Print the decisions recorded as the user's call`,
	})
}

// crew user-decisions TASK: the decisions recorded as the user's call, oldest
// first, as crew show lists them. It's for the pr-review skill's briefing,
// which still reads the (user) lines under Decisions until it switches over.
func cmdUserDecisions(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage("crew user-decisions TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	var users []Record
	for _, r := range records {
		if d := r.Decided(); d != nil && d.Call == "user" {
			users = append(users, r)
		}
	}
	for _, l := range decisionLines(users) {
		fmt.Println(l)
	}
	return nil
}
