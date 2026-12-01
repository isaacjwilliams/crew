package main

import "fmt"

func init() {
	addCommand("dismiss", cmdDismiss)
	addHelp(helpEntry{
		section: helpTasks,
		order:   81,
		usage:   `crew dismiss TASK`,
		text: `Take a done spike off crew status, once its
report has been talked over with the user or
used to settle its draft's item (used by leads)`,
	})
}

// crew dismiss TASK: records that a lead is through with a done spike, so crew
// status no longer lists it as waiting on the user. Nothing else dismisses
// one: a spike stays until a lead has read its report with the user, or used
// it to settle the item its draft still had to learn.
func cmdDismiss(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage(`crew dismiss TASK`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	// t was found before the lock, but its kind, status and records are read
	// from the ledger now, so a hand-over or a dismissal that ran meanwhile is
	// seen.
	if t.Kind() != KindSpike {
		return fail("%s is a %s: only a done spike waits to be dismissed", t.ID(), t.Kind())
	}
	if st := t.Status(); st != Done {
		return fail("%s is '%s': a spike waits to be dismissed only once it's done", t.ID(), st)
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	if r, ok := dismissal(records); ok {
		return fail("%s was dismissed already, %s", t.ID(), stamp(r))
	}
	r := newRecord("crew dismiss", records)
	r.Payload = &Dismissed{}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("dismiss " + t.ID())
	fmt.Printf("dismissed %s: crew status no longer lists it\n", t.ID())
	return nil
}
