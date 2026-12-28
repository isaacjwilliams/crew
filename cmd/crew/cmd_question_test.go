package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// crew ask works out from the task who asks and who it waits on: a worker's
// question and split proposal wait on the goal lead in a goal and on the user
// outside one, and a draft's question parks it for the user.
func TestAskedOnWorksOutWhoAsksAndWhoItWaitsOn(t *testing.T) {
	for _, c := range []struct {
		status, goal string
		split        bool
		want         string
	}{
		{"working", "002-g", false, "worker worker goal-lead"},
		{"working", "002-g", true, "split worker goal-lead"},
		{"needs-input", "", false, "worker worker user"},
		{"pr-open", "", true, "split worker user"},
		{"draft", "002-g", false, "parked goal-lead user"},
		{"draft", "", false, "parked lead user"},
	} {
		task := learnTask(t, fmt.Sprintf("---\nid: 1\nstatus: %s\ngoal: %s\n---\n## Open questions\n\n## Log\n", c.status, c.goal))
		q, err := askedOn(task, c.split)
		if err != nil {
			t.Errorf("askedOn(%s, goal %q, split %v) = %v", c.status, c.goal, c.split, err)
			continue
		}
		if got := fmt.Sprintf("%s %s %s", q.Kind, q.Asker, q.For); got != c.want {
			t.Errorf("askedOn(%s, goal %q, split %v) = %s, want %s", c.status, c.goal, c.split, got, c.want)
		}
	}
}

func TestAskedOnRefusesAFinishedTaskAndASplitOnADraft(t *testing.T) {
	for _, c := range []struct {
		status string
		split  bool
		want   string
	}{
		{"merged", false, "001-a is 'merged': a question is asked on a draft, to park it, or by the worker of a task in flight"},
		{"ready", false, "001-a is 'ready': a question is asked on a draft, to park it, or by the worker of a task in flight"},
		{"draft", true, "001-a is a draft: only a worker proposes to split its branch"},
	} {
		task := learnTask(t, "---\nid: 1\nstatus: "+c.status+"\n---\n## Open questions\n\n## Log\n")
		if _, err := askedOn(task, c.split); err == nil || err.Error() != c.want {
			t.Errorf("askedOn(%s, split %v) = %v, want %q", c.status, c.split, err, c.want)
		}
	}
}

func TestAskedLineSaysWhoWasAskedAndTheQuestionsFirstLine(t *testing.T) {
	for _, c := range []struct {
		q    Question
		want string
	}{
		{Question{Kind: QuestionWorker, For: "user", Text: "Which tier?\n\nA: gold.\nB: silver."}, "Asked the user: Which tier? (question 1a2b3c4d)"},
		{Question{Kind: QuestionSplit, For: "goal-lead", Text: "Split it in two?"}, "Asked the goal lead: Split it in two? (question 1a2b3c4d)"},
		{Question{Kind: QuestionParked, For: "user", Text: "Add a table?"}, "Parked: Add a table? (question 1a2b3c4d)"},
	} {
		if got := (Record{ID: "1a2b3c4d", Payload: &c.q}).askedLine(); got != c.want {
			t.Errorf("askedLine() = %q, want %q", got, c.want)
		}
	}
}

func TestAskLogsTheQuestion(t *testing.T) {
	r := newRecorder(t, ledgerFormat)
	if err := r.task.Set("status", "working"); err != nil {
		t.Fatal(err)
	}
	id, err := r.run(t, cmdAsk, testTask, "Which tier?")
	if err != nil {
		t.Fatal(err)
	}
	log, err := r.task.read()
	if err != nil {
		t.Fatal(err)
	}
	want := " — Asked the user: Which tier?" + questionMarker(strings.TrimSpace(id))
	if last := log[len(log)-1]; !strings.HasSuffix(last, want) {
		t.Errorf("crew ask logged %q, want it to end %q", last, want)
	}
}

// crew answer takes any words for a question crew ask opened, a split proposal
// too, words that look like an option among them, and records them whole.
func TestAnswerTakesAnyWordsForAQuestionCrewAskOpened(t *testing.T) {
	for _, ask := range [][]string{{testTask, "Which tier?"}, {testTask, "--split", "Split it in two?"}} {
		for _, answer := range []string{"yes, split it", "no", "--split", "--review", "Split as proposed.\nPiece 1 takes the docs too."} {
			r := newRecorder(t, ledgerFormat)
			if err := r.task.Set("status", "working"); err != nil {
				t.Fatal(err)
			}
			id, err := r.run(t, cmdAsk, slices.Clone(ask)...)
			if err != nil {
				t.Fatal(err)
			}
			id = strings.TrimSpace(id)
			out, err := r.run(t, cmdAnswer, testTask, id, answer)
			if want := "settled " + id + "; 0 question(s) still open\n"; err != nil || out != want {
				t.Errorf("crew answer %q to %q printed %q, %v, want %q", answer, ask, out, err, want)
				continue
			}
			records := recordsAfter(t, r.task, 0)
			if got := *records[len(records)-1].Answered(); got != (Answered{Question: id, Text: answer}) {
				t.Errorf("crew answer %q to %q recorded %+v, want the words whole", answer, ask, got)
			}
		}
	}
}

