package main

import "testing"

// A goal lead is sent its workers' questions once, from the records alone: a
// typed line isn't one, a question for the user isn't sent, and one the goal
// lead handed on isn't sent again.
func TestUnroutedQuestionsComeFromRecords(t *testing.T) {
	task := learnTask(t, "---\ngoal: 001-g\nstatus: working\n---\n## Open questions\n- [ ] Typed by hand?\n\n## Log\n")
	if id, ok := unroutedQuestions(task); ok {
		t.Fatalf("unroutedQuestions with only a typed line = %s; want none", id)
	}
	rs, err := task.ask("test",
		Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Should the export include archived seasons?"},
		Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #12"},
		Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "ccc3333", Text: "CI is still red on ccc3333."})
	if err != nil {
		t.Fatal(err)
	}
	if id, ok := unroutedQuestions(task); !ok || id != rs[0].ID {
		t.Fatalf("unroutedQuestions = %s, %v; want %s", id, ok, rs[0].ID)
	}
	task.Set("questions_routed", rs[0].ID)
	if id, ok := unroutedQuestions(task); ok {
		t.Errorf("unroutedQuestions once sent = %s; want none", id)
	}
	records, _ := task.Records()
	h := newRecord("test", records)
	h.HandedOn = &HandedOn{Question: rs[0].ID, Why: "The user owns the export."}
	if err := task.AddRecords(h); err != nil {
		t.Fatal(err)
	}
	task.Set("questions_routed", "")
	if id, ok := unroutedQuestions(task); ok {
		t.Errorf("unroutedQuestions with the question handed on = %s; want none", id)
	}
}
