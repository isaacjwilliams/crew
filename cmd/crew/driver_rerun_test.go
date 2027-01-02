package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Why crew refuses a call that gives up, on its own and from a dirty worktree.
var (
	noResult      = agent.ErrNoResult.Error()
	noResultDirty = noResult + "\nthe worktree has uncommitted changes"
)

const overloaded = "API Error: 529 Overloaded"

// How a call that the fake cuts short in the middle of its turn died, as
// withoutPaths gives it.
const exitedMidTurn = "it exited before a turn ended: the agent exited in the middle of its turn (its output is in OUTPUT)"

var outputPath = regexp.MustCompile(`its output is in [^)]*`)

// withoutPaths is text with OUTPUT for the file each call it names wrote to.
func withoutPaths(text string) string {
	return outputPath.ReplaceAllString(text, "its output is in OUTPUT")
}

// told is the prompt of a call of step that starts from nothing, with what the
// step's earlier calls left it to know.
func told(step worker.Step, left ...string) string {
	return strings.Join(append([]string{testPrompt(step.Name())}, left...), "\n\n")
}

// A try is what the agent does with one call.
type try struct {
	outcome agenttest.Outcome
	dirty   bool  // it leaves the worktree with uncommitted changes
	start   error // why it can't start
	forgets bool  // the agent has lost every session, so it can't resume one
	stopped bool  // the user stops the task while it runs, then releases it
}

// The tries most cases are made of.
var (
	tryRefused      = try{outcome: agenttest.GivesUp("")}
	tryRefusedDirty = try{outcome: agenttest.GivesUp(""), dirty: true}
	tryFails        = try{outcome: agenttest.EndsWith(agent.Failed{Why: overloaded})}
	tryLimited      = try{outcome: agenttest.EndsWith(agent.UsageLimit{})}
	tryNotStarted   = try{start: errors.New("claude isn't installed")}
	tryCannotResume = try{forgets: true}
	tryExitsMidTurn = try{outcome: agenttest.Exits()}
	tryStopped      = try{outcome: agenttest.Exits(), stopped: true}
	tryDies         = try{outcome: agenttest.ReturnsThenDies(foundNone)} // after its turn ended
	tryAsks         = try{outcome: agenttest.Returns(asks)}
	tryAddressed    = try{outcome: agenttest.Returns(addressed)}
	tryFound        = try{outcome: agenttest.Returns(foundOne)}
)

// A made call is one the driver made: the session it ran in, by a letter for
// each session in the order they started, how it ended, and its prompt.
type made struct {
	session string
	ended   CallOutcome
	prompt  string
}

// driveTries drives the task, each call going as the next of tries, until the
// tries or the answers run out: each question gets the next answer, and a
// usage limit that stopped the driver is lifted. It gives back the calls made.
func (f testCrew) driveTries(t *testing.T, task Task, tries []try, answers ...string) []made {
	t.Helper()
	a := watched(t)
	calls, stopped := 0, false
	a.starting = func(agent.Spec) error {
		if calls == len(tries) {
			t.Fatalf("the driver made more than the %d calls expected", len(tries))
		}
		next := tries[calls]
		calls++
		left := filepath.Join(task.Worktree(), "left.txt")
		if next.dirty {
			if err := os.WriteFile(left, nil, 0o644); err != nil {
				t.Fatal(err)
			}
		} else if err := os.RemoveAll(left); err != nil {
			t.Fatal(err)
		}
		if next.forgets {
			a.Fake = agenttest.New()
		} else if next.start == nil {
			a.Then(next.outcome)
		}
		if next.stopped {
			stopped = true
			a.leavesNextCall(func() {})
		}
		return next.start
	}
	for {
		// The driver of a call the user stops dies: stopAndRelease's next one ends the call.
		if err := f.driveUntilDead(task, a); err != nil {
			t.Fatal(err)
		}
		if stopped {
			stopped = false
			f.stopAndRelease(t, task, a)
			continue
		}
		if records := recordsAfter(t, task, 0); len(openLimits(records)) > 0 {
			f.resumed(t)
			continue
		}
		if len(answers) == 0 {
			break
		}
		answerOpen(t, task, answers[0])
		answers = answers[1:]
	}
	return callsMade(t, task, a)
}

// callsMade are the calls on the task's records, with the prompts a got
// (withoutPaths). A call a never started has none.
func callsMade(t *testing.T, task Task, a *watchedAgent) []made {
	t.Helper()
	records := recordsAfter(t, task, 0)
	letters := map[string]string{} // by session
	prompts := map[string]string{} // by call
	for _, spec := range a.started {
		prompts[strings.TrimSuffix(filepath.Base(spec.Output), ".jsonl")] = withoutPaths(spec.Prompt)
	}
	var calls []made
	for _, r := range records {
		c := r.Called()
		if c == nil {
			continue
		}
		if letters[c.Session] == "" {
			letters[c.Session] = string(rune('a' + len(letters)))
		}
		ended, _ := endOf(records, r.ID)
		calls = append(calls, made{letters[c.Session], ended.CallEnded().Outcome, prompts[r.ID]})
	}
	return calls
}

func wantMade(t *testing.T, got, want []made) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("the calls made are\n%q\nwant\n%q", got, want)
	}
}

// answerOpen answers the task's one open question, as crew answer would.
func answerOpen(t *testing.T, task Task, answer string) {
	t.Helper()
	open, err := task.OpenQuestions()
	if err != nil || len(open) != 1 {
		t.Fatalf("the task's open questions are %+v, %v, want one", open, err)
	}
	answerQuestion(t, task, open[0].Question().Text, answer)
}

// answerQuestion records the answer to the task's open question of that text.
func answerQuestion(t *testing.T, task Task, question, answer string) {
	t.Helper()
	open, err := task.OpenQuestions()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(open, func(q Item) bool { return q.Question().Text == question })
	if i < 0 {
		t.Fatalf("the task has no open question %q", question)
	}
	add(t, task, Record{Payload: &Answered{Question: open[i].ID, Text: answer}})
}

