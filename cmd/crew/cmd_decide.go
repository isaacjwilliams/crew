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
	if !slices.Contains(calls, call) {
		return fail("whose call was it: %s? Not '%s'", orList(calls), call)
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
// first, as crew show lists them, for the pr-review skill's briefing.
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
	users := slices.DeleteFunc(records, func(r Record) bool { return r.Decided == nil || r.Decided.Call != "user" })
	for _, l := range decisionLines(users) {
		fmt.Println(l)
	}
	return nil
}

// userChecks are the user_check records among records: covered holds each
// under the number of the criterion it covers now, the one whose first line it
// holds, wherever the criteria put it; gone holds those whose criterion the
// brief no longer has.
func userChecks(criteria []string, records []Record) (covered map[int][]Record, gone []Record) {
	covered = map[int][]Record{}
	for _, r := range records {
		if r.UserCheck == nil {
			continue
		}
		if i := slices.Index(criteria, r.UserCheck.Criterion); i >= 0 {
			covered[i+1] = append(covered[i+1], r)
		} else {
			gone = append(gone, r)
		}
	}
	return covered, gone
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
		call := "(" + r.Decided.Call + ")"
		if r.Decided.Call == "" {
			call = "(whose call wasn't recorded)"
		}
		lines := strings.Split(r.Decided.Text+" "+call, "\n")
		out = append(out, "- "+r.At.Local().Format("2006-01-02")+" — "+lines[0])
		for _, l := range lines[1:] {
			out = append(out, strings.TrimRight("  "+l, " "))
		}
	}
	return out
}

// withDecisions is the task file's lines with its recorded decisions after
// what's typed under Decisions. When crew can't read the records, the section
// says why. A project not yet migrated has no decisions recorded.
func withDecisions(t Task, ls []string) []string {
	records, unread := t.Records()
	lines := decisionLines(records)
	if errors.Is(unread, errNotMigrated) || unread == nil && len(lines) == 0 {
		return ls
	}
	ls, _, end := placeSection(ls, decisionsHeading)
	if unread != nil {
		lines = []string{"crew can't read the decisions recorded: " + unread.Error()}
	}
	return slices.Concat(trimBlankEnd(ls[:end]), lines, []string{""}, ls[end:])
}

const criteriaHeading = "## Acceptance criteria"

// withUserChecks is the task file's lines with each recorded user check under
// the criterion it covers, saying when it was recorded and why, and below the
// criteria any that cover none, their criterion gone from the brief. When crew
// can't read the records, the section says why.
func withUserChecks(t Task, ls []string) []string {
	records, unread := t.Records()
	covered, gone := userChecks(t.AcceptanceCriteria(), records)
	start := slices.Index(ls, criteriaHeading)
	if start < 0 || errors.Is(unread, errNotMigrated) || unread == nil && len(covered)+len(gone) == 0 {
		return ls
	}
	if unread != nil {
		return slices.Insert(ls, start+1, "crew can't read the user checks recorded: "+unread.Error())
	}
	end := start + 1 + len(sectionLines(ls[start:], criteriaHeading))
	// uncommented keeps a line for each line, so plain lines up with the
	// section's, and finds the criteria as AcceptanceCriteria does.
	plain := uncommented(ls[start+1 : end])
	out := slices.Clone(ls[:start+1])
	n := 0
	for i := 0; i < len(plain); i++ {
		out = append(out, ls[start+1+i])
		if !strings.HasPrefix(plain[i], "- ") {
			continue
		}
		n++
		for i+1 < len(plain) && plain[i+1] != strings.TrimLeft(plain[i+1], " \t") {
			i++
			out = append(out, ls[start+1+i])
		}
		for _, r := range covered[n] {
			out = append(out, "  - User check, recorded "+stamp(r)+": "+r.UserCheck.Why)
		}
	}
	if len(gone) > 0 {
		out = append(trimBlankEnd(out), "")
		for _, r := range gone {
			out = append(out, fmt.Sprintf("The user check recorded %s covers no criterion: the brief no longer has \"%s\".", stamp(r), r.UserCheck.Criterion))
		}
		out = append(out, "")
	}
	return append(out, ls[end:]...)
}
