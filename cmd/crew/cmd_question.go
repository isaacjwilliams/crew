package main

import (
	"fmt"
	"slices"
	"strings"
)

func init() {
	addCommand("ask", cmdAsk)
	addHelp(helpEntry{
		section: helpTasks,
		order:   50,
		usage:   `crew ask TASK [--split] "<question>"`,
		text: `Open a question; prints its ID. On a draft, a
lead parks it for you; on a task in flight, its
worker asks its goal lead, or you outside a goal.
--split proposes smaller pieces for the branch`,
	})
}

// crew ask TASK [--split] "<question>": opens a question on the task, and prints
// its ID. Who asked it, and who it waits on, come from the task. On a draft it's
// a lead parking the draft for the user: the goal lead in a goal, the lead
// outside one. On a task in flight it's the worker's, for its goal lead in a
// goal and the user outside one; --split makes it a proposal to split the
// worker's branch into smaller pieces.
func cmdAsk(c *Crew, args []string) error {
	const use = `crew ask TASK [--split] "<question>"`
	split := len(args) == 3 && args[1] == "--split"
	if split {
		args = slices.Delete(args, 1, 2)
	}
	if len(args) != 2 {
		return usage(use)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	text := strings.TrimSpace(args[1])
	if text == "" {
		return fail("say what the question is")
	}
	if err := c.lock(); err != nil {
		return err
	}
	q, err := askedOn(t, split)
	if err != nil {
		return err
	}
	q.Text = text
	rs, err := t.ask("crew ask", q)
	if err != nil {
		return fail("%v", err)
	}
	t.Log(rs[0].askedLine())
	c.commit("ask " + t.ID())
	fmt.Println(rs[0].ID)
	return nil
}

// askedOn is the question crew ask opens on the task, but for its text: a lead
// parking a draft, or the task's worker asking.
func askedOn(t Task, split bool) (Question, error) {
	st, inGoal := t.Status(), t.Goal() != ""
	switch {
	case st == Draft && split:
		return Question{}, fail("%s is a draft: only a worker proposes to split its branch", t.ID())
	case st == Draft:
		q := Question{Kind: QuestionParked, Asker: "lead", For: "user"}
		if inGoal {
			q.Asker = "goal-lead"
		}
		return q, nil
	case !st.InFlight():
		return Question{}, fail("%s is '%s': a question is asked on a draft, to park it, or by the worker of a task in flight", t.ID(), st)
	}
	q := workersQuestion(t)
	if split {
		q.Kind = QuestionSplit
	}
	return q, nil
}

// workersQuestion is a question from t's worker, for the goal lead of a task in
// a goal and the user otherwise. The caller gives its text.
func workersQuestion(t Task) Question {
	q := Question{Kind: QuestionWorker, Asker: "worker", For: "user"}
	if t.Goal() != "" {
		q.For = "goal-lead"
	}
	return q
}

// askedLine is a question's line in the Log: who it was asked, and its first
// line.
func (r Record) askedLine() string {
	q := r.Question()
	first, _, _ := strings.Cut(q.Text, "\n")
	if q.Kind == QuestionParked {
		return "Parked: " + first + questionMarker(r.ID)
	}
	return "Asked the " + roleName(q.For) + ": " + first + questionMarker(r.ID)
}

func init() {
	addCommand("hand-on", cmdHandOn)
	addHelp(helpEntry{
		section: helpTasks,
		order:   60,
		usage:   `crew hand-on TASK QUESTION "<why>"`,
		text:    `Leave an open question for you, saying why`,
	})
}

// crew hand-on TASK QUESTION "<why>": leaves an open question for the user,
// saying why it's theirs to answer. The question stays open.
func cmdHandOn(c *Crew, args []string) error {
	if len(args) != 3 {
		return usage(`crew hand-on TASK QUESTION "<why>"`)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	id, why := args[1], oneLine(args[2])
	if why == "" {
		return fail("say why %s is the user's to answer", id)
	}
	if err := c.lock(); err != nil {
		return err
	}
	records, q, err := t.openQuestion(id)
	if err != nil {
		return err
	}
	if q.WaitsOn() == "user" {
		return fail("%s already waits on the user", id)
	}
	r := newRecord("crew hand-on", records)
	r.Payload = &HandedOn{Question: id, Why: why}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	t.Log("For the user: " + why)
	c.commit("hand-on " + t.ID())
	fmt.Printf("handed %s on to the user\n", id)
	return nil
}

func init() {
	addCommand("answer", cmdAnswer)
	addHelp(helpEntry{
		section: helpTasks,
		order:   70,
		usage:   `crew answer TASK QUESTION "<answer>"`,
		text:    `Settle an open question with its answer`,
	})
}

// crew answer TASK QUESTION "<answer>": settles an open question with its
// answer, which may run to several lines, and ticks its item under Open
// questions.
func cmdAnswer(c *Crew, args []string) error {
	if len(args) != 3 {
		return usage(`crew answer TASK QUESTION "<answer>"`)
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
	records, _, err := t.openQuestion(id)
	if err != nil {
		return err
	}
	r := newRecord("crew answer", records)
	r.Payload = &Answered{Question: id, Text: answer}
	if err := t.AddRecords(r); err != nil {
		return err
	}
	if err := t.tickQuestion(id); err != nil {
		return err
	}
	first, _, _ := strings.Cut(answer, "\n")
	t.Log("Answered question " + id + ": " + first)
	c.commit("answer " + t.ID())
	fmt.Printf("settled %s; %d question(s) still open\n", id, openItems(items(append(records, r), kindQuestion)))
	return nil
}

// openQuestion is the task's records and its question id, which is still open.
func (t Task) openQuestion(id string) ([]Record, Item, error) {
	records, err := t.Records()
	if err != nil {
		return nil, Item{}, fail("%v", err)
	}
	questions := items(records, kindQuestion)
	i := slices.IndexFunc(questions, func(q Item) bool { return q.ID == id })
	if i < 0 {
		return nil, Item{}, fail("%s has no question %s (crew show %s lists them)", t.ID(), id, t.ID())
	}
	if !questions[i].Open() {
		return nil, Item{}, fail("%s is already settled, on %s", id, questions[i].Settled()[0].At.Local().Format(logTime))
	}
	return records, questions[i], nil
}