// A call that's refused, fails, dies or couldn't resume its session runs again
// at once, and an answered question runs the step's call again. A worker call
// resumes the worker session unless the agent couldn't; a side call resumes its
// own only after a refusal. A call is told the step's prompt and all the step's
// earlier calls leave it to know, that one was cut short included, or only the
// newest of that when it resumes a session whose last call returned. In each
// case the step then moves on, and the next step's call, told none of it, asks
// a question.
func TestDriverRunsAStepsCallAgain(t *testing.T) {
	t.Parallel()
	workerStep, sideStep := worker.AddressingObserver{}, worker.Observing{}
	afterWorker, afterSide := told(worker.SecurityReviewing{}), told(worker.AddressingObserver{})
	answered := answerTold("Keep the old flag?\nI'd drop it.", "Drop it.")
	for name, c := range map[string]struct {
		step    worker.Step
		tries   []try
		answers []string
		want    []made
	}{
		"a worker call refused": {workerStep, []try{tryRefusedDirty, tryAddressed, tryAsks}, nil, []made{
			{"a", callRefused, told(workerStep)},
			{"a", callReturned, refusalTold(noResultDirty)},
			{"b", callReturned, afterWorker},
		}},
		"a side call refused": {sideStep, []try{tryRefused, tryFound, tryAsks}, nil, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callReturned, refusalTold(noResult)},
			{"b", callReturned, afterSide},
		}},
		"a side call refused twice, for other reasons": {sideStep, []try{tryRefused, {outcome: agenttest.Returns(foundAndAsks)}, tryFound, tryAsks}, nil, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callRefused, refusalTold(noResult)},
			{"a", callReturned, refusalTold("it holds both a result and a question")},
			{"b", callReturned, afterSide},
		}},
		"a worker call refused, then failed": {workerStep, []try{tryRefusedDirty, tryFails, tryAddressed, tryAsks}, nil, []made{
			{"a", callRefused, told(workerStep)},
			{"a", callFailed, refusalTold(noResultDirty)},
			{"a", callReturned, told(workerStep, refusalTold(noResultDirty))},
			{"b", callReturned, afterWorker},
		}},
		"a side call refused, then failed": {sideStep, []try{tryRefused, tryFails, tryFound, tryAsks}, nil, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callFailed, refusalTold(noResult)},
			{"b", callReturned, told(sideStep, refusalTold(noResult))},
			{"c", callReturned, afterSide},
		}},
		"a worker call that dies": {workerStep, []try{tryExitsMidTurn, tryAddressed, tryAsks}, nil, []made{
			{"a", callDied, told(workerStep)},
			{"a", callReturned, told(workerStep, cutShortTold)},
			{"b", callReturned, afterWorker},
		}},
		"a side call that dies": {sideStep, []try{tryExitsMidTurn, tryFound, tryAsks}, nil, []made{
			{"a", callDied, told(sideStep)},
			{"b", callReturned, told(sideStep)},
			{"c", callReturned, afterSide},
		}},
		"a side call in the worktree that dies": {worker.SecurityReviewing{}, []try{tryExitsMidTurn, tryAsks}, nil, []made{
			{"a", callDied, told(worker.SecurityReviewing{})},
			{"b", callReturned, told(worker.SecurityReviewing{}, cutShortTold)},
		}},
		"a worker call refused, then dying after a turn": {workerStep, []try{tryRefusedDirty, tryDies, tryAddressed, tryAsks}, nil, []made{
			{"a", callRefused, told(workerStep)},
			{"a", callDied, refusalTold(noResultDirty)},
			{"a", callReturned, told(workerStep, refusalTold(noResultDirty), cutShortTold)},
			{"b", callReturned, afterWorker},
		}},
		"a side call refused, then dying after a turn": {sideStep, []try{tryRefused, tryDies, tryFound, tryAsks}, nil, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callDied, refusalTold(noResult)},
			{"b", callReturned, told(sideStep, refusalTold(noResult))},
			{"c", callReturned, afterSide},
		}},
		"a side call that dies, then failed": {sideStep, []try{tryDies, tryFails, tryFound, tryAsks}, nil, []made{
			{"a", callDied, told(sideStep)},
			{"b", callFailed, told(sideStep)},
			{"c", callReturned, told(sideStep)},
			{"d", callReturned, afterSide},
		}},
		"a worker call answered, then dying": {workerStep, []try{tryAsks, tryExitsMidTurn, tryAddressed, tryAsks}, []string{"Drop it."}, []made{
			{"a", callReturned, told(workerStep)},
			{"a", callDied, answered},
			{"a", callReturned, told(workerStep, answered, cutShortTold)},
			{"b", callReturned, afterWorker},
		}},
		"a side call answered, then dying": {sideStep, []try{tryAsks, tryExitsMidTurn, tryFound, tryAsks}, []string{"Drop it."}, []made{
			{"a", callReturned, told(sideStep)},
			{"b", callDied, told(sideStep, answered)},
			{"c", callReturned, told(sideStep, answered)},
			{"d", callReturned, afterSide},
		}},
		"a worker call answered, then failed": {workerStep, []try{tryAsks, tryFails, tryAddressed, tryAsks}, []string{"Drop it."}, []made{
			{"a", callReturned, told(workerStep)},
			{"a", callFailed, answered},
			{"a", callReturned, told(workerStep, answered)},
			{"b", callReturned, afterWorker},
		}},
		"a side call answered, then failed": {sideStep, []try{tryAsks, tryFails, tryFound, tryAsks}, []string{"Drop it."}, []made{
			{"a", callReturned, told(sideStep)},
			{"b", callFailed, told(sideStep, answered)},
			{"c", callReturned, told(sideStep, answered)},
			{"d", callReturned, afterSide},
		}},
		"a worker call refused, whose session is gone": {workerStep, []try{tryRefusedDirty, tryCannotResume, tryAddressed, tryAsks}, nil, []made{
			{"a", callRefused, told(workerStep)},
			{"a", callCannotResume, refusalTold(noResultDirty)},
			{"b", callReturned, told(workerStep, refusalTold(noResultDirty))},
			{"c", callReturned, afterWorker},
		}},
		"a side call refused, whose session is gone": {sideStep, []try{tryRefused, tryCannotResume, tryFound, tryAsks}, nil, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callCannotResume, refusalTold(noResult)},
			{"b", callReturned, told(sideStep, refusalTold(noResult))},
			{"c", callReturned, afterSide},
		}},
		"a worker call answered, whose session is gone": {workerStep, []try{tryAsks, tryCannotResume, tryAddressed, tryAsks}, []string{"Drop it."}, []made{
			{"a", callReturned, told(workerStep)},
			{"a", callCannotResume, answered},
			{"b", callReturned, told(workerStep, answered)},
			{"c", callReturned, afterWorker},
		}},
		"a call answered twice": {workerStep, []try{tryAsks, {outcome: agenttest.Returns(`{"question":"Rename it?"}`)}, tryAddressed, tryAsks}, []string{"Drop it.", "No."}, []made{
			{"a", callReturned, told(workerStep)},
			{"a", callReturned, answered},
			{"a", callReturned, answerTold("Rename it?", "No.")},
			{"b", callReturned, afterWorker},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step, "risk: high") // so security-reviewing makes its call
			wantMade(t, f.driveTries(t, task, c.tries, c.answers...), c.want)
		})
	}
}

