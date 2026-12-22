package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// answerOpen answers the task's one open question, as crew answer would.
func answerOpen(t *testing.T, task Task, answer string) {
	t.Helper()
	open, err := task.OpenQuestions()
	if err != nil || len(open) != 1 {
		t.Fatalf("the task's open questions are %+v, %v, want one", open, err)
	}
	add(t, task, Record{Payload: &Answered{Question: open[0].ID, Text: answer}})
}

// told is a rerun's prompt for step, with what each earlier call left it to know.
func told(step worker.Step, parts ...string) string {
	prompt := testPrompt(step.Name())
	for _, p := range parts {
		prompt += "\n\n" + p
	}
	return prompt
}

// An answer runs the step that asked again, told every question the step has
// asked and its answer.
func TestDriverRunsAStepAgainOnceItsQuestionIsAnswered(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.AddressingObserver{}
	task := f.taskAt(t, step)
	a := watched(t, agenttest.Returns(asks), agenttest.Returns(`{"question":"Rename it too?"}`), agenttest.Returns(addressed), agenttest.Returns(asks))
	for _, answer := range []string{"Drop it.", "Leave the name."} {
		if err := f.driveWith(task, a); err != nil {
			t.Fatal(err)
		}
		answerOpen(t, task, answer)
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	first := "This step asked a question:\nKeep the old flag?\nI'd drop it.\n\nThe answer:\nDrop it."
	second := "This step asked a question:\nRename it too?\n\nThe answer:\nLeave the name."
	want := []string{told(step), told(step, first), told(step, first, second), told(worker.SecurityReviewing{})}
	if len(a.started) != len(want) {
		t.Fatalf("the driver started %d calls, want %d", len(a.started), len(want))
	}
	for i, w := range want {
		if a.started[i].Prompt != w {
			t.Errorf("call %d was told\n%s\nwant\n%s", i+1, a.started[i].Prompt, w)
		}
	}
}
