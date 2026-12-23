package main

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Each record comes after the ones it says it does, whatever their times and
// lines. Time, then the line, orders only the others.
func TestInOrder(t *testing.T) {
	noon := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	at := func(id string, late time.Duration, after ...string) Record {
		return Record{ID: id, At: noon.Add(late), After: after, Payload: &Stepped{}}
	}
	for name, c := range map[string]struct {
		records []Record
		want    string
		next    string // the ones the next record comes after
	}{
		"by time and line, with nothing said": {
			[]Record{at("c", time.Minute), at("a", 0), at("b", 0)}, "a b c", "c a b",
		},
		"one timed ahead": {
			[]Record{at("a", 0), at("b", time.Hour, "a"), at("c", 0, "b")}, "a b c", "c",
		},
		"one timed ahead, after a merge put the later ones first": {
			[]Record{at("d", 0, "c"), at("c", 0, "b"), at("a", 0), at("b", time.Hour, "a")}, "a b c d", "d",
		},
		"two clones' records, one's timed ahead": {
			[]Record{at("a", 0), at("b", time.Hour, "a"), at("c", 0, "a")}, "a c b", "b c",
		},
		"two clones' records, two from one of them": {
			[]Record{at("a", 0), at("b", time.Minute, "a"), at("d", 3*time.Minute, "b"), at("c", 2*time.Minute, "a")}, "a b c d", "d c",
		},
		// The one that joins the two clones' leaves the order of theirs as it was.
		"and one after both, on a clock behind theirs": {
			[]Record{at("a", 0), at("b", time.Minute, "a"), at("d", 3*time.Minute, "b"), at("c", 2*time.Minute, "a"), at("e", -time.Hour, "d", "c")}, "a b c d e", "e",
		},
		"beside other kinds of record": {
			[]Record{at("a", 0), {ID: "q", At: noon, Payload: &Question{}}}, "a", "a",
		},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, r := range inOrder(c.records) {
				got = append(got, r.ID)
			}
			if got := strings.Join(got, " "); got != c.want {
				t.Errorf("the order is %s, want %s", got, c.want)
			}
			if next := strings.Join(latest(c.records), " "); next != c.next {
				t.Errorf("the next record comes after %s, want %s", next, c.next)
			}
		})
	}
}

// A record isn't read when it comes after one that no line holds.
func TestRecordsComeAfterOnlyOnesOnFile(t *testing.T) {
	checkRefusals(t, map[string]string{
		`{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew drive","after":["cccccccc"],"stepped":{"step":"observing","move":"Under"}}`: "it comes after cccccccc, which no line holds",
	})
}

// A call comes after the step it was made in, and its end and the next step,
// added together, come after it in turn. A question says nothing of it.
func TestAddedRecordsComeAfterTheDriversLast(t *testing.T) {
	task := learnTask(t, "## Log\n")
	step := add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	call := add(t, task, Record{Payload: &Called{Step: step.ID, Session: "s", Host: "here"}})
	end, asked, next := newRecord("test", nil), newRecord("test", nil), newRecord("test", nil)
	end.Payload = &CallEnded{Call: call.ID, Outcome: callReturned, Result: json.RawMessage(foundOne)}
	asked.Payload = &Question{Kind: QuestionWorker, Asker: "worker", For: "user", Text: "What now?"}
	next.Payload = &Stepped{Step: "addressing-observer", Move: "Found"}
	if err := task.AddRecords(end, asked, next); err != nil {
		t.Fatal(err)
	}
	want := [][]string{nil, {step.ID}, {call.ID}, nil, {end.ID}}
	for i, r := range recordsAfter(t, task, 0) {
		if !slices.Equal(r.After, want[i]) {
			t.Errorf("record %d comes after %q, want %q", i+1, r.After, want[i])
		}
	}
}

// turnedRound are the task's records with both their lines and their times the
// other way round, so only what they come after says which was made first.
func turnedRound(t *testing.T, task Task) []Record {
	t.Helper()
	records := recordsAfter(t, task, 0)
	for i := range records {
		records[i].At = records[i].At.Add(-time.Duration(i) * time.Hour)
	}
	slices.Reverse(records)
	return records
}

// What a step's calls leave the next one goes by the order they were made in,
// whatever their lines and times.
func TestTriesGoByTheOrderOfTheCalls(t *testing.T) {
	task := learnTask(t, "## Log\n")
	at := add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	for _, why := range []string{"first", "second"} {
		call := add(t, task, Record{Payload: &Called{Step: at.ID, Session: why, Host: "here"}})
		add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callRefused, Why: why}})
	}
	records := turnedRound(t, task)
	if tried := triesAt(records, at); tried.refused != "second" {
		t.Errorf("the last return refused was refused because %q, want second", tried.refused)
	}
}

