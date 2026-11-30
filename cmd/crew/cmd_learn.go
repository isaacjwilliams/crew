package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// crew to-learn TASK "<item>": adds something the draft's objective or gates
// rest on that nobody has checked yet, as a record, and prints the item's ID.
// crew ready refuses the draft until crew learned settles it.
//
// Neither this nor crew learned touches the task file: two clones that add and
// settle items on one task then merge without a conflict.
func cmdToLearn(c *Crew, args []string) error {
	if len(args) != 2 {
		return usage(`crew to-learn TASK "<item>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	text := oneLine(args[1])
	if text == "" {
		return fail("say what there is to learn")
	}
	if err := c.lock(); err != nil {
		return err
	}
	if st := t.Status(); st != Draft {
		return fail("%s is '%s': only a draft has things still to learn", t.ID(), st)
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew to-learn", records)
	r.ToLearn = &ToLearn{Text: text}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("to-learn " + t.ID())
	fmt.Println(r.ID)
	return nil
}

// crew learned TASK ITEM "<answer>": settles a still-to-learn item with its
// answer, which may run to several lines. Unlike crew to-learn, it takes a task
// in any status: crew migrate may have moved an open item from one past draft.
func cmdLearned(c *Crew, args []string) error {
	if len(args) != 3 {
		return usage(`crew learned TASK ITEM "<answer>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	id, answer := args[1], strings.TrimSpace(args[2])
	if answer == "" {
		return fail("give the answer that settles %s", id)
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	items := learnItems(records)
	i := slices.IndexFunc(items, func(i Item) bool { return i.ID == id })
	if i < 0 {
		return fail("%s has no item %s still to learn (crew show %s lists them)", t.ID(), id, t.ID())
	}
	if !items[i].Open() {
		return fail("%s is already settled, on %s", id, items[i].Settled[0].At.Local().Format(logTime))
	}
	r := newRecord("crew learned", records)
	r.Learned = &Learned{Item: id, Answer: answer}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("learned " + t.ID())
	fmt.Printf("settled %s; %d item(s) still open\n", id, openItems(items)-1)
	return nil
}

// crew conclude TASK "<conclusion>": records a spike's conclusion, in a line,
// for the lead or goal lead who owns the draft it informs. crew hand-over marks
// the spike done only once it has one. Until then the worker may record a
// better one, and the last one stands; once the spike is done, its conclusion
// has gone out, so this refuses.
func cmdConclude(c *Crew, args []string) error {
	if len(args) != 2 {
		return usage(`crew conclude TASK "<conclusion>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	conclusion := oneLine(args[1])
	if conclusion == "" {
		return fail("give %s's conclusion, in a line: an empty one tells whoever reads it nothing", t.ID())
	}
	if err := c.lock(); err != nil {
		return err
	}
	// Read under the lock, so a hand-over that ran meanwhile is seen.
	if t.Kind() != KindSpike {
		return fail("%s is a %s: only a spike records a conclusion", t.ID(), t.Kind())
	}
	switch st := t.Status(); {
	case st == Done:
		return fail("%s is done, so its conclusion has gone to whoever reads its report, and can't change now", t.ID())
	case !st.InFlight():
		return fail("%s is '%s': a spike records its conclusion while it's in flight, before its hand-over", t.ID(), st)
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew conclude", records)
	r.Concluded = &Concluded{Conclusion: conclusion}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("conclude " + t.ID())
	fmt.Printf("recorded %s's conclusion; hand it over with crew hand-over %s\n", t.ID(), t.ID())
	return nil
}

const learnHeading = "## Still to learn"

// shownTask is a task as crew show prints it: its file, with what its records
// say put in the sections they belong to.
func shownTask(path string) (string, error) {
	t := Task{Doc{path}}
	ls, err := t.read()
	if err != nil {
		return "", err
	}
	return strings.Join(withStatusHistory(t, withConclusion(t, withQuestions(t, withLearning(t, ls)))), "\n") + "\n", nil
}

// withLearning is the task file's lines with its still-to-learn items from its
// records under Still to learn. Anything typed into the file's section stays
// below them, marked as not being items crew counts. When crew can't read the
// items, the section says why. In a project not yet migrated, what's typed in
// it is the items, so it's shown as it is.
func withLearning(t Task, ls []string) []string {
	var items []string
	learning, unread := t.StillToLearn()
	if unread != nil {
		items = []string{"crew can't read the items still to learn: " + unread.Error()}
	} else {
		items = learnLines(learning)
	}
	if !slices.Contains(ls, learnHeading) && len(items) == 0 {
		return ls
	}
	ls, start, end := placeSection(ls, learnHeading)
	// uncommented blanks out comment lines rather than dropping them, so its
	// lines line up with the section's.
	var kept, typed []string // the section's comments and blank lines, and the rest
	for i, l := range uncommented(ls[start+1 : end]) {
		if strings.Trim(l, " \t") == "" {
			kept = append(kept, ls[start+1+i])
		} else {
			typed = append(typed, ls[start+1+i])
		}
	}
	body := append(trimBlankEnd(kept), items...)
	switch {
	case errors.Is(unread, errNotMigrated):
		body = append(body, typed...)
	case len(typed) > 0:
		body = append(append(body, "", "Typed into the file, so not items crew counts (crew to-learn adds one):"), typed...)
	}
	return slices.Concat(ls[:start+1], body, []string{""}, ls[end:])
}

// placeSection is the lines with the section's heading in them, added before
// the Log when it's missing, and where the heading and the section's end are.
func placeSection(ls []string, heading string) ([]string, int, int) {
	start := slices.Index(ls, heading)
	if start < 0 {
		start = slices.Index(ls, "## Log")
		if start < 0 {
			start = len(ls)
		}
		ls = slices.Insert(ls, start, heading, "")
	}
	return ls, start, start + 1 + len(sectionLines(ls[start:], heading))
}

// withConclusion gives a spike's recorded conclusion a section of its own,
// ## Conclusion, where its worker writes its report: before Automated reviews,
// or before Log. When crew can't read the records, the section says why; a
// spike with no conclusion recorded has none.
func withConclusion(t Task, ls []string) []string {
	if t.Kind() != KindSpike {
		return ls
	}
	var body string
	records, unread := t.Records()
	r, ok := lastConclusion(records)
	switch {
	case unread != nil:
		body = "crew can't read the conclusion: " + unread.Error()
	case ok:
		body = fmt.Sprintf("%s (recorded %s)", r.Concluded.Conclusion, stamp(r))
	default:
		return ls
	}
	at := slices.Index(ls, "## Automated reviews")
	if at < 0 {
		at = slices.Index(ls, "## Log")
	}
	if at < 0 {
		at = len(ls)
	}
	return slices.Insert(ls, at, "## Conclusion", body, "")
}

// withStatusHistory gives the task's status history a section of its own,
// ## Status history, just before the Log: each status it changed to, with when
// and by which command. When crew can't read the records, the section says why.
// In a project not yet migrated, the Log is all the history there is, and a
// task with no history has no section.
func withStatusHistory(t Task, ls []string) []string {
	var body []string
	history, unread := t.StatusHistory()
	switch {
	case errors.Is(unread, errNotMigrated):
		return ls
	case unread != nil:
		body = []string{"crew can't read the status history: " + unread.Error()}
	case len(history) == 0:
		return ls
	}
	for _, r := range history {
		body = append(body, fmt.Sprintf("- %s (%s)", r.Status.To, stamp(r)))
	}
	at := slices.Index(ls, "## Log")
	if at < 0 {
		at = len(ls)
	}
	return slices.Insert(ls, at, slices.Concat([]string{"## Status history"}, body, []string{""})...)
}

// learnLines are the items as Markdown: a checkbox, ticked once the item is
// settled, with its ID and when it was added, and under it each answer, with
// when it was given. Two clones may each settle an item, so it can have more
// than one answer.
func learnLines(items []Item) []string {
	var out []string
	for _, i := range items {
		box := "[x]"
		if i.Open() {
			box = "[ ]"
		}
		out = append(out, fmt.Sprintf("- %s %s (%s, added %s)", box, i.ToLearn.Text, i.ID, stamp(i.Record)))
		for _, a := range i.Settled {
			out = append(out, settledLines(a, a.Learned.Answer)...)
		}
	}
	return out
}

// settledLines say under an item what settled it: when, by which command, and
// the text it settled it with, on the same line when that's one line long.
func settledLines(r Record, text string) []string {
	lead := "  - settled " + stamp(r) + ":"
	lines := strings.Split(text, "\n")
	if len(lines) == 1 {
		return []string{lead + " " + lines[0]}
	}
	out := []string{lead}
	for _, l := range lines {
		out = append(out, strings.TrimRight("    "+l, " "))
	}
	return out
}

// stamp says when a record was written, and by which command.
func stamp(r Record) string { return r.At.Local().Format(logTime) + " by " + r.By }
