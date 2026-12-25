package main

import (
	"fmt"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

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

// moveDismissed is the move that ends a reported spike, which crew dismiss makes.
const moveDismissed = "Dismissed"

// crew dismiss TASK: records that a lead is through with the report of a spike
// that has concluded, whether it's done or reported. Nothing else dismisses
// one: a spike stays until a lead has read its report with the user, or used
// it to settle the item its draft still had to learn. crew status then no longer
// lists a done spike as waiting on the user, and a reported one moves from
// WithReader to Delivered in the same commit, which makes it done.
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
	if st := t.Status(); st != Done && st != Reported {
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
	dismissed := []Record{r}
	_, step, err := stepIn(records)
	if err != nil {
		return fail("%v", err)
	}
	if waiting, ok := step.(worker.WithReader); ok {
		// The head is for people: a worktree that's gone holds up no dismissal.
		head, _ := branchHead(t)
		r := newRecord("crew dismiss", append(records, dismissed...))
		if r.Payload, err = newStepped(waiting, stepMove{moveDismissed, waiting.Dismissed()}, head); err != nil {
			return fail("%v", err)
		}
		dismissed = append(dismissed, r)
	}
	if err := t.AddRecords(dismissed...); err != nil {
		return err
	}
	c.commit("dismiss " + t.ID())
	fmt.Printf("dismissed %s: crew status no longer lists it\n", t.ID())
	return nil
}
