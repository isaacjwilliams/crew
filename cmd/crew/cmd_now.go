package main

import (
	"fmt"
	"unicode/utf8"
)

func init() {
	addCommand("now", cmdNow)
	addHelp(helpEntry{
		section: helpTasks,
		order:   82,
		usage:   `crew now TASK "<what you're doing>"`,
		text: `Say in a line what the task's worker is doing
now, or what it waits for; crew status shows
the latest (used by workers)`,
	})
}

// nowLineCap is how many characters a now line may hold: enough to say what
// the worker is doing, short enough for status to show whole.
const nowLineCap = 120

// crew now TASK "<what you're doing>": records the worker's own line on what
// it's doing now, or what it waits for, for crew status to show the user. It
// refuses an empty line, and one over nowLineCap, rather than cut it short.
func cmdNow(c *Crew, args []string) error {
	if len(args) != 2 {
		return usage(`crew now TASK "<what you're doing>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	line := oneLine(args[1])
	if n := utf8.RuneCountInString(line); n == 0 || n > nowLineCap {
		return fail("say what %s's worker is doing in 1 to %d characters, not %d", t.ID(), nowLineCap, n)
	}
	if err := c.lock(); err != nil {
		return err
	}
	// Read under the lock, so a hand-over that ran meanwhile is seen.
	if st := t.Status(); !st.InFlight() {
		return fail("%s is '%s': only a task in flight has a worker to say what it's doing", t.ID(), st)
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew now", records)
	r.Payload = &NowLine{Line: line}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("now " + t.ID())
	fmt.Printf("recorded what %s's worker is doing; crew status shows it\n", t.ID())
	return nil
}
