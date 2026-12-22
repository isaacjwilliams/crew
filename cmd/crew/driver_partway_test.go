package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// A refusal goes on record before the next call, so a driver that stops between
// the two leaves the next driver to make that call: in the refused call's
// session, a side call's too, and told every reason.
func TestDriverMakesTheCallAfterARefusalAnotherRecorded(t *testing.T) {
	for _, step := range []worker.Step{worker.AddressingObserver{}, worker.Observing{}} {
		t.Run(step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, step)
			a := watched(t, agenttest.GivesUp(""), agenttest.Returns(asks))
			left := filepath.Join(task.Worktree(), "left.txt")
			a.starting = func(agent.Spec) error { return os.WriteFile(left, nil, 0o644) }
			// The writes are the first call, its end, then the next call.
			failWrite(t, task.RecordsPath(), 3)
			if err := f.driveWith(task, a); err == nil || len(a.started) != 1 {
				t.Fatalf("the first driver made %d calls and says %v, want it stopped after one", len(a.started), err)
			}
			a.starting = func(agent.Spec) error { return os.Remove(left) }
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMade(t, callsMade(t, task, a), []made{
				{"a", callRefused, told(step)},
				{"a", callReturned, refusalTold(noResultDirty)},
			})
		})
	}
}

// A call that dies runs again under the same driver: a worker call in its
// session, a side call afresh, and either told that the one before was cut
// short. Its end says that it died, and what of it crew could read.
func TestDriverRunsACallThatDiedAgain(t *testing.T) {
	const see = " (its output is in OUTPUT)"
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		why     string
	}{
		"no turn ended":             {agenttest.Exits(), "it exited before a turn ended: the agent exited in the middle of its turn" + see},
		"a bad exit after a result": {agenttest.ReturnsThenDies(foundNone), "it didn't exit of its own accord after a turn ended: "},
	} {
		for step, session := range map[worker.Step]string{worker.AddressingObserver{}: "a", worker.Observing{}: "b"} {
			t.Run(name+", at "+step.Name(), func(t *testing.T) {
				f := newTestCrew(t, "git")
				nothingLeftRunning(t)
				task := f.taskAt(t, step)
				a := watched(t, c.outcome, agenttest.Returns(asks))
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				wantMade(t, callsMade(t, task, a), []made{
					{"a", callCutShort, told(step)},
					{session, callReturned, told(step, cutShortTold)},
				})
				died := *callEnds(t, task)[0]
				why := strings.ReplaceAll(c.why, "OUTPUT", a.started[0].Output)
				if !died.Died || !strings.HasPrefix(died.Why, why) {
					t.Errorf("the call ended %+v, want it to have died, since %s", died, why)
				}
			})
		}
	}
}

// Calls that die count toward the step's limit, so a step whose calls always do
// ends in a question. One crew cut short on purpose doesn't, whatever its why.
func TestDriverAsksWhenEveryCallDies(t *testing.T) {
	f := newTestCrew(t, "git")
	nothingLeftRunning(t)
	task := f.taskAt(t, worker.Observing{})
	for range maxTries {
		id := add(t, task, Record{Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: "observer", Session: "s", Fresh: true, Host: f.Host}})
		add(t, task, Record{Payload: &CallEnded{Call: id.ID, Outcome: callCutShort, Why: "it exited before a turn ended"}})
	}
	a := watched(t, agenttest.Exits(), agenttest.Exits(), agenttest.Exits())
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if len(a.started) != maxTries {
		t.Errorf("the driver made %d calls, want %d", len(a.started), maxTries)
	}
	open, err := task.OpenQuestions()
	if err != nil || len(open) != 1 || open[0].Question().Kind != QuestionRetryLimit {
		t.Fatalf("the open questions are %+v, %v, want the retry limit's", open, err)
	}
	ends := callEnds(t, task)
	if text := open[0].Question().Text; !strings.Contains(text, ends[len(ends)-1].Why) {
		t.Errorf("the question is %q, without how the last call died: %s", text, ends[len(ends)-1].Why)
	}
}

// callEnds are how the task's calls ended, oldest first.
func callEnds(t *testing.T, task Task) []*CallEnded {
	t.Helper()
	var ends []*CallEnded
	for _, r := range recordsAfter(t, task, 0) {
		if e := r.CallEnded(); e != nil {
			ends = append(ends, e)
		}
	}
	return ends
}
