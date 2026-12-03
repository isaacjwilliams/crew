package main

import (
	"fmt"
	"strings"
)

func init() {
	addCommand("outcome", cmdOutcome)
	addHelp(helpEntry{
		section: helpTasks,
		order:   203,
		usage:   `crew outcome TASK REVIEW.FINDING "<outcome>"`,
		text: `Record what the worker did about a finding, in
the words of its Outcome line; prints the line
(used by workers)`,
	})
}

// crew outcome TASK REVIEW.FINDING "<outcome>": records what the worker did
// about the finding, in the words it writes on the finding's Outcome line, and
// prints that line. Recording it again in other words replaces it: the last
// outcome stands.
func cmdOutcome(c *Crew, args []string) error {
	const use = `crew outcome TASK REVIEW.FINDING "<outcome>"`
	words, err := parseArgs(args, nil, nil, use)
	if err != nil {
		return err
	}
	if len(words) != 3 {
		return usage(use)
	}
	t, err := c.resolveTask(words[0])
	if err != nil {
		return err
	}
	o, err := parseOutcome(oneLine(words[2]))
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
	// The same words as the outcome that stands only print its line again.
	switch {
	case o.StillOpenFrom >= f.reviewNumber:
		return fail("finding %s can only be still open from a review before %d", words[1], f.reviewNumber)
	case f.outcome == nil || f.outcome.Outcome().Text != o.Text:
		o.Finding = f.ID
		r := newRecord("crew outcome", records)
		r.Payload = &o
		if err := t.AddRecords(r); err != nil {
			return fail("%v", err)
		}
		c.commit("outcome " + t.ID())
		f.outcome = &r
	}
	fmt.Println("- Outcome: " + f.outcome.Outcome().Text)
	return nil
}

// parseOutcome reads an outcome as the worker words it (outcomeKind), refusing
// one that doesn't start with a kind crew knows, a repeat that doesn't number
// the review it's still open from, and the user's decision, written after the
// outcome as older task files have it: crew user-decided records it.
func parseOutcome(text string) (FindingOutcome, error) {
	o := FindingOutcome{Text: text}
	o.Kind, o.StillOpenFrom = outcomeKind(text)
	switch {
	case o.Kind == OutcomeOpen || o.Kind == OutcomeOther: // empty, or words crew doesn't know
		kinds := make([]string, len(outcomes))
		for i, kind := range outcomes {
			kinds[i] = "'" + string(kind) + "'"
		}
		return o, fail("'%s' doesn't start with an outcome crew knows: start it with %s", text, orList(kinds))
	case strings.HasPrefix(text, stillOpenFromReview) && o.StillOpenFrom < 1:
		return o, fail("'%s' needs the number of the review it's still open from", text)
	case strings.Contains(text, decidedByTheUser):
		return o, fail("record the user's decision with crew user-decided once the outcome is recorded, not in the outcome")
	}
	return o, nil
}

// decidedByTheUser follows a finding's outcome on its Outcome line, before
// the user's decision, in the text the worker wrote until crew recorded it.
const decidedByTheUser = "; decided by the user"
