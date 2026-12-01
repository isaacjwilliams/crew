package main

import (
	"fmt"
	"strconv"
)

func init() {
	addCommand("user-check", cmdUserCheck)
	addHelp(helpEntry{
		section: helpTasks,
		order:   85,
		usage:   `crew user-check TASK N "<why>"`,
		text: `Record the user's agreement that criterion N is
theirs to check`,
	})
}

// crew user-check TASK N "<why>": records the user's agreement that the task's
// criterion N is theirs to check, so its worker may leave it to them. It's the
// user's call alone, made at brief time or later.
func cmdUserCheck(c *Crew, args []string) error {
	if len(args) != 3 {
		return usage(`crew user-check TASK N "<why>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	why := oneLine(args[2])
	if why == "" {
		return fail("say why only the user can check it")
	}
	if err := c.lock(); err != nil {
		return err
	}
	criteria := t.AcceptanceCriteria()
	n, err := strconv.Atoi(args[1])
	if err != nil || n < 1 || n > len(criteria) {
		return fail("%s has no criterion %s: its Acceptance criteria has %d '- ' item(s)", t.ID(), args[1], len(criteria))
	}
	if criterionNumber(criteria, criteria[n-1]) != n {
		return fail("another criterion of %s has the same first line as criterion %d, \"%s\": reword one, so a user check can tell them apart", t.ID(), n, criteria[n-1])
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew user-check", records)
	r.Payload = &UserCheck{Criterion: criteria[n-1], Why: why}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("user-check " + t.ID())
	fmt.Printf("criterion %d is a user check\n", n)
	return nil
}
