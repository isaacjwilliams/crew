package main

import (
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

// userChecks are the user_check records among records, each under the number
// of the criterion it covers now: the one whose first line it holds, wherever
// the criteria put it. One whose criterion the brief no longer has is under 0.
func userChecks(criteria []string, records []Record) map[int][]Record {
	checks := map[int][]Record{}
	for _, r := range records {
		if r.UserCheck != nil {
			n := slices.Index(criteria, r.UserCheck.Criterion) + 1
			checks[n] = append(checks[n], r)
		}
	}
	return checks
}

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