// What a session's next call starts from is what its last one left, whatever
// the lines and times of the two.
func TestASessionsLastCallIsTheLastMade(t *testing.T) {
	task := learnTask(t, "## Log\n")
	at := add(t, task, Record{Payload: &Stepped{Step: "observing", Move: "Under"}})
	for _, ended := range []CallEnded{
		{Outcome: callRefused, Why: "no result", Usage: agent.Usage{Context: 10}},
		{Outcome: callDied, Why: "killed", Usage: agent.Usage{Context: 20}},
	} {
		ended.Call = add(t, task, Record{Payload: &Called{Step: at.ID, Session: "s", Host: "here"}}).ID
		add(t, task, Record{Payload: &ended})
	}
	records := turnedRound(t, task)
	if lastReturned(records, "s", "observing") {
		t.Error("the session's last call is said to have returned, want the one that died")
	}
	if context := lastContext(records, "s"); context != 20 {
		t.Errorf("the session's context is %d, want the last call's, 20", context)
	}
}

// A clockCase is a task the driver takes on from a step whose record may be
// timed ahead.
type clockCase struct {
	calls []agenttest.Outcome // what each of the task's calls does
	// ready gives the task in that step, after any calls it has had there.
	ready func(t *testing.T, a *watchedAgent) (testCrew, Task)
	// answer settles the question the driver stops at, for a case that goes on
	// from there.
	answer func(t *testing.T, f testCrew, task Task)
}

// inStep readies a task in step.
func inStep(step worker.Step) func(*testing.T, *watchedAgent) (testCrew, Task) {
	return func(t *testing.T, _ *watchedAgent) (testCrew, Task) {
		f := newTestCrew(t, "git")
		return f, f.taskAt(t, step)
	}
}

// inStepAfterACall readies a task in step, once the driver has started there and
// stopped.
func inStepAfterACall(step worker.Step) func(*testing.T, *watchedAgent) (testCrew, Task) {
	return func(t *testing.T, a *watchedAgent) (testCrew, Task) {
		f, task := inStep(step)(t, a)
		f.driveWith(task, a)
		return f, task
	}
}

func isAnswered(t *testing.T, _ testCrew, task Task) { answerOpen(t, task, "Drop it.") }

var clockCases = map[string]clockCase{
	"a call that returns a result": {
		calls: []agenttest.Outcome{agenttest.Returns(foundOne), agenttest.Returns(addressed), agenttest.Returns(asks)},
		ready: inStep(worker.Observing{}),
	},
	"a call that returns a question": {
		calls:  []agenttest.Outcome{agenttest.Returns(asks), agenttest.Returns(asks)},
		ready:  inStep(worker.AddressingObserver{}),
		answer: isAnswered,
	},
	"a return kept while its work waited": {
		calls: []agenttest.Outcome{agenttest.Returns(prText)},
		ready: func(t *testing.T, a *watchedAgent) (testCrew, Task) {
			openingPRDoes(t, listsPRs)
			f, task := inStep(worker.OpeningPR{})(t, a)
			f.fakes.gh.Down = true
			f.driveWith(task, a)
			f.fakes.gh.Down = false
			return f, task
		},
	},
	"a move out of the size check": {
		calls: []agenttest.Outcome{agenttest.Returns(asks)},
		ready: inStep(worker.CheckingSize{}),
	},
	"an answered question": {
		calls:  []agenttest.Outcome{agenttest.Returns(asks), agenttest.Returns(asks)},
		ready:  inStepAfterACall(worker.Observing{}),
		answer: isAnswered,
	},
	"crew's question at the try limit": {
		calls:  []agenttest.Outcome{agenttest.GivesUp(""), agenttest.GivesUp(""), agenttest.GivesUp(""), agenttest.Returns(asks)},
		ready:  inStep(worker.Observing{}),
		answer: isAnswered,
	},
	"the question about an abandoned parent's base": {
		ready: func(t *testing.T, _ *watchedAgent) (testCrew, Task) {
			f, task := baseCheckedTask(t, true)
			if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
				t.Fatal(err)
			}
			return f, f.enter(t, task, worker.Observing{})
		},
		answer: func(t *testing.T, f testCrew, task Task) {
			f.otherTask(t, "agent/other")
			f.set(t, task, "base", "agent/other")
			isAnswered(t, f, task)
		},
	},
	"a conflict the base check found": {
		ready: func(t *testing.T, _ *watchedAgent) (testCrew, Task) {
			f, task := baseCheckedTask(t, true)
			conflictingParent(t, f)
			return f, f.enter(t, task, worker.Observing{})
		},
	},
	"a call that a usage limit ended": {
		calls: []agenttest.Outcome{agenttest.EndsWith(agent.UsageLimit{}), agenttest.GivesUp(""), agenttest.Returns(asks)},
		ready: inStepAfterACall(worker.Observing{}),
	},
	"a newer call with no end on record": {
		calls: []agenttest.Outcome{agenttest.EndsWith(agent.UsageLimit{})},
		ready: func(t *testing.T, a *watchedAgent) (testCrew, Task) {
			f, task := inStepAfterACall(worker.Observing{})(t, a)
			step := recordsAfter(t, task, 0)[0].ID
			add(t, task, Record{Payload: &Called{Step: step, Session: agent.NewUUID(), Fresh: true, Host: f.Host}})
			return f, task
		},
	},
}

