package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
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
	if want := usage(`crew answer TASK QUESTION "<answer>"`).Error(); err == nil || err.Error() != want {
		t.Errorf("crew answer with an option and words = %v, want %s", err, want)
	}
}