// Refused and failed calls, and those that die, count together toward the
// step's limit, and no other ending does. At the limit crew starts no call, and
// asks: only an answer runs the step's call again, told the question and the
// answer, with its count started afresh.
func TestDriverAsksAtTheRetryLimit(t *testing.T) {
	workerStep, sideStep := worker.AddressingObserver{}, worker.Observing{}
	const answer = "Return one or the other."
	refused := tries{count: 3, refused: noResult}
	workerAsks, sideAsks := refused.question(workerStep.Name()), refused.question(sideStep.Name())
	mixedAsks := tries{count: 3, refused: noResult, failed: overloaded}.question(sideStep.Name())
	allDiedAsks := tries{count: 3, died: exitedMidTurn}.question(workerStep.Name())
	allKindsAsks := tries{count: 3, refused: noResult, failed: overloaded, died: exitedMidTurn}.question(sideStep.Name())
	stoppedWorkerAsks := tries{count: 3, refused: noResult, failed: overloaded, died: exitedMidTurn}.question(workerStep.Name())
	unstartedAsks := tries{count: 3, failed: "it didn't start: claude isn't installed"}.question(workerStep.Name())
	for name, c := range map[string]struct {
		step  worker.Step
		tries []try
		asks  string
		want  []made // the calls up to the question, then the one after the answer
	}{
		"a worker call": {workerStep, []try{tryRefusedDirty, tryRefused, tryRefused, tryAsks}, workerAsks, []made{
			{"a", callRefused, told(workerStep)},
			{"a", callRefused, refusalTold(noResultDirty)},
			{"a", callRefused, refusalTold(noResult)},
			{"a", callReturned, answerTold(workerAsks, answer)},
		}},
		"a side call": {sideStep, []try{tryRefused, tryRefused, tryRefused, tryAsks}, sideAsks, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callRefused, refusalTold(noResult)},
			{"a", callRefused, refusalTold(noResult)},
			{"b", callReturned, told(sideStep, answerTold(sideAsks, answer))},
		}},
		"refusals and failures, then a count started afresh": {sideStep, []try{tryFails, tryRefused, tryFails, tryRefused, tryRefused, tryAsks}, mixedAsks, []made{
			{"a", callFailed, told(sideStep)},
			{"b", callRefused, told(sideStep)},
			{"b", callFailed, refusalTold(noResult)},
			{"c", callRefused, told(sideStep, answerTold(mixedAsks, answer))},
			{"c", callRefused, refusalTold(noResult)},
			{"c", callReturned, refusalTold(noResult)},
		}},
		// A call that can't start still leaves its session on record. The agent
		// never had that session, so the next call can't resume it.
		"calls that couldn't start": {workerStep, []try{tryNotStarted, tryNotStarted, tryNotStarted, tryCannotResume, tryAsks}, unstartedAsks, []made{
			{"a", callFailed, ""},
			{"a", callFailed, ""},
			{"a", callFailed, ""},
			{"a", callCannotResume, told(workerStep, answerTold(unstartedAsks, answer))},
			{"b", callReturned, told(workerStep, answerTold(unstartedAsks, answer))},
		}},
		"a session that couldn't be resumed, which doesn't count": {sideStep, []try{tryRefused, tryCannotResume, tryRefused, tryRefused, tryAsks}, sideAsks, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callCannotResume, refusalTold(noResult)},
			{"b", callRefused, told(sideStep, refusalTold(noResult))},
			{"b", callRefused, refusalTold(noResult)},
			{"c", callReturned, told(sideStep, answerTold(sideAsks, answer))},
		}},
		"usage limits, which don't count": {sideStep, []try{tryRefused, tryLimited, tryLimited, tryRefused, tryLimited, tryRefused, tryAsks}, sideAsks, []made{
			{"a", callRefused, told(sideStep)},
			{"a", callUsageLimited, refusalTold(noResult)},
			{"b", callUsageLimited, told(sideStep, refusalTold(noResult))},
			{"c", callRefused, told(sideStep, refusalTold(noResult))},
			{"c", callUsageLimited, refusalTold(noResult)},
			{"d", callRefused, told(sideStep, refusalTold(noResult))},
			{"e", callReturned, told(sideStep, answerTold(sideAsks, answer))},
		}},
		"calls that all die, then a count started afresh": {workerStep, []try{tryDies, tryDies, tryExitsMidTurn, tryDies, tryDies, tryAsks}, allDiedAsks, []made{
			{"a", callDied, told(workerStep)},
			{"a", callDied, told(workerStep, cutShortTold)},
			{"a", callDied, told(workerStep, cutShortTold)},
			{"a", callDied, told(workerStep, answerTold(allDiedAsks, answer))},
			{"a", callDied, told(workerStep, answerTold(allDiedAsks, answer), cutShortTold)},
			{"a", callReturned, told(workerStep, answerTold(allDiedAsks, answer), cutShortTold)},
		}},
		"a stopped call, which doesn't count, after two that do": {workerStep, []try{tryRefused, tryExitsMidTurn, tryStopped, tryFails, tryAsks}, stoppedWorkerAsks, []made{
			{"a", callRefused, told(workerStep)},
			{"a", callDied, refusalTold(noResult)},
			{"a", callStopped, told(workerStep, refusalTold(noResult), cutShortTold)},
			{"a", callFailed, told(workerStep, refusalTold(noResult), stoppedTold)},
			{"a", callReturned, told(workerStep, answerTold(stoppedWorkerAsks, answer))},
		}},
		"two stopped side calls, after a failure": {sideStep, []try{tryFails, tryStopped, tryStopped, tryRefused, tryExitsMidTurn, tryAsks}, allKindsAsks, []made{
			{"a", callFailed, told(sideStep)},
			{"b", callStopped, told(sideStep)},
			{"c", callStopped, told(sideStep)},
			{"d", callRefused, told(sideStep)},
			{"d", callDied, refusalTold(noResult)},
			{"e", callReturned, told(sideStep, answerTold(allKindsAsks, answer))},
		}},
		"a call that dies, one refused and one failed": {sideStep, []try{tryExitsMidTurn, tryRefused, tryFails, tryAsks}, allKindsAsks, []made{
			{"a", callDied, told(sideStep)},
			{"b", callRefused, told(sideStep)},
			{"b", callFailed, refusalTold(noResult)},
			{"c", callReturned, told(sideStep, answerTold(allKindsAsks, answer))},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step, "risk: high") // so security-reviewing makes its call
			wantMade(t, f.driveTries(t, task, c.tries, answer), c.want)
			questions, err := task.Questions()
			if err != nil || len(questions) != 2 {
				t.Fatalf("the task's questions are %+v, %v, want the limit's, then the last call's", questions, err)
			}
			got := *questions[0].Question()
			got.Text = withoutPaths(got.Text)
			if want := (Question{Kind: QuestionRetryLimit, Asker: "crew", For: "user", Text: c.asks}); got != want {
				t.Errorf("at the limit crew asked %+v, want %+v", got, want)
			}
		})
	}
}

