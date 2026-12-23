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

// Each record comes after the ones it follows, whatever their times and lines.
// Time, then the line, orders only what follows neither way.
func TestInOrder(t *testing.T) {
	noon := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	at := func(id string, late time.Duration, after ...string) Record {
		return Record{ID: id, At: noon.Add(late), After: after, Payload: &Stepped{}}
	}
	for name, c := range map[string]struct {
		records []Record
		want    string
		next    string // the ones the next record follows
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
		"what came after two clones' records": {
			[]Record{at("a", 0), at("b", time.Hour, "a"), at("c", 0, "a"), at("d", 0, "b", "c")}, "a c b d", "d",
		},
		"two that follow each other, which crew never writes": {
			[]Record{at("b", 0, "a"), at("a", time.Minute, "b")}, "b a", "",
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
			if next := strings.Join(notFollowed(c.records), " "); next != c.next {
				t.Errorf("the next record follows %s, want %s", next, c.next)
			}
		})
	}
}

// A record that says which ones it follows reads back as written, and one that
// follows a record no line holds isn't read.
func TestRecordsSayWhichTheyFollow(t *testing.T) {
	const follows = `{"id":"bbbbbbbb","at":"2026-11-25T10:00:00Z","by":"crew drive","after":["aaaaaaaa"],"stepped":{"step":"observing","move":"Under"}}`
	r, err := parseRecord([]byte(follows))
	if err != nil || !slices.Equal(r.After, []string{"aaaaaaaa"}) {
		t.Errorf("the record follows %q (%v), want aaaaaaaa", r.After, err)
	}
	if b, err := json.Marshal(r); err != nil || string(b) != follows {
		t.Errorf("written back = %s, %v; want\n%s", b, err, follows)
	}
	checkRefusals(t, map[string]string{
		strings.Replace(follows, "aaaaaaaa", "cccccccc", 1): "it follows cccccccc, which no line holds",
	})
}

// A clockCase is a task the driver takes on from a step whose record may be
// timed ahead.
type clockCase struct {
	calls []agenttest.Outcome // what each of the task's calls does
	// ready gives the task in that step, after any calls it has had there.
	ready func(t *testing.T, a *watchedAgent) (testCrew, Task)
	// then is what happens after each start of the driver but the last.
	then []func(t *testing.T, f testCrew, task Task)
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

func staysAsItIs(*testing.T, testCrew, Task) {}

var clockCases = map[string]clockCase{
	"a call that returns a result": {
		calls: []agenttest.Outcome{agenttest.Returns(foundOne), agenttest.Returns(addressed), agenttest.Returns(asks)},
		ready: inStep(worker.Observing{}),
		then:  []func(*testing.T, testCrew, Task){staysAsItIs},
	},
	"a call that returns a question": {
		calls: []agenttest.Outcome{agenttest.Returns(asks), agenttest.Returns(asks)},
		ready: inStep(worker.AddressingObserver{}),
		then:  []func(*testing.T, testCrew, Task){staysAsItIs, isAnswered, staysAsItIs},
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
		then: []func(*testing.T, testCrew, Task){staysAsItIs},
	},
	"a move out of the size check": {
		calls: []agenttest.Outcome{agenttest.Returns(asks)},
		ready: inStep(worker.CheckingSize{}),
		then:  []func(*testing.T, testCrew, Task){staysAsItIs},
	},
	"an answered question": {
		calls: []agenttest.Outcome{agenttest.Returns(asks), agenttest.Returns(asks)},
		ready: inStepAfterACall(worker.Observing{}),
		then:  []func(*testing.T, testCrew, Task){isAnswered, staysAsItIs},
	},
	"crew's question at the try limit": {
		calls: []agenttest.Outcome{agenttest.GivesUp(""), agenttest.GivesUp(""), agenttest.GivesUp(""), agenttest.Returns(asks)},
		ready: inStep(worker.Observing{}),
		then:  []func(*testing.T, testCrew, Task){staysAsItIs, isAnswered, staysAsItIs},
	},
	"the question about an abandoned parent's base": {
		ready: func(t *testing.T, _ *watchedAgent) (testCrew, Task) {
			f, task := baseCheckedTask(t, true)
			if err := f.parent().SetStatus(Abandoned, "test"); err != nil {
				t.Fatal(err)
			}
			return f, f.enter(t, task, worker.Observing{})
		},
		then: []func(*testing.T, testCrew, Task){staysAsItIs, func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "base", "main")
			isAnswered(t, f, task)
		}, staysAsItIs},
	},
	"a conflict the base check found": {
		ready: func(t *testing.T, _ *watchedAgent) (testCrew, Task) {
			f, task := baseCheckedTask(t, true)
			conflictingParent(t, f)
			return f, f.enter(t, task, worker.Observing{})
		},
		then: []func(*testing.T, testCrew, Task){staysAsItIs},
	},
	"a call that a usage limit ended": {
		calls: []agenttest.Outcome{agenttest.EndsWith(agent.UsageLimit{}), agenttest.GivesUp(""), agenttest.Returns(asks)},
		ready: inStepAfterACall(worker.Observing{}),
		then:  []func(*testing.T, testCrew, Task){staysAsItIs},
	},
	"a newer call with no end on record": {
		calls: []agenttest.Outcome{agenttest.EndsWith(agent.UsageLimit{})},
		ready: func(t *testing.T, a *watchedAgent) (testCrew, Task) {
			f, task := inStepAfterACall(worker.Observing{})(t, a)
			step := recordsAfter(t, task, 0)[0].ID
			follow(t, task, &Called{Step: step, Session: agent.NewUUID(), Fresh: true, Host: f.Host})
			return f, task
		},
		then: []func(*testing.T, testCrew, Task){staysAsItIs},
	},
}

// follow adds a record that follows the driver's records so far, as one the
// driver writes does.
func follow(t *testing.T, task Task, p Payload) Record {
	t.Helper()
	return add(t, task, Record{After: notFollowed(recordsAfter(t, task, 0)), Payload: p})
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

// timeAhead gives the record of the step the task is in a time that much later
// than its own, with those of the calls that have ended there when callsToo.
func timeAhead(t *testing.T, task Task, ahead time.Duration, callsToo bool) {
	t.Helper()
	records := recordsAfter(t, task, 0)
	at, _, _ := stepIn(records)
	for i, r := range records {
		_, ended := endOf(records, r.ID)
		if r.ID == at.ID || callsToo && (r.CallEnded() != nil || ended) {
			records[i].At = r.At.Add(ahead)
		}
	}
	rewriteRecords(t, task, records)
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
	timeAhead(t, task, ahead, callsToo)
	if err := f.commitLedger("clock"); err != nil { // so the commits below are only the driver's
		t.Fatal(err)
	}
	before := len(recordsAfter(t, task, 0))
	from, _ := git(f.Home, "rev-parse", "HEAD")
	began := time.Now().Truncate(time.Second)

	var did []string
	start := func() { did = append(did, fmt.Sprintf("the driver says %v", f.driveWith(task, a))) }
	start()
	for _, then := range c.then {
		then(t, f, task)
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
func TestDriverGoesOnAsWithItsClockRight(t *testing.T) {
	for name, c := range clockCases {
		t.Run(name, func(t *testing.T) {
			want := c.run(t, 0, false)
			for _, ahead := range []time.Duration{time.Minute, 24 * time.Hour} {
				for _, callsToo := range []bool{false, true} {
					if got := c.run(t, ahead, callsToo); got != want {
						t.Errorf("with the step %s ahead (its calls too: %v), it did\n%s\nwant\n%s", ahead, callsToo, got, want)
					}
				}
			}
		})
	}
}
