package main

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// crew decide TASK user|lead|worker "<decision>": records a decision about the
// task, dated today, and whose call it was. Like crew to-learn, it leaves the
// task file be: crew show lists the decisions under Decisions.
func cmdDecide(c *Crew, args []string) error {
	if len(args) != 3 {
		return usage(`crew decide TASK user|lead|worker "<decision>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	call, text := args[1], strings.TrimSpace(args[2])
	if !slices.Contains(decisionCalls, call) {
		return fail("whose call was it: %s? Not '%s'", orList(decisionCalls), call)
	}
	if text == "" {
		return fail("say what was decided")
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	r := newRecord("crew decide", records)
	r.Decided = &Decided{Text: text, Call: call}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("decide " + t.ID())
	fmt.Println(strings.Join(decisionLines([]Record{r}), "\n"))
	return nil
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
	r.UserCheck = &UserCheck{Criterion: criteria[n-1], Why: why}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	c.commit("user-check " + t.ID())
	fmt.Printf("criterion %d is a user check\n", n)
	return nil
}

// crew user-decisions TASK: the decisions recorded as the user's call, oldest
// first, as crew show lists them. It's for the pr-review skill's briefing,
// which still reads the (user) lines under Decisions until it switches over.
func cmdUserDecisions(c *Crew, args []string) error {
	if len(args) != 1 {
		return usage("crew user-decisions TASK")
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	records, err := t.Records()
	if err != nil {
		return fail("%v", err)
	}
	var users []Record
	for _, r := range records {
		if r.Decided != nil && r.Decided.Call == "user" {
			users = append(users, r)
		}
	}
	for _, l := range decisionLines(users) {
		fmt.Println(l)
	}
	return nil
}

// userChecks are the user_check records among records: covered holds each
// under the number of the criterion it covers now, the one whose first line it
// holds, wherever the criteria put it; gone holds those that cover none.
func userChecks(criteria []string, records []Record) (covered map[int][]Record, gone []Record) {
	covered = map[int][]Record{}
	for _, r := range records {
		if r.UserCheck == nil {
			continue
		}
		if n := criterionNumber(criteria, r.UserCheck.Criterion); n > 0 {
			covered[n] = append(covered[n], r)
		} else {
			gone = append(gone, r)
		}
	}
	return covered, gone
}

// criterionNumber is the number of the one criterion whose first line is first,
// or 0 when none is, or more than one, so a user check can't tell which.
func criterionNumber(criteria []string, first string) int {
	n := 0
	for i, c := range criteria {
		if c != first {
			continue
		}
		if n > 0 {
			return 0
		}
		n = i + 1
	}
	return n
}

const decisionsHeading = "## Decisions"

// decisionLines are the decisions among records as Markdown, one item each:
// "- <date> — <text> (<whose call>)", with any further lines of its text
// indented under it.
func decisionLines(records []Record) []string {
	var out []string
	for _, r := range records {
		if r.Decided == nil {
			continue
		}
		lines := strings.Split(r.Decided.Text+" ("+r.Decided.Call+")", "\n")
		out = append(out, "- "+r.At.Local().Format("2006-01-02")+" — "+lines[0])
		for _, l := range lines[1:] {
			out = append(out, strings.TrimRight("  "+l, " "))
		}
	}
	return out
}

// withDecisions is the task file's lines with its recorded decisions after
// what's typed under Decisions, saying crew doesn't count them yet: hand-over
// and the automated review still read the typed lines alone. When crew can't
// read the records, the section says why. A project not yet migrated has no
// decisions recorded.
func withDecisions(t Task, ls []string) []string {
	records, unread := t.Records()
	lines := decisionLines(records)
	if errors.Is(unread, errNotMigrated) || (unread == nil && len(lines) == 0) {
		return ls
	}
	ls, _, end := placeSection(ls, decisionsHeading)
	if unread != nil {
		lines = []string{"crew can't read the decisions recorded: " + unread.Error()}
	} else {
		lines = slices.Insert(lines, 0, "", "Recorded with crew decide, which crew doesn't count yet:")
	}
	return slices.Concat(trimBlankEnd(ls[:end]), lines, []string{""}, ls[end:])
}

const criteriaHeading = "## Acceptance criteria"

// criterionEnds is where each criterion ends among lines, a section's lines
// with their comments blanked: the index of its "- " line, or of the last of
// the indented lines that continue it, blank lines among them. It finds the
// criteria AcceptanceCriteria does, in the same order.
func criterionEnds(lines []string) []int {
	var ends []int
	open := false // whether an indented line would continue the last criterion
	for i, l := range lines {
		switch {
		case strings.HasPrefix(l, "- "):
			ends, open = append(ends, i), true
		case strings.TrimSpace(l) == "":
		case open && indented(l):
			ends[len(ends)-1] = i
		default:
			open = false
		}
	}
	return ends
}

func indented(l string) bool { return strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t") }

// withUserChecks is the task file's lines with each recorded user check under
// the criterion it covers, saying when it was recorded and why, and below the
// criteria any that cover none. Each says crew doesn't count it yet: hand-over
// still reads the criteria and the typed decisions alone. When crew can't read
// the records, the section says why.
func withUserChecks(t Task, ls []string) []string {
	records, unread := t.Records()
	covered, gone := userChecks(t.AcceptanceCriteria(), records)
	start := slices.Index(ls, criteriaHeading)
	if start < 0 || errors.Is(unread, errNotMigrated) || (unread == nil && len(covered)+len(gone) == 0) {
		return ls
	}
	if unread != nil {
		return slices.Insert(ls, start+1, "crew can't read the user checks recorded: "+unread.Error())
	}
	end := start + 1 + len(sectionLines(ls[start:], criteriaHeading))
	section := ls[start+1 : end]
	// uncommented keeps a line for each line, so its indexes are section's.
	criterionAt := map[int]int{}
	for i, e := range criterionEnds(uncommented(section)) {
		criterionAt[e] = i + 1
	}
	out := slices.Clone(ls[:start+1])
	for i, l := range section {
		out = append(out, l)
		for _, r := range covered[criterionAt[i]] {
			out = append(out, "  - User check, recorded "+stamp(r)+", which crew doesn't count yet: "+r.UserCheck.Why)
		}
	}
	if len(gone) > 0 {
		out = append(trimBlankEnd(out), "")
		for _, r := range gone {
			out = append(out, fmt.Sprintf("The user check recorded %s covers no criterion: no single criterion of the brief has the first line \"%s\".", stamp(r), r.UserCheck.Criterion))
		}
		out = append(out, "")
	}
	return append(out, ls[end:]...)
}
