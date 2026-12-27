package main

import (
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A fresh worker call is told of the task's own work, committed or not. A
// branch that holds only its parent's commits has none.
func TestAFreshWorkerCallIsToldOfTheTasksOwnWork(t *testing.T) {
	commit := func(wt gitRepo) { wt.commit("paging") }
	leave := func(wt gitRepo) { wt.write("left.txt", "") }
	for name, c := range map[string]struct {
		fields           []string
		ready            []func(wt gitRepo)
		picksUp, changes bool
	}{
		"no work":                         {},
		"commits":                         {ready: []func(gitRepo){commit}, picksUp: true},
		"uncommitted changes":             {ready: []func(gitRepo){leave}, picksUp: true, changes: true},
		"commits and uncommitted changes": {ready: []func(gitRepo){commit, leave}, picksUp: true, changes: true},
		"its parent's commits alone": {fields: []string{"base: agent/parent"}, ready: []func(gitRepo){commit, func(wt gitRepo) {
			wt.git("update-ref", "refs/remotes/origin/agent/parent", "HEAD")
		}}},
	} {
		t.Run(name, func(t *testing.T) {
			step := worker.AddressingObserver{}
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step, c.fields...)
			for _, ready := range c.ready {
				ready(gitRepo{t, task.Worktree()})
			}
			var want string
			if c.picksUp {
				want = pickUpTaskTold(task)
				if c.changes {
					want += "\n" + uncommittedChanges
				}
				want += "\n\n"
			}
			want += testPrompt(step.Name())
			if got := f.freshCallsPrompt(t, task, step, tries{}); got != want {
				t.Errorf("the call is told\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// freshCallsPrompt is what a fresh call of step in the worker's session is told,
// with testPrompt as the step's own prompt.
func (f testCrew) freshCallsPrompt(t *testing.T, task Task, step worker.Caller, tried tries) string {
	t.Helper()
	head, err := branchHead(task)
	if err != nil {
		t.Fatal(err)
	}
	d, records := driver{Crew: f.Crew, task: task, prompt: testStepPrompt}, recordsAfter(t, task, 0)
	called := Called{Session: "a new session", Worker: true, Fresh: true, Head: head}
	called.Notes = notesFor(records, called)
	told, err := d.callPrompt(records, step, called, tried)
	if err != nil {
		t.Fatal(err)
	}
	return told
}

// Only a fresh call in the worker's session is told what it picks up. The
// session of a warm one holds it, and a side call works apart from the task's.
func TestOnlyAFreshWorkerCallPicksUpTheWork(t *testing.T) {
	f := newTestCrew(t, "git")
	step := worker.AddressingObserver{}
	task := f.taskAt(t, step)
	gitRepo{t, task.Worktree()}.commit("paging")
	pickingUp := pickUpTaskTold(task) + "\n\n"
	wantMade(t, f.driveTries(t, task, []try{tryExitsMidTurn, tryCannotResume, tryAsks}), []made{
		{"a", callDied, pickingUp + told(step)},
		{"a", callCannotResume, told(step, cutShortTold)},
		{"b", callReturned, pickingUp + told(step, cutShortTold)},
	})

	f.enter(t, task, worker.Observing{})
	before := len(callsMade(t, task, watched(t)))
	observers := f.driveTries(t, task, []try{tryAsks})[before:]
	wantMade(t, observers, []made{{"c", callReturned, told(worker.Observing{})}})
}

// agents/implementer.md has a session whose first message starts with these words
// go straight to its rounds. Any other reads the whole task file first.
func TestTheRoundsTextOpensWithTheWordsTheProfileMatches(t *testing.T) {
	const opening = "You are picking up review rounds"
	if !strings.Contains(implementerMD(t), `whose first message starts "`+opening+`"`) {
		t.Errorf("agents/implementer.md no longer matches %q", opening)
	}
	text := pickUpRoundsTold(newTestCrew(t, "git").task(t), []ReviewRound{{Round: Round{Number: 1}}})
	if !strings.HasPrefix(text, opening) {
		t.Errorf("the text starts %q, want %q first", text, opening)
	}
}

// A call of a step that took up review rounds starts from those, whether it's the
// step's first or comes after one cut short. A call of a step that took up none
// carries on from the task file and the branch, though the task has had rounds.
func TestAFreshWorkerCallStartsFromTheRoundsItsStepTookUp(t *testing.T) {
	f, task, _ := withUserTask(t)
	commented(t, task, 1, convo("5", "Rename it."))
	commented(t, task, 2, convo("6", "Why?"))
	answering := worker.Answering{}
	add(t, task, Record{Payload: &Stepped{Step: answering.Name(), Move: "Comments", Round: 2}})
	rounds := pickUpRoundsTold(task, []ReviewRound{{Round: Round{Number: 1}}, {Round: Round{Number: 2}}})

	want := rounds + "\n\n" + told(answering)
	if got := f.freshCallsPrompt(t, task, answering, tries{}); got != want {
		t.Errorf("the rounds' first call is told\n%s\nwant\n%s", got, want)
	}
	want = rounds + "\n\n" + told(answering, cutShortTold)
	if got := f.freshCallsPrompt(t, task, answering, tries{carryOnTold: cutShortTold}); got != want {
		t.Errorf("the call after one cut short is told\n%s\nwant\n%s", got, want)
	}

	gathering := worker.GatheringEvidence{}
	f.moves(t, task, "Answered", gathering)
	want = pickUpTaskTold(task) + "\n\n" + told(gathering)
	if got := f.freshCallsPrompt(t, task, gathering, tries{}); got != want {
		t.Errorf("the call after the rounds is told\n%s\nwant\n%s", got, want)
	}
}