// rewriteRecords writes the task's records file again, with these records.
func rewriteRecords(t *testing.T, task Task, records []Record) {
	t.Helper()
	var lines strings.Builder
	for _, r := range records {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(append(b, '\n'))
	}
	if err := os.WriteFile(task.RecordsPath(), []byte(lines.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// dateAhead gives the task's records that is picks a time that much later than
// their own.
func dateAhead(t *testing.T, task Task, ahead time.Duration, is func(records []Record, r Record) bool) {
	t.Helper()
	records := recordsAfter(t, task, 0)
	for i, r := range records {
		if is(records, r) {
			records[i].At = r.At.Add(ahead)
		}
	}
	rewriteRecords(t, task, records)
}

func currentStep(records []Record, r Record) bool {
	at, _, _ := stepIn(records)
	return r.ID == at.ID
}

// endedCall picks each call that has ended, and its end.
func endedCall(records []Record, r Record) bool {
	_, ended := endOf(records, r.ID)
	return ended || r.CallEnded() != nil
}

// driveInTime runs the driver on the task, and fails the test when it hasn't
// stopped after 30 seconds, as when it makes the same move over and over.
func driveInTime(t *testing.T, f testCrew, task Task, a agent.Agent) error {
	t.Helper()
	stopped := make(chan error, 1)
	go func() { stopped <- f.driveWith(task, a) }()
	select {
	case err := <-stopped:
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("the driver hadn't stopped after 30 seconds")
		return nil
	}
}

// madeUp is an ID, a session or a commit, which no two runs share.
var madeUp = regexp.MustCompile(`\b([0-9a-f]{40}|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}|[0-9a-f]{8})\b`)

// run takes the task on from its step, whose record is timed ahead by ahead. It
// gives all that the driver said, recorded, committed and started, but for the
// records' times, and with each ID, session and commit numbered as it first
// comes. It checks that each record made meanwhile has the time it was made.
func (c clockCase) run(t *testing.T, ahead time.Duration, callsToo bool) string {
	t.Helper()
	nothingLeftRunning(t)
	a := watched(t, c.calls...)
	f, task := c.ready(t, a)
	dateAhead(t, task, ahead, currentStep)
	if callsToo {
		dateAhead(t, task, ahead, endedCall)
	}
	if err := f.commitLedger("clock"); err != nil { // so the commits below are only the driver's
		t.Fatal(err)
	}
	before := len(recordsAfter(t, task, 0))
	from := gitOut(t, f.Home, "rev-parse", "HEAD")
	began := time.Now().Truncate(time.Second)

	var did []string
	start := func() { did = append(did, fmt.Sprintf("the driver says %v", driveInTime(t, f, task, a))) }
	start()
	start() // the next driver, before the clock has caught up
	if c.answer != nil {
		c.answer(t, f, task)
		start()
		start()
	}
	for i, r := range recordsAfter(t, task, 0) {
		if i >= before && (r.At.Before(began) || r.At.After(time.Now())) {
			t.Errorf("%s is timed %s, not when it was made", dumpRecord(r), r.At)
		}
		r.At = time.Time{}
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		did = append(did, string(b))
	}
	did = append(did, fmt.Sprintf("commits %q", f.recordCommits(t, task, from)))
	for _, spec := range a.started {
		did = append(did, fmt.Sprintf("started %s, resumed %v: %q", spec.Session, spec.Resume, spec.Prompt))
	}
	numbers := map[string]string{}
	text := strings.ReplaceAll(strings.Join(did, "\n"), f.Home, "HOME")
	return madeUp.ReplaceAllStringFunc(text, func(id string) string {
		if numbers[id] == "" {
			numbers[id] = fmt.Sprintf("#%d", len(numbers)+1)
		}
		return numbers[id]
	})
}

// A step's record timed ahead of this machine's clock, alone or with the calls
// that ended there, changes nothing the driver does.
func TestDriverDoesTheSameWithAStepTimedAhead(t *testing.T) {
	for name, c := range clockCases {
		t.Run(name, func(t *testing.T) {
			want := c.run(t, 0, false)
			for _, callsToo := range []bool{false, true} {
				if got := c.run(t, 24*time.Hour, callsToo); got != want {
					t.Errorf("with the step a day ahead (its calls too: %v), it did\n%s\nwant\n%s", callsToo, got, want)
				}
			}
		})
	}
}