// The call made once the user releases a step is told all that the step left it
// to know before they stopped it, and that they stopped a call when they did. An
// observer's isn't told of the stopped one, whose copy of the branch is gone.
// TestARefusedCallRunsAgainInItsSessionAfterAStop has a refusal with none stopped.
func TestAReleasedCallIsToldWhatTheStepLeft(t *testing.T) {
	t.Parallel()
	const why = "The evidence for criterion 2 is stale."
	for step, ofStopped := range map[worker.Caller][]string{worker.AddressingObserver{}: {stoppedTold}, worker.Observing{}: nil} {
		isAnswered := func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, step)
			f.asksAndIsAnswered(t, task, step, "Keep the flag?", "Drop it.")
		}
		isSentThere := func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, worker.HandingOver{})
			if err := (driver{Crew: f.Crew, task: task}).ownMove(worker.HandingOver{}, stepMove{"RefusedEvidence", step}, why); err != nil {
				t.Fatal(err)
			}
		}
		for name, c := range map[string]struct {
			before      func(t *testing.T, f testCrew, task Task) // what puts the task at step
			noneRunning bool                                      // the user stops it before any call
			tries       []try
			told        []string
		}{
			"an answer, two calls stopped":   {isAnswered, false, []try{tryStopped, tryStopped}, append([]string{answerTold("Keep the flag?", "Drop it.")}, ofStopped...)},
			"an answer, none running":        {isAnswered, true, nil, []string{answerTold("Keep the flag?", "Drop it.")}},
			"why it came, two calls stopped": {isSentThere, false, []try{tryStopped, tryStopped}, append([]string{reasonTold(why)}, ofStopped...)},
			"why it came, none running":      {isSentThere, true, nil, []string{reasonTold(why)}},
			"a refusal, two calls stopped": {func(t *testing.T, f testCrew, task Task) { f.enter(t, task, step) }, false,
				[]try{tryRefused, tryStopped, tryStopped}, append([]string{refusalTold(noResult)}, ofStopped...)},
		} {
			t.Run(step.Name()+"/"+name, func(t *testing.T) {
				f := newTestCrew(t, "git")
				task := f.task(t)
				c.before(t, f, task)
				if c.noneRunning {
					f.stopAndRelease(t, task, watched(t))
				}
				calls := f.driveTries(t, task, append(c.tries, tryAsks))
				if got, want := calls[len(calls)-1].prompt, told(step, c.told...); got != want {
					t.Errorf("the released call is told\n%s\nwant\n%s", got, want)
				}
			})
		}
	}
}

// When the user stops a task between a refused call and the next, the next still
// resumes the refused one's session, and is told only to return again.
func TestARefusedCallRunsAgainInItsSessionAfterAStop(t *testing.T) {
	for _, step := range []worker.Caller{worker.AddressingObserver{}, worker.Observing{}} {
		t.Run(step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			pauseAfterRefusal(t, f) // so that no call runs when the user stops the task
			a := watched(t, agenttest.GivesUp(""), agenttest.Returns(asks))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			unpause(t, f, task.Project())
			f.stopAndRelease(t, task, a)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callRefused, told(step)},
				{"a", callReturned, refusalTold(noResult)},
			})
		})
	}
}

// Only a call recorded as having died counts, not one crew cut short on
// purpose, even when both say the same why.
func TestDriverCountsNoCallCutShortOnPurpose(t *testing.T) {
	t.Parallel()
	const answer = "Try again."
	step := worker.Observing{}
	f := newTestCrew(t, "git")
	task := f.taskAt(t, step)
	entered := recordsAfter(t, task, 0)[0].ID
	for i, outcome := range []CallOutcome{callDied, callCutShort} {
		call := add(t, task, Record{Payload: &Called{Step: entered, Role: agent.Observer, Session: fmt.Sprint("recorded-", i), Fresh: true, Host: f.Host}})
		add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: outcome, Why: exitedMidTurn}})
	}
	limitAsks := tries{count: 3, died: exitedMidTurn}.question(step.Name())
	wantMade(t, f.driveTries(t, task, []try{tryExitsMidTurn, tryExitsMidTurn, tryAsks}, answer), []made{
		{"a", callDied, ""},
		{"b", callCutShort, ""},
		{"c", callDied, told(step)},
		{"d", callDied, told(step)},
		{"e", callReturned, told(step, answerTold(limitAsks, answer))},
	})
}

// The limit's question goes to a goal's lead, as a worker's own does. It's
// listed for people, and a driver started again leaves it waiting.
func TestDriverWaitsAtTheRetryLimitForAGoalsLead(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	_, task := f.goalTask(t)
	f.enter(t, task, worker.Observing{})
	f.driveTries(t, task, []try{tryRefused, tryRefused, tryRefused})
	open, err := task.OpenQuestions()
	if err != nil || len(open) != 1 || open[0].Question().For != "goal-lead" {
		t.Fatalf("the open questions are %+v, %v, want one for the goal lead", open, err)
	}
	if item := strings.Join(open[0].questionItem(), "\n"); !strings.Contains(ledgerFiles(t, task), item) {
		t.Errorf("the task file doesn't list\n%s", item)
	}
	if err := f.driveWith(task, watched(t)); err != nil {
		t.Errorf("started again at the question, the driver says %v", err)
	}
}

// answeredQuestion records a question the task's step asks, and its answer. It
// gives back the question's ID, for a test that records the step's moves itself.
func answeredQuestion(t *testing.T, task Task, question, answer string) string {
	t.Helper()
	asked, err := task.ask("test", Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: question})
	if err != nil {
		t.Fatal(err)
	}
	answerOpen(t, task, answer)
	return asked[0].ID
}

