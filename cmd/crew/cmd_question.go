package main

import (
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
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
	switch st := t.Status(); {
	case st == Draft && split:
		return Question{}, fail("%s is a draft: only a worker proposes to split its branch", t.ID())
	case st == Draft:
		return Question{Kind: QuestionParked, Asker: leadOf(t), For: "user"}, nil
	case !st.InFlight():
		return Question{}, fail("%s is '%s': a question is asked on a draft, to park it, or by the worker of a task in flight", t.ID(), st)
	}
	q := workersQuestion(t)
	if split {
		q.Kind = QuestionSplit
	}
	return q, nil
}

// workersQuestion is a question from t's worker. The caller gives its text.
func workersQuestion(t Task) Question {
	return Question{Kind: QuestionWorker, Asker: "worker", For: reportsTo(t)}
}

// reportsTo is who hears what t's worker asks, and reads a spike's report: the
// goal lead of a task in a goal, and the user otherwise.
func reportsTo(t Task) string {
	if t.Goal() != "" {
		return "goal-lead"
	}
	return "user"
}

// leadOf is the lead who runs t, as a question names them: the goal lead of a
// task in a goal, and the lead otherwise.
func leadOf(t Task) string {
	if t.Goal() != "" {
		return "goal-lead"
	}
	return "lead"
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

const answerUse = `crew answer TASK QUESTION "<answer>"`

// crew answer TASK QUESTION "<answer>": settles an open question with its
// answer, which may run to several lines, and ticks its item under Open
// questions. The driver's split question takes a choice, --split or --review,
// and any words with it (answerGiven).
//
// No command puts a task in its first step yet, so nothing asks that question, and
// crew help and the fish completions don't name its options.
func cmdAnswer(c *Crew, args []string) error {
	if len(args) != 3 && len(args) != 4 {
		return usage(answerUse)
	}
	t, err := c.resolveTask(args[0])
	if err != nil {
		return err
	}
	id := args[1]
	if err := c.lock(); err != nil {
		return err
	}
	records, q, err := t.openQuestion(id)
	if err != nil {
		return err
	}
	answer, err := answerGiven(t, q, args[2:])
	if err != nil {
		return err
	}
	r := newRecord("crew answer", records)
	r.Payload = answer
	if err := t.AddRecords(r); err != nil {
		return err
	}
	if err := t.tickQuestion(id); err != nil {
		return err
	}
	first, _, _ := strings.Cut(answer.said(), "\n")
	t.Log("Answered question " + id + ": " + first)
	c.commit("answer " + t.ID())
	fmt.Printf("settled %s; %d question(s) still open\n", id, openItems(items(append(records, r), kindQuestion)))
	return nil
}

// answerGiven is the answer to t's question q that given holds, crew answer's
// arguments after the question's ID. Every question takes any words, in one
// argument, but the driver's split question. That one takes a choice, with or
// without words, and crew never works the choice out from the words.
func answerGiven(t Task, q Item, given []string) (*Answered, error) {
	if q.wantsChoice() {
		choice, words := choiceIn(given)
		if choice == "" {
			return nil, fail("%s asks whether to split the branch, and this answer doesn't say which it chooses. Nothing is recorded, and the question still waits. %s", q.ID, howToChoose(t, q.ID))
		}
		return &Answered{Question: q.ID, Text: words, Choice: choice}, nil
	}
	if len(given) != 1 {
		return nil, usage(answerUse)
	}
	words := strings.TrimSpace(given[0])
	if words == "" {
		return nil, fail("give the answer that settles %s", q.ID)
	}
	return &Answered{Question: q.ID, Text: words}, nil
}

// wantsChoice says whether q is a split question the driver asked, which it
// moves the task by. A worker asks one too, with crew ask --split, but reads its
// answer itself, so that one takes any words. Only who wrote the record differs.
func (q Item) wantsChoice() bool {
	return q.Question().Kind == QuestionSplit && q.By == byCrewDrive
}

// choiceOptions are crew answer's options for the driver's split question.
var choiceOptions = map[string]worker.SplitChoice{"--split": worker.ChoseSplit, "--review": worker.ChoseReview}

// choiceIn is the choice given makes and the words beside it. The choice is
// empty when given makes none, or more than one.
func choiceIn(given []string) (choice worker.SplitChoice, words string) {
	for _, arg := range given {
		switch option, ok := choiceOptions[arg]; {
		case !ok:
			words = strings.TrimSpace(arg)
		case choice != "":
			return "", ""
		default:
			choice = option
		}
	}
	return choice, words
}

// howToChoose tells whoever answers the driver's split question, with the ID
// question, what the choices are and how to give one.
func howToChoose(t Task, question string) string {
	answer, lead := "crew answer "+t.ID()+" "+question, roleName(leadOf(t))
	return "Give the choice, and in quotes after it anything you want to say:\n" +
		answer + " --split: the " + lead + " opens the pieces as tasks and abandons this one. What you say reaches the " + lead + ".\n" +
		answer + " --review: the branch is reviewed as it is. What you say is for its worker."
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
