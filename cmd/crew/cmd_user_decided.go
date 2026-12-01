package main

import "fmt"

func init() {
	addCommand("user-decided", cmdUserDecided)
	addHelp(helpEntry{
		section: helpTasks,
		order:   206,
		usage:   `crew user-decided TASK REVIEW.FINDING "<decision>"`,
		text: `Record the user's decision on a finding left for
them; prints its Outcome line (used by workers)`,
	})
	addHelp(helpEntry{
		section: helpTasks,
		order:   207,
		usage:   `crew user-decided --undo TASK REVIEW.FINDING`,
		text: `Take back a decision recorded on the wrong
finding; prints its Outcome line without it`,
	})
}

// crew user-decided TASK REVIEW.FINDING "<decision>": records the user's
// decision on a finding left for them, and prints the finding's Outcome line
// with it. Recording it again in other words replaces it: the last decision
// stands. With --undo and no decision, it takes back the one recorded on the
// finding, and prints the line without it.
func cmdUserDecided(c *Crew, args []string) error {
	const use = `crew user-decided TASK REVIEW.FINDING "<the user's decision>" | crew user-decided --undo TASK REVIEW.FINDING`
	var undo bool
	words, err := parseArgs(args, nil, map[string]*bool{"--undo": &undo}, use)
	if err != nil {
		return err
	}
	// An undo records no decision: the finding then has none.
	decision := ""
	switch {
	case undo && len(words) == 2:
	case !undo && len(words) == 3 && oneLine(words[2]) != "":
		decision = oneLine(words[2])
	default:
		return usage(use)
	}
	t, err := c.resolveTask(words[0])
	if err != nil {
		return err
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	f, err := findingRecord(t, records, words[1])
	if err != nil {
		return err
	}
	// The decision that stands, empty when there's none (as an undo's is):
	// the same again only prints the line.
	stands := ""
	if f.decided != nil {
		stands = f.decided.UserDecided().Decision
	}
	switch {
	case f.outcome == nil:
		return fail("finding %s has no outcome recorded: record the one on its Outcome line first, with crew outcome %s %s \"<outcome>\"", words[1], t.ID(), words[1])
	case decision != stands:
		r := newRecord("crew user-decided", records)
		r.Payload = &UserDecided{Finding: f.ID, Decision: decision, Undone: undo}
		if err := t.AddRecords(r); err != nil {
			return fail("%v", err)
		}
		c.commit("user-decided " + t.ID())
		f.decided = &r
		if undo {
			f.decided = nil
		}
	}
	fmt.Println(f.line())
	return nil
}