// The driver makes no call and no move from a step crew can't load, and says
// why. A repair, a record of a step crew has, is all it takes to go on, and the
// step's next call is told the answer that none was told before.
func TestDriverStopsAtAStepItCantLoad(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	id := answeredQuestion(t, task, "Keep the old flag?", "Drop it.")
	f.enter(t, task, worker.Asked(worker.Observing{}, id))
	addUnchecked(t, task, Stepped{Step: "waiting", Move: moveAnswered})
	before := len(recordsAfter(t, task, 0))

	a := watched(t)
	err := f.driveWith(task, a)
	if want := testTask + " goes no further: crew can't load the step it's in: no step is named \"waiting\""; err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
	if added := recordsAfter(t, task, before); len(a.started) != 0 || len(added) != 0 {
		t.Errorf("the driver made %d calls and added %v, want neither", len(a.started), added)
	}

	add(t, task, Record{Payload: &Stepped{Step: "observing", Move: moveAnswered}})
	wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{
		{"a", callReturned, told(worker.Observing{}, answerTold("Keep the old flag?", "Drop it."))},
	})
}

// A task on two questions, as crew migrate can leave one, stays there until both
// have an answer, whichever comes first. Its call is then told both.
func TestDriverWaitsForEveryAnswerOfAStep(t *testing.T) {
	t.Parallel()
	for _, first := range []int{0, 1} {
		t.Run(fmt.Sprintf("question %d answered first", first+1), func(t *testing.T) {
			f := newTestCrew(t, "git")
			step := worker.Observing{}
			task := f.taskAt(t, step)
			asked, err := task.ask("test",
				Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Keep the flag?"},
				Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "Rename it?"})
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range asked {
				f.enter(t, task, worker.Asked(step, q.ID))
			}
			answers := []string{"Drop it.", "Yes."}
			add(t, task, Record{Payload: &Answered{Question: asked[first].ID, Text: answers[first]}})
			f.driveTries(t, task, nil)

			answerOpen(t, task, answers[1-first])
			wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{
				{"a", callReturned, told(step, answerTold("Keep the flag?", "Drop it."), answerTold("Rename it?", "Yes."))},
			})
		})
	}
}

// Steps the task has left don't stop the driver, whatever became of them or
// their moves. An answer given in one still reaches the next call.
func TestDriverGoesOnFromStepsItCantLoad(t *testing.T) {
	t.Parallel()
	const question, answer = "Keep the old flag?", "Drop it."
	waited := func(id, data string) Stepped {
		return Stepped{Step: "blocked", Move: "Asked", Data: json.RawMessage(strings.ReplaceAll(data, "ID", id))}
	}
	for name, before := range map[string]func(id string) Stepped{
		"a step crew lacks": func(id string) Stepped { s := waited(id, `{"question":"ID"}`); s.Step = "waiting"; return s },
		"a move crew lacks": func(id string) Stepped {
			s := waited(id, `{"question":"ID","then":{"step":"observing"}}`)
			s.Move = "Raised"
			return s
		},
		"a field crew lacks": func(id string) Stepped { return waited(id, `{"ask":"ID","then":{"step":"observing"}}`) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			addUnchecked(t, task, before(answeredQuestion(t, task, question, answer)))
			add(t, task, Record{Payload: &Stepped{Step: "observing", Move: moveAnswered}})
			wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{
				{"a", callReturned, told(worker.Observing{}, answerTold(question, answer))},
			})
		})
	}
}

// A repair may say any move, and wait on the same question again: the answer
// is told once, after any the step had before it.
func TestDriverTellsEachAnswerOnceAfterARepair(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	f.asksAndIsAnswered(t, task, worker.Observing{}, "Keep the old flag?", "Drop it.")
	second := answeredQuestion(t, task, "Keep its docs?", "Those too.")
	addUnchecked(t, task, Stepped{Step: "waiting", Move: "Asked", Data: json.RawMessage(`{"question":"` + second + `"}`)})
	f.enter(t, task, worker.Asked(worker.Observing{}, second))

	wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{
		{"a", callReturned, told(worker.Observing{}, answerTold("Keep the old flag?", "Drop it."), answerTold("Keep its docs?", "Those too."))},
	})
}

