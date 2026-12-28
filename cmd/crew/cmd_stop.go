package main

func init() {
	addCommand("stop", cmdStop)
	addHelp(helpEntry{
		section: helpTasks,
		order:   112,
		usage:   `crew stop TASK`,
		text: `Stop the call the task runs, with everything it
started, and hold the task until crew release`,
	})
}

// crew stop TASK: has the task's driver stop its call and hold the task (steer).
func cmdStop(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage("crew stop TASK")
	}
	return c.steerFrom(args[0], order{Do: doStop})
}
