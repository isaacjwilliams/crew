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
// first, as crew show lists them. It's what the pr-review skill briefs its
// reviewers with as the user's decisions.
func cmdUserDecisions(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage("crew user-decisions TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	decisions, err := t.UserDecisions()
	if err != nil {
		return fail("%v", err)
	}
	for _, l := range decisionLines(decisions) {
		fmt.Println(l)
	}
	return nil
}
