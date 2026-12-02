package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// A task whose worker stalled again, so crew nudge asked the lead, with each
// kind of question someone else may ask beside it. after is what the Log says
// after the question, one line each.
func nudgeQuestionTask(t *testing.T, after ...string) Task {
	text := "---\nid: 1\nstatus: needs-input\n---\n## Open questions\n" +
		"- [ ] Which way? A or B.\n" +
		"- [ ] Its worker's turn ended mid-task again after a nudge, with no new commit.\n" +
		"- [ ] CI still red on abc1234\n" +
		"- [ ] Comment from a collaborator\n\n## Log\n" +
		"- 2026-11-24 16:00 — status → working\n" +
		"- 2026-11-24 16:30 — nudge: stalled again at aaa1111; for the lead\n" +
		"- 2026-11-24 16:30 — status → needs-input\n"
	for _, l := range after {
		text += "- 2026-11-24 17:00 — " + l + "\n"
	}
	return Task{docWith(t, text)}
}

// openNudgeQuestions is how many of the task's open questions are nudge
// questions.
func openNudgeQuestions(t *testing.T, task Task) int {
	t.Helper()
	open, err := task.OpenQuestions()
	if err != nil {
		t.Fatal(err)
	}
	return len(ofKind(open, QuestionNudge))
}

func TestSettleNudgeQuestionsLeavesOthersOpen(t *testing.T) {
	task := learnTask(t, "---\nid: 1\nstatus: needs-input\n---\n## Open questions\n\n## Log\n")
	rs, err := task.ask("test",
		Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Its worker's turn ended mid-task again after a nudge, with no new commit."},
		Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #7\n> Why not a scan?"})
	if err != nil {
		t.Fatal(err)
	}
	nudge, comment := rs[0], rs[1]
	if n := openNudgeQuestions(t, task); n != 1 {
		t.Fatalf("open nudge questions = %d, want 1", n)
	}
	if err := task.SettleNudgeQuestions("new commit bbb2222"); err != nil {
		t.Fatal(err)
	}
	if n := openNudgeQuestions(t, task); n != 0 {
		t.Errorf("open nudge questions = %d after settling, want 0", n)
	}
	want := "- [x] Its worker's turn ended mid-task again after a nudge, with no new commit. Settled: new commit bbb2222. (question " + nudge.ID + ")"
	if !strings.Contains(contents(t, task.Doc), want) {
		t.Errorf("the settled question isn't marked as settled:\n%s", contents(t, task.Doc))
	}
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, q := range questions {
		state := "open"
		for _, a := range q.Settled() {
			state = a.By + ": " + a.Answered().Text
		}
		got = append(got, q.ID+" "+state)
	}
	if want := []string{nudge.ID + " crew settle: The worker moved on: new commit bbb2222.", comment.ID + " open"}; !slices.Equal(got, want) {
		t.Errorf("questions after settling = %q, want %q", got, want)
	}
}

// crew settle settles every open nudge question, whatever was done to its item
// by hand: an item ticked or removed settles nothing. It ticks the items it
// finds unticked, and leaves an item typed by hand in a nudge's words, which
// is no question, as it is.
func TestSettleNudgeQuestionsSettlesEveryOpenOneWhateverItsItem(t *testing.T) {
	typed := "- [ ] Its worker's turn ended mid-task again after a nudge, with no new commit (the branch is still at abc1234) and no change of status."
	task := learnTask(t, "---\nid: 1\nstatus: needs-input\n---\n## Open questions\n"+typed+"\n\n## Log\n")
	nudge := Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Its worker's turn ended mid-task again after a nudge, with no new commit."}
	rs, err := task.ask("test", nudge, nudge, nudge)
	if err != nil {
		t.Fatal(err)
	}
	ticked, removed, open := rs[0], rs[1], rs[2]
	var kept []string
	for _, l := range splitLines(contents(t, task.Doc)) {
		switch itemQuestion(l) {
		case ticked.ID:
			l = "- [x]" + strings.TrimPrefix(l, "- [ ]")
		case removed.ID:
			continue
		}
		kept = append(kept, l)
	}
	if err := os.WriteFile(task.Path, []byte(strings.Join(kept, "\n")+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := task.SettleNudgeQuestions("new commit bbb2222"); err != nil {
		t.Fatal(err)
	}
	if n := openNudgeQuestions(t, task); n != 0 {
		t.Errorf("open nudge questions = %d after settling, want none", n)
	}
	items := ""
	for _, l := range splitLines(contents(t, task.Doc)) {
		if id := itemQuestion(l); id != "" {
			items += l[:5] + " " + id + "\n"
		}
	}
	if want := "- [x] " + ticked.ID + "\n- [x] " + open.ID + "\n"; items != want {
		t.Errorf("items after settling:\n%swant the one ticked by hand as it was, and the open one ticked:\n%s(removed: %s)", items, want, removed.ID)
	}
	if !slices.Contains(splitLines(contents(t, task.Doc)), typed) {
		t.Errorf("the item typed by hand was changed:\n%s", contents(t, task.Doc))
	}
}