// An answer given at an earlier step isn't told to the one after it, even when
// crew can't load that step, or its records come last in the file.
func TestDriverTellsNoAnswerFromAnEarlierStep(t *testing.T) {
	t.Parallel()
	next := &Stepped{Step: "addressing-observer", Move: "Found"}
	for name, leaves := range map[string]func(t *testing.T, f testCrew, task Task, answered string){
		"one crew can't load, whose call returned": func(t *testing.T, f testCrew, task Task, answered string) {
			addUnchecked(t, task, Stepped{Step: "blocked", Move: "Asked", Data: json.RawMessage(`{"question":"` + answered + `","then":{"step":"skimming"}}`)})
			back := addUnchecked(t, task, Stepped{Step: "skimming", Move: moveAnswered})
			call := add(t, task, Record{Payload: &Called{Step: back.ID, Role: agent.Observer, Session: "skimmed", Fresh: true, Host: f.Host}})
			add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callReturned, Result: json.RawMessage(foundOne)}})
			add(t, task, Record{Payload: next})
		},
		"one whose records a merge put last": func(t *testing.T, f testCrew, task Task, answered string) {
			data, err := worker.Data(worker.Asked(worker.Observing{}, answered))
			if err != nil {
				t.Fatal(err)
			}
			moved := len(recordsAfter(t, task, 0))
			add(t, task, Record{Payload: &Stepped{Step: "blocked", Move: "Asked", Data: data}})
			add(t, task, Record{Payload: &Stepped{Step: "observing", Move: moveAnswered}})
			add(t, task, Record{Payload: next})
			records := recordsAfter(t, task, 0)
			slices.Reverse(records[moved:])
			rewriteRecords(t, task, records)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			leaves(t, f, task, answeredQuestion(t, task, "Keep the old flag?", "Drop it."))
			calls := f.driveTries(t, task, []try{tryAsks})
			if got, want := calls[len(calls)-1].prompt, told(worker.AddressingObserver{}); got != want {
				t.Errorf("the next step's call is told\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// swapReading has the driver read the return of an S's call with the reading of
// gives for it.
func swapReading[S worker.Step](f testCrew, of func(S) reading) {
	read := f.swappedReading
	if read == nil {
		read = readingOf
	}
	f.swappedReading = func(step worker.Step) reading {
		if s, ok := step.(S); ok {
			return of(s)
		}
		return read(step)
	}
}

// A worker call resumes the session, but a repair that puts the task at another
// step gives that step's own prompt: the session hasn't had it.
func TestDriverGivesARepairedStepItsOwnPrompt(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	swapReading(f, func(s worker.AddressingSecurity) reading { // its own reading is still to come
		return readAs(func(r worker.SecurityAddressed) stepMove { return stepMove{"Addressed", s.Addressed(r)} })
	})
	task := f.taskAt(t, worker.AddressingObserver{})
	a := watched(t, agenttest.Returns(asks), agenttest.Returns(asks))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	answerOpen(t, task, "Drop it.")
	asked := items(recordsAfter(t, task, 0), kindQuestion)[0]
	addUnchecked(t, task, Stepped{Step: "waiting", Move: "Asked", Data: json.RawMessage(`{"question":"` + asked.ID + `"}`)})
	add(t, task, Record{Payload: &Stepped{Step: "addressing-security", Move: "Found"}})

	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMade(t, callsMade(t, task, a), []made{
		{"a", callReturned, told(worker.AddressingObserver{})},
		{"a", callReturned, told(worker.AddressingSecurity{}, answerTold(asked.Question().Text, "Drop it."))},
	})
}

// asksItsBase leaves the task waiting on a question about its base, from step.
func (f testCrew) asksItsBase(t *testing.T, task Task, step worker.BaseChecked) {
	t.Helper()
	asked, err := task.ask("test", Question{Kind: QuestionBase, Asker: "crew", For: "lead", Text: "What should its base be?"})
	if err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.AskedBase(step, asked[0].ID))
}

// A task waits on a question about its base until it's answered. One move then
// puts it back at the step that asked, even one that makes no call.
func TestDriverWaitsOnAQuestionAboutTheBase(t *testing.T) {
	f := newTestCrew(t, "git")
	task, a := f.task(t), watched(t)
	f.asksItsBase(t, task, worker.HandingOver{})
	before := ledgerFiles(t, task)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if ledgerFiles(t, task) != before {
		t.Errorf("the driver changed the ledger while the question was open:\n%s", ledgerFiles(t, task))
	}

	answerOpen(t, task, "I set it.")
	answered := len(recordsAfter(t, task, 0))
	// The task has no PR, so its hand-over leads to a step the driver stops at here.
	swapReading(f, func(worker.OpeningPR) reading { return nil })
	if err := f.driveWith(task, a); err == nil || !strings.Contains(err.Error(), "can't run "+testTask+"'s step opening-pr yet") {
		t.Errorf("once it's answered, the driver says %v, want it to hand over, and stop at opening-pr", err)
	}
	moves := recordsAfter(t, task, answered)
	if len(moves) != 2 || moves[0].Stepped() == nil || moves[0].Stepped().Move != moveAnswered || moves[0].Stepped().Step != "handing-over" {
		t.Errorf("the answer left the records %+v, want one move back to handing-over, then the hand-over's own", moves)
	}
	if len(a.started) != 0 {
		t.Errorf("the driver started %d calls, want none", len(a.started))
	}
}

// The answers told are the ones to the questions of the step the task is in,
// since it came there, whatever its base check led to in between.
func TestAnswersTold(t *testing.T) {
	step := worker.Observing{}
	flag, rename := answerTold("Keep the flag?", "Drop it."), answerTold("Rename it?", "Yes.")
	asksOfTheFlag := func(t *testing.T, f testCrew, task Task) {
		f.asksAndIsAnswered(t, task, step, "Keep the flag?", "Drop it.")
	}
	for name, c := range map[string]struct {
		moves func(t *testing.T, f testCrew, task Task)
		want  []string
	}{
		"no question": {func(*testing.T, testCrew, Task) {}, nil},
		"two questions, oldest first": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.asksAndIsAnswered(t, task, step, "Rename it?", "Yes.")
		}, []string{flag, rename}},
		"a question about the base since": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.asksItsBase(t, task, step)
			answerOpen(t, task, "I set it.")
			f.moves(t, task, moveAnswered, step)
		}, []string{flag}},
		"a conflict since, settled by a call that asked too": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.settlesAConflict(t, task, step)
		}, []string{flag}},
		"two conflicts since, each judged to need no review": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.judgesAConflict(t, task, step, moveNoReview)
			f.asksAndIsAnswered(t, task, step, "Rename it?", "Yes.")
			f.judgesAConflict(t, task, step, moveNoReview)
		}, []string{flag, rename}},
		"a conflict since, which a repair cut short": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.moves(t, task, moveConflicted, worker.Conflicted(step, worker.Conflict{}))
			addUnchecked(t, task, Stepped{Step: "waiting", Move: "Asked"})
			f.moves(t, task, moveAnswered, step)
		}, []string{flag}},
		"a repair since, said to settle a conflict there never was": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			addUnchecked(t, task, Stepped{Step: "waiting", Move: "Asked"})
			f.moves(t, task, moveResolved, step)
		}, []string{flag}},
		"a question of the step whose conflict it's settling": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.moves(t, task, moveConflicted, worker.Conflicted(step, worker.Conflict{}))
		}, nil},
		"a question of the step before": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.moves(t, task, "Found", worker.AddressingObserver{})
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			c.moves(t, f, task)
			if told := answersTold(recordsAfter(t, task, 0)); !slices.Equal(told, c.want) {
				t.Errorf("answersTold = %q, want %q", told, c.want)
			}
		})
	}
}

// resolution is a step that settles a conflict: Resolving or ResolvingRestack.
type resolution interface {
	worker.Step
	ResolvedAfterReview(worker.Resolved) worker.JudgingResolution
}

