package main

func init() {
	addCommand("release", cmdRelease)
	addHelp(helpEntry{
		section: helpTasks,
		order:   114,
		usage:   `crew release TASK [NOTE]`,
		text: `Have a stopped task go on at once from where it
was, with a note for its worker if you give one`,
	})
}

// crew release TASK [NOTE]: has a task that crew stop held go on (steer).
func cmdRelease(c *Crew, args []string) error {
	if len(args) != 1 && len(args) != 2 {
		return usage("crew release TASK [NOTE]")
	}
	o := order{Do: doRelease}
	if len(args) == 2 {
		o.Note = args[1]
	}
	return c.steerFrom(args[0], o)
}