// Words after an option were never part of an answer, so crew answer refuses
// them for a question crew ask opened.
func TestAnswerToAQuestionCrewAskOpenedIsOneArgument(t *testing.T) {
	r := newRecorder(t, ledgerFormat)
	if err := r.task.Set("status", "working"); err != nil {
		t.Fatal(err)
	}
	id, err := r.run(t, cmdAsk, testTask, "--split", "Split it in two?")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.run(t, cmdAnswer, testTask, strings.TrimSpace(id), "--split", "with one change")
	if want := usage(`crew answer TASK QUESTION [--split|--review] "<answer>"`).Error(); err == nil || err.Error() != want {
		t.Errorf("crew answer with an option and words = %v, want %s", err, want)
	}
}

// The driver's split question takes a choice alone or with words, which are
// recorded whole beside it, even when they contradict it. An answer without
// one choice records nothing, leaves the question open, and tells whoever gave
// it how to give one.
func TestAnswerToTheDriversSplitQuestionNeedsAChoice(t *testing.T) {
	const change = "with one change: piece 1 also takes the docs.\nThe rest is right."
	for _, c := range []struct {
		given  []string
		choice worker.SplitChoice // "" when the answer is refused
		words  string
	}{
		{[]string{"--split"}, worker.ChoseSplit, ""},
		{[]string{"--split", change}, worker.ChoseSplit, change},
		{[]string{"--review"}, worker.ChoseReview, ""},
		{[]string{"--review", "say in its description why it's this long"}, worker.ChoseReview, "say in its description why it's this long"},
		{[]string{"--split", "no, review it as it is"}, worker.ChoseSplit, "no, review it as it is"},
		{[]string{"yes, but not the docs", "--review"}, worker.ChoseReview, "yes, but not the docs"},
		{[]string{"yes, split it"}, "", ""},
		{[]string{"no"}, "", ""},
		{[]string{""}, "", ""},
		{[]string{"split", "as proposed"}, "", ""},
		{[]string{"--split", "--review"}, "", ""},
	} {
		r := newRecorder(t, ledgerFormat)
		asked, err := r.task.ask(byCrewDrive, Question{Kind: QuestionSplit, Asker: "worker", For: "user", Text: "Split it in two?"})
		if err != nil {
			t.Fatal(err)
		}
		id := asked[0].ID
		_, err = r.run(t, cmdAnswer, append([]string{testTask, id}, c.given...)...)
		after := recordsAfter(t, r.task, 1)
		if c.choice == "" {
			want := id + " asks whether to split the branch, and this answer doesn't say which it chooses. Nothing is recorded, and the question still waits. " +
				"Give the choice, and in quotes after it anything you want to say:\n" +
				"crew answer " + testTask + " " + id + " --split: the lead opens the pieces as tasks and abandons this one. What you say reaches the lead.\n" +
				"crew answer " + testTask + " " + id + " --review: the branch is reviewed as it is. What you say is for its worker."
			if err == nil || err.Error() != want || len(after) > 0 {
				t.Errorf("crew answer %q = %v, recording %v; want no record, and\n%s", c.given, err, after, want)
			}
			continue
		}
		if err != nil || len(after) != 1 || *after[0].Answered() != (Answered{Question: id, Text: c.words, Choice: c.choice}) {
			t.Errorf("crew answer %q = %v, recording %v; want the choice %s and the words %q", c.given, err, after, c.choice, c.words)
		}
	}
}

func TestAnAnswerIsShownWithItsChoice(t *testing.T) {
	for _, c := range []struct {
		answer Answered
		want   string
	}{
		{Answered{Text: "Gold."}, "Gold."},
		{Answered{Choice: worker.ChoseSplit}, "split"},
		{Answered{Choice: worker.ChoseReview, Text: "Say why."}, "review: Say why."},
	} {
		if got := c.answer.said(); got != c.want {
			t.Errorf("%+v is shown as %q, want %q", c.answer, got, c.want)
		}
	}
}