// GatheringEvidence is told the answers it got since the task last came to it. A
// resolution judged to need a review brings the task back there only when the
// step's own base check found the conflict. After a fix, or another step's
// conflict, the task comes to it anew.
func TestAnswersToldToGatheringEvidence(t *testing.T) {
	t.Parallel()
	step := worker.GatheringEvidence{}
	flag, rename := answerTold("Keep the flag?", "Drop it."), answerTold("Rename it?", "Yes.")
	asksOfTheFlag := func(t *testing.T, f testCrew, task Task) {
		f.asksAndIsAnswered(t, task, step, "Keep the flag?", "Drop it.")
	}
	needsReview := func(t *testing.T, f testCrew, task Task) {
		f.judgesAConflict(t, task, step, moveNeedsReview)
	}
	needsNone := func(t *testing.T, f testCrew, task Task) {
		f.judgesAConflict(t, task, step, moveNoReview)
	}
	failsAndIsFixed := func(t *testing.T, f testCrew, task Task) {
		fixing := step.SomeFailed(worker.Gathered{})
		f.moves(t, task, "SomeFailed", fixing)
		f.moves(t, task, "Fixed", fixing.Fixed(worker.Fixed{}))
	}
	// handsOver moves the task on from the step it got its answer at.
	handsOver := func(t *testing.T, f testCrew, task Task) {
		asksOfTheFlag(t, f, task)
		f.moves(t, task, "AllHeldNoPR", step.AllHeldNoPR(worker.Gathered{}))
	}
	withUser := func(t *testing.T, f testCrew, task Task) {
		handsOver(t, f, task)
		f.moves(t, task, "HandedOver", worker.HandingOver{}.HandedOver())
	}
	type moves = func(t *testing.T, f testCrew, task Task)
	// fromUser has a merge or a restack conflict once the task is with the user,
	// and has its resolution judged.
	fromUser := func(resolving resolution, verdict string) moves {
		return func(t *testing.T, f testCrew, task Task) {
			withUser(t, f, task)
			f.moves(t, task, moveConflicted, resolving)
			f.judges(t, task, resolving.ResolvedAfterReview(worker.Resolved{}), verdict)
		}
	}
	for name, c := range map[string]struct {
		moves func(t *testing.T, f testCrew, task Task)
		want  []string
	}{
		"the step's own conflict": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			needsReview(t, f, task)
		}, []string{flag}},
		"two questions, then the step's own conflict": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			f.asksAndIsAnswered(t, task, step, "Rename it?", "Yes.")
			needsReview(t, f, task)
		}, []string{flag, rename}},
		"two conflicts, each needing a review": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			needsReview(t, f, task)
			needsReview(t, f, task)
		}, []string{flag}},
		"a conflict needing a review, then one needing none": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			needsReview(t, f, task)
			needsNone(t, f, task)
		}, []string{flag}},
		"a conflict needing no review, then one needing one": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			needsNone(t, f, task)
			needsReview(t, f, task)
		}, []string{flag}},
		"an earlier visit, before a fix": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			failsAndIsFixed(t, f, task)
		}, nil},
		"an earlier visit, then the step's own conflict": {func(t *testing.T, f testCrew, task Task) {
			asksOfTheFlag(t, f, task)
			failsAndIsFixed(t, f, task)
			f.asksAndIsAnswered(t, task, step, "Rename it?", "Yes.")
			needsReview(t, f, task)
		}, []string{rename}},
		"the hand-over's conflict": {func(t *testing.T, f testCrew, task Task) {
			handsOver(t, f, task)
			f.judgesAConflict(t, task, worker.HandingOver{}, moveNeedsReview)
		}, nil},
		"another step's conflict, where that step got an answer": {func(t *testing.T, f testCrew, task Task) {
			f.asksAndIsAnswered(t, task, worker.Observing{}, "Keep the flag?", "Drop it.")
			f.judgesAConflict(t, task, worker.Observing{}, moveNeedsReview)
		}, nil},
		"a merge's conflict":                   {fromUser(worker.MergingBase{}.Conflicted(worker.Conflict{}), moveNeedsReview), nil},
		"a restack's conflict":                 {fromUser(worker.Restacking{}.Conflicted(worker.Conflict{}), moveNeedsReview), nil},
		"a merge's conflict needing no review": {fromUser(worker.MergingBase{}.Conflicted(worker.Conflict{}), moveNoReview), nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			c.moves(t, f, task)
			if told := answersTold(recordsAfter(t, task, 0)); !slices.Equal(told, c.want) {
				t.Errorf("answersTold = %q, want %q", told, c.want)
			}
		})
	}
}

// A call is told the reason crew gave when the task came to its step, whatever
// the step's base check led to since.
func TestACallIsToldWhyTheTaskCameToItsStep(t *testing.T) {
	step := worker.GatheringEvidence{}
	conflict := func(t *testing.T, f testCrew, task Task) {
		t.Helper()
		if err := (driver{Crew: f.Crew, task: task}).conflicted(step, worker.Conflict{}, "page.go conflicts"); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		since func(t *testing.T, f testCrew, task Task)
		at    worker.Caller
		why   string
	}{
		"a refused hand-over": {func(*testing.T, testCrew, Task) {}, step, "no evidence"},
		"a refused hand-over, and a conflict since": {func(t *testing.T, f testCrew, task Task) {
			conflict(t, f, task)
			f.moves(t, task, moveResolved, step)
		}, step, "no evidence"},
		"a refused hand-over, and a conflict since that needs a review": {func(t *testing.T, f testCrew, task Task) {
			f.judgesAConflict(t, task, step, moveNeedsReview)
		}, step, "no evidence"},
		"a conflict to settle": {conflict, worker.Conflicted(step, worker.Conflict{}), "page.go conflicts"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.HandingOver{})
			d := driver{Crew: f.Crew, task: task, prompt: testStepPrompt}
			if err := d.ownMove(worker.HandingOver{}, stepMove{"RefusedEvidence", step}, "no evidence"); err != nil {
				t.Fatal(err)
			}
			c.since(t, f, task)
			want := told(c.at, reasonTold(c.why))
			if got, err := d.callPrompt(recordsAfter(t, task, 0), c.at, Called{Session: "a new session"}, tries{}); err != nil || got != want {
				t.Errorf("the call's prompt is\n%s\n(%v)\nwant\n%s", got, err, want)
			}
		})
	}
}

// A step's next call is told the answer the step got before its base check found
// a conflict.
func TestDriverTellsACallItsAnswerFromBeforeAConflict(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	f.asksAndIsAnswered(t, task, worker.Observing{}, "Keep the old flag?", "Drop it.")
	f.settlesAConflict(t, task, worker.Observing{})

	wantMade(t, f.driveTries(t, task, []try{tryAsks}), []made{
		{"a", callReturned, told(worker.Observing{}, answerTold("Keep the old flag?", "Drop it."))},
	})
}

// The same when the resolution was judged to need no review. The call resumes
// the worker session, where Resolving's call was the last one, so it's told its
// whole prompt.
func TestDriverTellsACallItsAnswerAfterAResolutionThatNeedsNoReview(t *testing.T) {
	t.Parallel()
	gathering := worker.GatheringEvidence{}
	f := newTestCrew(t, "git")
	// The steps' own readings need a conflict on the branch, a review of it, and a brief
	// with criteria and evidence.
	swapReading(f, func(s worker.Resolving) reading {
		return readAs(func(r worker.Resolved) stepMove {
			return stepMove{moveResolvedAfterReview, s.ResolvedAfterReview(r)}
		})
	})
	swapReading(f, func(s worker.JudgingResolution) reading {
		return readAs(func(r worker.ResolutionJudged) stepMove { return stepMove{moveNoReview, s.NoReview(r)} })
	})
	swapReading(f, func(s worker.GatheringEvidence) reading {
		return readAs(func(r worker.Gathered) stepMove { return stepMove{"AllHeld", s.AllHeld(r)} })
	})
	task := f.taskAt(t, gathering)
	f.asksAndIsAnswered(t, task, gathering, "Keep the flag?", "Drop it.")
	head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
	f.moves(t, task, moveConflicted, worker.Conflicted(gathering, worker.Conflict{Was: worker.Commit(head)}))

	resolved := try{outcome: agenttest.Returns(`{"result":{"head":"` + head + `"}}`)}
	judged := try{outcome: agenttest.Returns(`{"result":{"conflicts":"a.go","settled":"ours","needs_review":false,"why":"trivial"}}`)}
	// The step's call asks, so that the drive ends.
	calls := f.driveTries(t, task, []try{resolved, judged, tryAsks})

	want := made{"a", callReturned, told(gathering, answerTold("Keep the flag?", "Drop it."))}
	if got := calls[len(calls)-1]; got != want {
		t.Errorf("the step's call is\n%q\nwant\n%q", got, want)
	}
}

