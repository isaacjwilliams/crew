package main

import (
	"os"
	"testing"
)

// Lines typed into a task file by hand, in crew's old wordings and in others,
// are context for people: they open, settle, route and time no question.
func TestHandTypedLinesDecideNothing(t *testing.T) {
	task := learnTask(t, "---\nstatus: working\ngoal: 001-g\n---\n# A\n\n"+
		"## Open questions\n"+
		"- [ ] Which way? A or B.\n"+
		"- [x] Done already?\n"+
		"- [ ] Its worker's turn ended mid-task again after a nudge, with no new commit (the branch is still at abc1234) and no change of status.\n"+
		"- [ ] CI is still red on abc1234 after 2 CI rounds the branch caused (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again.\n"+
		"- [x] CI is still red on def5678 after 2 CI rounds the branch caused (MAX_CI_FIXES=2): test.\n"+
		"- [ ] @bob commented on PR #12, comment 5\n"+
		"\n## Log\n"+
		"- 2026-11-10 09:00 — status → needs-input\n"+
		"- 2026-11-10 09:30 — 1 collaborator comment(s) recorded under Open questions for the user\n"+
		"- 2026-11-10 10:00 — CI still red on abc1234 after 2 CI rounds the branch caused; recorded under Open questions for the user\n"+
		"- 2026-11-10 10:30 — For the user: which name?\n"+
		"- 2026-11-10 12:00 — status → merged\n")
	before, err := os.ReadFile(task.Path)
	if err != nil {
		t.Fatal(err)
	}

	if open, err := task.OpenQuestions(); len(open) > 0 || err != nil {
		t.Errorf("OpenQuestions = %d, %v; want none", len(open), err)
	}
	// What tick's needs-input, nudge's hold-back and status's folds go by.
	if task.MayHaveOpenQuestions() {
		t.Error("MayHaveOpenQuestions = true, want false")
	}
	// What status and the merge check show.
	if got := questionsNote(task); got != (wording{}) {
		t.Errorf("questionsNote = %+v, want nothing", got)
	}
	if ids, err := unroutedQuestions(task); len(ids) > 0 || err != nil {
		t.Errorf("unroutedQuestions = %v, %v; want none", ids, err)
	}
	for _, head := range []string{"abc1234", "def5678"} {
		if reported, err := task.CIReported(head); reported || err != nil {
			t.Errorf("CIReported(%s) = %v, %v; want false", head, reported, err)
		}
	}
	if s, err := statsOf(task, history{}); s.questionWait != 0 || err != nil {
		t.Errorf("statsOf's questionWait = %v, %v; want none", s.questionWait, err)
	}
	if err := task.SettleNudgeQuestions("new commit def5678"); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(task.Path); string(after) != string(before) {
		t.Errorf("SettleNudgeQuestions changed the file:\n%s", after)
	}
}
