package main

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
)

// A goal lead is sent its workers' questions, and never the ones crew records
// for the user: a collaborator's comment, or CI still red past MAX_CI_FIXES.
func TestWorkerQuestionsLeaveOutTheUsers(t *testing.T) {
	task := Task{docWith(t, "## Open questions\n"+
		"- [ ] Should the export include archived seasons?\n"+
		"- [ ] @bob commented on PR #12, comment 5 — [link](u5)\n"+
		"- [ ] CI is still red on ccc3333 after 2 CI rounds (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again.\n"+
		"- [x] An answered question\n\n## Log\n")}
	if got, want := workerQuestions(task.lines()).text, "- [ ] Should the export include archived seasons?"; got != want {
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
	questions, ok := unroutedQuestions(file(""))
	if questions.sum() != want || !ok {
		t.Errorf("unroutedQuestions = %q, %v; want %q to send", questions.sum(), ok, want)
	}
	if _, ok := unroutedQuestions(file(want)); ok {
		t.Error("questions whose checksum questions_routed holds would be sent again")
	}
}

// goalTask makes testCrew's task one of goal 001-g, which is running, and
// whose goal lead g1 is idle: crew goal followup can send it what's waiting.
func (f testCrew) goalTask(t *testing.T) (Goal, Task) {
	t.Helper()
	writeFile(t, f.Crew, "{}\n", "lead", ".claude", "settings.json")
	writeFile(t, f.Crew, "---\nid: 001-g\nproject: p\nstatus: running\nlead_job: g1\nlead_session: g1-session\n---\n# g\n\n## Goal\n> Do it.\n\n## Log\n",
		"projects", "p", "goals", "001-g.md")
	f.fakes.claude.Jobs = []fakeJob{{ID: "g1", State: "idle", SessionID: "g1-session"}}
	return Goal{Doc{f.path("projects", "p", "goals", "001-g.md")}}, f.task(t, "goal: 001-g")
}

// opened opens a question on the task, as crew ask, crew feedback, crew ci-fix
// or crew nudge would, and returns its ID.
func opened(t *testing.T, task Task, q Question) string {
	t.Helper()
	rs, err := task.ask("test", q)
	if err != nil {
		t.Fatal(err)
	}
	return rs[0].ID
}

// sentToGoalLead is the IDs of the questions the task's records say were sent
// to the goal lead, one for each record, oldest first.
func sentToGoalLead(t *testing.T, task Task) []string {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range records {
		if r.Routed != nil {
			ids = append(ids, r.Routed.Question)
		}
	}
	return ids
}

// A goal lead is sent its workers' questions, a split proposal and a nudge
// question among them, and each one is recorded as sent once: a question
// whose item was ticked by hand, a collaborator's comment and red CI aren't
// sent, so they aren't recorded. A question left open goes again with a new
// one, but is recorded only the first time. Sending settles none of them.
func TestGoalFollowupRecordsTheQuestionsItSent(t *testing.T) {
	f := newTestCrew(t, "git")
	g, task := f.goalTask(t)
	worker := func(text string) Question {
		return Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: text}
	}
	header := opened(t, task, worker("Which header style? A or B."))
	split := opened(t, task, Question{Kind: QuestionSplit, Asker: "worker", For: "goal-lead", Text: "Split the branch in two?"})
	nudge := opened(t, task, Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: nudgeQuestionStart + ": stuck or done?"})
	commented := opened(t, task, worker("Which API? <!-- the old one\n-->"))
	ticked := opened(t, task, worker("Ticked by hand?"))
	opened(t, task, collaboratorQuestion(ghComment{User: &struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	}{Login: "bob"}, Body: "Can it page?"}, "commented on PR #12"))
	opened(t, task, Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "ccc3333",
		Text: ciStillRedOn + "ccc3333 after 2 CI rounds the branch caused (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again."})
	writeFile(t, f.Crew, strings.Replace(contents(t, task.Doc), "- [ ] Ticked by hand?", "- [x] Ticked by hand?", 1), "projects", "p", "tasks", testTask+".md")

	if err := f.goalFollowup(g); err != nil {
		t.Fatal(err)
	}
	if got, want := sentToGoalLead(t, task), []string{header, split, nudge, commented}; !slices.Equal(got, want) {
		t.Errorf("recorded as sent %v; want the worker's, the split proposal, the nudge and the comment-opened item, %v (ticked by hand: %s)", got, want, ticked)
	}

	f.fakes.claude.Jobs = []fakeJob{{ID: "g1", State: "idle", SessionID: "g1-session"}}
	port := opened(t, task, worker("Which port?"))
	if err := f.goalFollowup(g); err != nil {
		t.Fatal(err)
	}
	if got, want := sentToGoalLead(t, task), []string{header, split, nudge, commented, port}; !slices.Equal(got, want) {
		t.Errorf("after a new question, recorded as sent %v; want each question once, the new one last, %v", got, want)
	}
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range questions {
		if !q.Open() {
			t.Errorf("question %s (%s) was settled; sending it should leave it open", q.ID, q.Question.Kind)
		}
	}
}

// Before crew migrate, crew can't record a question as sent, but the goal lead
// is sent it all the same, once, and crew says why it wasn't recorded. crew
// migrate records it from questions_routed.
func TestGoalFollowupSendsBeforeMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	g, task := f.goalTask(t)
	opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which header style?"})
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}

	said := watchTerminal(t)
	err := f.goalFollowup(g)
	out := said()
	if err != nil || len(f.fakes.claude.Launches) != 1 {
		t.Fatalf("followup gave %v after %d launch(es); want the question sent to the goal lead", err, len(f.fakes.claude.Launches))
	}
	if !strings.Contains(out, "can't record that its questions were sent to the goal lead") || !strings.Contains(out, "crew migrate") {
		t.Errorf("followup said:\n%s\nwant why it couldn't record the question as sent, naming crew migrate", out)
	}
	if b, _ := os.ReadFile(task.RecordsPath()); strings.Contains(string(b), `"routed"`) {
		t.Errorf("followup recorded a question as sent before crew migrate:\n%s", b)
	}

	f.fakes.claude.Jobs = []fakeJob{{ID: "g1", State: "idle", SessionID: "g1-session"}}
	said = watchTerminal(t)
	err = f.goalFollowup(g)
	said()
	var quiet *exitError
	if !errors.As(err, &quiet) || quiet.code != 3 || len(f.fakes.claude.Launches) != 1 {
		t.Errorf("followup again gave %v after %d launch(es); want nothing new, and the question not sent twice", err, len(f.fakes.claude.Launches))
	}
}