// settlesAConflict has step's base check find a conflict, and a call settle it
// once a question of its own is answered.
func (f testCrew) settlesAConflict(t *testing.T, task Task, step worker.BaseChecked) {
	t.Helper()
	resolving := worker.Conflicted(step, worker.Conflict{})
	f.moves(t, task, moveConflicted, resolving)
	f.asksAndIsAnswered(t, task, resolving, "Whose page wins?", "Ours.")
	f.moves(t, task, moveResolved, resolving.Resolved(worker.Resolved{}))
}

// judgesAConflict has step's base check find a conflict, a call resolve it, and
// another judge the resolution, with the move verdict makes. Each call asks a
// question of its own first.
func (f testCrew) judgesAConflict(t *testing.T, task Task, step worker.BaseChecked, verdict string) {
	t.Helper()
	resolving := worker.Conflicted(step, worker.Conflict{})
	f.moves(t, task, moveConflicted, resolving)
	f.asksAndIsAnswered(t, task, resolving, "Whose page wins?", "Ours.")
	f.judges(t, task, resolving.ResolvedAfterReview(worker.Resolved{}), verdict)
}

// judges has a conflict's resolution judged, once judging asks a question of its
// own, and makes the move verdict.
func (f testCrew) judges(t *testing.T, task Task, judging worker.JudgingResolution, verdict string) {
	t.Helper()
	f.moves(t, task, moveResolvedAfterReview, judging)
	f.asksAndIsAnswered(t, task, judging, "Is it trivial?", "Yes.")
	next := worker.Step(judging.NoReview(worker.ResolutionJudged{}))
	if verdict == moveNeedsReview {
		next = judging.NeedsReview(worker.ResolutionJudged{})
	}
	f.moves(t, task, verdict, next)
}

// asksAndIsAnswered has the task's call at step ask question, and go back to the
// step with the answer.
func (f testCrew) asksAndIsAnswered(t *testing.T, task Task, step worker.Caller, question, answer string) {
	t.Helper()
	asked, err := task.ask("test", Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: question})
	if err != nil {
		t.Fatal(err)
	}
	f.moves(t, task, "Asked", worker.Asked(step, asked[0].ID))
	answerOpen(t, task, answer)
	f.moves(t, task, moveAnswered, step)
}

// moves records that move took the task to step.
func (f testCrew) moves(t *testing.T, task Task, move string, step worker.Step) {
	t.Helper()
	f.movedAt(t, task, time.Time{}, move, step)
}

// movedAt records that move took the task to step at that time, or now for the zero one.
func (f testCrew) movedAt(t *testing.T, task Task, at time.Time, move string, step worker.Step) {
	t.Helper()
	data, err := worker.Data(step)
	if err != nil {
		t.Fatal(err)
	}
	head, _ := branchHead(task) // a task whose worktree the test doesn't make has none
	add(t, task, Record{At: at, Payload: &Stepped{Step: step.Name(), Move: move, Head: head, Data: data}})
}

// printedBy is what do prints on stdout.
func printedBy(t *testing.T, do func()) string {
	t.Helper()
	notParallel(t)
	file, err := os.Create(filepath.Join(t.TempDir(), "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	defer func() { os.Stdout = stdout; file.Close() }()
	os.Stdout = file
	do()
	printed, err := os.ReadFile(file.Name())
	if err != nil {
		t.Fatal(err)
	}
	return string(printed)
}

// A call that runs again leaves no error to say how the one before it ended, so
// the driver prints that, with the agent's reason.
func TestDriverSaysHowACallItRunsAgainEnded(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	f.inProcess = false // an operation in-process prints nothing
	says := printedBy(t, func() {
		f.driveTries(t, task, []try{tryRefused, tryCannotResume, tryFails, tryExitsMidTurn})
	})
	for _, how := range []string{
		"crew refused its call's return: " + noResult,
		"its call did nothing: " + agent.ErrCannotResume.Error(),
		"its call failed: " + overloaded,
		"its call died: " + exitedMidTurn,
	} {
		if line := testTask + " stays at observing, since " + how + "\n"; !strings.Contains(withoutPaths(says), line) {
			t.Errorf("the driver printed\n%s\nwithout %q", says, line)
		}
	}
}

// Whatever the wording, a call is told each reason, question and answer, and what
// to do about it, and the limit's question names the step and holds the last reasons of each kind.
func TestWhatCallsAndTheLimitsQuestionSay(t *testing.T) {
	task := newTestCrew(t, "git").task(t)
	for name, c := range map[string]struct {
		text  string
		holds []string
	}{
		"a refusal":                     {refusalTold(noResultDirty), []string{noResultDirty, "Put that right", "return"}},
		"an answer":                     {answerTold("Keep the flag?", "Drop it."), []string{"Keep the flag?", "Drop it.", "Carry on with the step", "return"}},
		"a call stopped":                {stoppedTold, []string{"The user stopped", "git status and git log", "Carry on from what it left", "return"}},
		"a call cut short":              {cutShortTold, []string{"cut short", "git status and git log", "Carry on from what it left", "return"}},
		"a call that picks up the task": {pickUpTaskTold(task), []string{testTask, "already has work on its branch", "Carry on from its task file", "and its branch"}},
		"a call that picks up rounds": {pickUpRoundsTold(task, []ReviewRound{{Round: Round{Number: 3}}, {Round: Round{Number: 5}}}),
			[]string{testTask, "already has work on its branch", "rounds: 3 and 5", "Goal, Acceptance criteria, Out of scope and Decisions", "Don't read the whole task file or review the branch first"}},
		"a question of refusals": {tries{count: 3, refused: noResultDirty}.question("observing"), []string{"3", "observing", noResultDirty}},
		"a question of all":      {tries{count: 3, refused: noResult, failed: overloaded, died: exitedMidTurn}.question("observing"), []string{"3", "observing", noResult, overloaded, exitedMidTurn}},
	} {
		for _, part := range c.holds {
			if !strings.Contains(c.text, part) {
				t.Errorf("%s says %q, without %q", name, c.text, part)
			}
		}
	}
}
