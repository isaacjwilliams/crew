package main

import "testing"

// A goal lead is sent its workers' questions, and never the ones crew records
// for the user: a collaborator's comment, or CI still red past MAX_CI_FIXES.
func TestWorkerQuestionsLeaveOutTheUsers(t *testing.T) {
	task := Task{docWith(t, "## Open questions\n"+
		"- [ ] Should the export include archived seasons?\n"+
		"- [ ] @bob commented on PR #12, comment 5 — [link](u5)\n"+
		"- [ ] CI is still red on ccc3333 after 2 CI rounds (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again.\n"+
		"- [x] An answered question\n\n## Log\n")}
	if got, want := workerQuestions(task), "- [ ] Should the export include archived seasons?"; got != want {
		t.Errorf("workerQuestions = %q, want %q", got, want)
	}
}

// questions_routed is what keeps a goal lead from being sent again a question
// it left for the user, so the value crew writes for a task's questions mustn't
// change: a task file whose questions_routed an earlier crew wrote would be sent
// again. The want is POSIX cksum of the three items' first lines with their
// comments left out, as crew has always summed them.
func TestQuestionsRoutedKeepsItsValue(t *testing.T) {
	const want = "79294697"
	file := func(routed string) Task {
		return Task{docWith(t, "---\nstatus: working\nquestions_routed: "+routed+"\n---\n# A\n\n## Open questions\n"+
			"<!-- Questions waiting on the user, one unchecked item each (\"- [ ] …\").\n     - [ ] not an item -->\n"+
			"- [ ] Which API? <!-- the old one (question aaaaaaaa)\n  - [ ] still in the comment -->\n"+
			"- [ ] Which port? (question bbbbbbbb)\n  Its second line.\n  - [ ] an indented line\n"+
			"- [ ] Asked before crew kept records? <!-- a note --> And after.\n"+
			"- [ ] @bob commented on PR #12, comment 5 — [link](u5) (question cccccccc)\n"+
			"- [ ] CI is still red on ccc3333 after 2 CI rounds (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again. (question dddddddd)\n"+
			"- [x] An answered question (question eeeeeeee)\n\n## Log\n")}
	}
	sum, ok := unroutedQuestions(file(""))
	if sum != want || !ok {
		t.Errorf("unroutedQuestions = %q, %v; want %q to send", sum, ok, want)
	}
	if _, ok := unroutedQuestions(file(want)); ok {
		t.Error("questions whose checksum questions_routed holds would be sent again")
	}
}
