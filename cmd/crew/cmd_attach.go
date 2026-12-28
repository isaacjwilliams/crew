package main

import "os"

func init() {
	addCommand("attach", cmdAttach)
	addHelp(helpEntry{
		section: helpTasks,
		order:   120,
		usage:   `crew attach TASK`,
		text: `Watch the task's calls as they run. Keys stop and
release the task, and send its worker notes`,
	})
}

// crew attach TASK: opens the live view of the task's calls (watchCalls).
func cmdAttach(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage("crew attach TASK")
	}
	// A lead that follows a hint runs it in a session's Bash, which has no terminal.
	if !isTerminal(os.Stdin) || !isTerminal(os.Stdout) {
		return fail("crew attach needs your own terminal, not a Claude Code session or a pipe; run 'crew attach %s' in one", args[0])
	}
	t, err := c.drivenTask(args[0])
	if err != nil {
		return err
	}
	return c.watchCalls(t, callReader())
}
