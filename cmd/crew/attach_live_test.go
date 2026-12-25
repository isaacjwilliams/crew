package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// theReturn is what a call that returned gave. The view doesn't show it.
var theReturn = json.RawMessage(`{}`)

// startCall puts a call on record at that time, for the step the task is in, as
// the driver does before it starts one.
func (f testCrew) startCall(t *testing.T, task Task, session string, at time.Time) Record {
	t.Helper()
	place, err := driver{Crew: f.Crew, task: task}.current()
	if err != nil {
		t.Fatal(err)
	}
	return add(t, task, Record{At: at, Payload: &Called{Step: place.at.ID, Role: agent.Implementer, Session: session, Host: f.Host}})
}

// writes appends text to a file of the task's runs: a call's output, or
// drive.log.
func (f testCrew) writes(t *testing.T, file, text string) {
	t.Helper()
	log, err := openLog(f.path("runs", "p", testTask, file))
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	if _, err := log.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// does writes the events to the call's output, as the call does.
func (f testCrew) does(t *testing.T, call Record, events ...agent.Event) {
	t.Helper()
	for _, e := range events {
		f.writes(t, call.ID+".jsonl", string(agenttest.Line(e)))
	}
}

// says are the lines the view shows between its top line and its bar, without
// the blank ones or the calls' headings.
func (m *attachView) says() []string {
	return slices.DeleteFunc(uncoloredLines(m.lines), func(l string) bool { return l == "" || strings.HasPrefix(l, "Call ") })
}

func wantSays(t *testing.T, m *attachView, want ...string) {
	t.Helper()
	if got := m.says(); !slices.Equal(got, want) {
		t.Errorf("the view shows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The view shows what a call and crew write as they write it, and goes on to
// the next call as it starts. It misses none that starts and ends between two
// beats.
func TestTheLiveViewFollowsATasksCalls(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	first := f.startCall(t, task, "s", time.Now())
	f.writes(t, "drive.log", "synced\n")
	f.does(t, first, agent.Said{Text: "Reading."})
	m := newAttachView(f.Crew, task, agenttest.New())
	wantSays(t, m, "crew: synced", "Reading.")

	line := string(agenttest.Line(agent.Said{Text: "Writing."}))
	f.writes(t, first.ID+".jsonl", line[:9])
	f.writes(t, "drive.log", "holding ")
	m.Update(beat{})
	wantSays(t, m, "crew: synced", "Reading.")
	f.writes(t, first.ID+".jsonl", line[9:])
	f.writes(t, "drive.log", "on\n")
	m.Update(beat{})
	wantSays(t, m, "crew: synced", "Reading.", "Writing.", "crew: holding on")

	f.does(t, first, agent.Said{Text: "Done."})
	add(t, task, Record{Payload: &CallEnded{Call: first.ID, Outcome: callReturned, Result: theReturn}})
	f.writes(t, "drive.log", "moved on\n")
	second := f.startCall(t, task, "s2", time.Now())
	f.does(t, second, agent.Said{Text: "Second."})
	add(t, task, Record{Payload: &CallEnded{Call: second.ID, Outcome: callReturned, Result: theReturn}})
	third := f.startCall(t, task, "s3", time.Now())
	m.Update(beat{})
	wantSays(t, m, "crew: synced", "Reading.", "Writing.", "crew: holding on", "Done.", "crew: moved on", "Second.")
	f.does(t, third, agent.Said{Text: "Third."})
	m.Update(beat{})
	if got := m.says(); got[len(got)-1] != "Third." {
		t.Errorf("the view ends with %q, want what the third call says as it runs", got[len(got)-1])
	}
	var headed []string
	for _, l := range uncoloredLines(m.lines) {
		if heading, ok := strings.CutPrefix(l, "Call "); ok {
			headed = append(headed, heading[:len(first.ID)])
		}
	}
	if want := []string{first.ID, second.ID, third.ID}; !slices.Equal(headed, want) {
		t.Errorf("the view has headings for the calls %q, want %q", headed, want)
	}
}

// The view opens on the last call alone. What crew wrote on its way to the call
// is above it, and what it has written since is under what the call did.
func TestTheLiveViewOpensOnTheLastCall(t *testing.T) {
	start := time.Date(2026, 12, 1, 10, 0, 30, 0, time.Local)
	crews := []string{"2026-12-01 09:59 it waits: no network", "Try again.", "2026-12-01 10:00 it waits: no disk", "2026-12-01 10:01 it waits: no base"}
	stands := []string{"", "At implementing, its call returned.",
		"Crew goes on from implementing, to do what that return asks for. Its last line above may say what holds it up."}
	for name, c := range map[string]struct {
		ranFor time.Duration // 0 while it runs
		above  int           // how many of crew's lines are above the call
		stands []string
	}{
		"it runs":                         {above: 3},
		"it ended in a later minute":      {ranFor: 45 * time.Second, above: 3, stands: stands},
		"it ended in the minute it began": {ranFor: 15 * time.Second, above: 2, stands: stands},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Implementing{})
			f.writes(t, "drive.log", strings.Join(crews, "\n")+"\n")
			first := f.startCall(t, task, "s", start.Add(-time.Hour))
			f.does(t, first, agent.Said{Text: "First."})
			add(t, task, Record{At: start.Add(-time.Minute), Payload: &CallEnded{Call: first.ID, Outcome: callReturned, Result: theReturn}})
			last := f.startCall(t, task, "s", start)
			f.does(t, last, agent.Said{Text: "Second."})
			if c.ranFor > 0 {
				add(t, task, Record{At: start.Add(c.ranFor), Payload: &CallEnded{Call: last.ID, Outcome: callReturned, Result: theReturn}})
			}
			m := newAttachView(f.Crew, task, agenttest.New())
			m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
			var want []string
			for _, l := range crews {
				want = append(want, "crew: "+l)
			}
			want = slices.Insert(want, c.above, "Call "+last.ID+": the implementer, for implementing, at 2026-12-01 10:00", "Second.")
			want = append(want, c.stands...)
			if got := uncoloredLines(m.lines); !slices.Equal(got, want) {
				t.Errorf("the view opens with\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

// A call that ends while the view opens has what crew wrote since under it.
func TestTheLiveViewOpensAsItsCallEnds(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	start := time.Date(2026, 12, 1, 10, 0, 30, 0, time.Local)
	call := f.startCall(t, task, "s", start)
	m := newAttachView(f.Crew, task, agenttest.New()) // its records have the call running
	add(t, task, Record{At: start.Add(15 * time.Second), Payload: &CallEnded{Call: call.ID, Outcome: callReturned, Result: theReturn}})
	if got, want := m.firstMinuteAfter(call), start.Truncate(time.Minute); !got.Equal(want) {
		t.Errorf("crew's lines go under the call from %s, want from %s", got, want)
	}
}

// A view opened before the task's first call shows every call that comes, even
// when several do between two beats.
func TestTheLiveViewShowsEachCallSinceItOpened(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	m := newAttachView(f.Crew, task, agenttest.New())
	first := f.startCall(t, task, "s", time.Now())
	f.does(t, first, agent.Said{Text: "First."})
	add(t, task, Record{Payload: &CallEnded{Call: first.ID, Outcome: callReturned, Result: theReturn}})
	f.does(t, f.startCall(t, task, "s2", time.Now()), agent.Said{Text: "Second."})
	m.Update(beat{})
	wantSays(t, m, "Crew goes on from implementing.", "First.", "Second.")
}

// putsBack starts a call, does then, and puts the task's records back, as the
// driver does when it can't commit a call's.
func (f testCrew) putsBack(t *testing.T, task Task, then func()) {
	t.Helper()
	before, err := os.ReadFile(task.RecordsPath())
	if err != nil {
		t.Fatal(err)
	}
	f.startCall(t, task, "s", time.Now())
	then()
	if err := replaceFile(task.RecordsPath(), before); err != nil {
		t.Fatal(err)
	}
}

// The driver puts the records back when it can't commit a call's. The view then
// shows the task as it was before the call, and each call once.
func TestTheLiveViewLetsGoOfACallOffTheRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	m := newAttachView(f.Crew, task, agenttest.New())
	see := func() { m.Update(beat{}) }
	f.putsBack(t, task, see)
	see()
	if want := testTask + " · implementing · no call yet"; m.topLine() != want {
		t.Errorf("the top line is %q, want %q", m.topLine(), want)
	}

	call := f.startCall(t, task, "s", time.Now())
	f.does(t, call, agent.Said{Text: "Reading."})
	add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callFailed, Why: "no network"}})
	see()
	f.putsBack(t, task, see)
	see()
	wantSays(t, m, "Reading.", "At implementing, its call failed: no network.", "Crew goes on from implementing.")
}

// When it can't read a call's output, the view says so once and stays at that
// call, so it shows all of it before the next. Its top line is about the last.
func TestTheLiveViewSaysWhatItCannotReadYet(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	start := time.Now()
	first := f.startCall(t, task, "s", start.Add(-time.Hour))
	f.does(t, first, agent.TurnEnded{}, agent.Said{Text: "Reading."})
	a := watched(t)
	m := newAttachView(f.Crew, task, a)
	m.now = func() time.Time { return start.Add(time.Minute) }
	f.does(t, first, agent.Said{Text: "Done."})
	add(t, task, Record{Payload: &CallEnded{Call: first.ID, Outcome: callReturned, Result: theReturn}})
	f.enter(t, task, worker.Exhaling{})
	second := f.startCall(t, task, "s2", start)
	f.does(t, second, agent.Said{Text: "Second."})
	a.readErr = errors.New("the disk is gone")
	wantTop := func(want string) {
		t.Helper()
		m.Update(beat{})
		if got := m.topLine(); got != testTask+" · exhaling · "+want {
			t.Errorf("the top line is %q, want it to end %q", got, want)
		}
	}
	wantTop("call has run for 1m0s")
	add(t, task, Record{At: start.Add(2 * time.Minute), Payload: &CallEnded{Call: second.ID, Outcome: callFailed, Why: "no network",
		Usage: agent.Usage{Context: 9_000, Models: map[string]agent.Spend{"m": {Input: 9_000, Dollars: 4}}}}})
	wantTop("last call ran for 2m0s · 9k tokens of context · $4.00")
	unread := []string{"Reading.", "crew couldn't read all there is to show: the disk is gone"}
	stands := []string{"At exhaling, its call failed: no network.", "Crew goes on from exhaling."}
	wantSays(t, m, slices.Concat(unread, stands)...)
	a.readErr = nil
	m.Update(beat{})
	wantSays(t, m, slices.Concat(unread, stands, []string{"Done.", "Second."}, stands)...)
}

// When the call it follows goes off the record, the view opens afresh: at the
// end, though the user had scrolled up, and saying again what it can't read.
func TestTheLiveViewOpensAfreshAtTheEnd(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	a := watched(t)
	a.readErr = errors.New("the disk is gone")
	call := f.startCall(t, task, "s", time.Now())
	add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callFailed, Why: "no network"}})
	var m *attachView
	f.putsBack(t, task, func() {
		m = newAttachView(f.Crew, task, a)
		m.Update(tea.WindowSizeMsg{Width: 200, Height: 3})
		m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
	})
	m.Update(beat{})
	wantSays(t, m, "crew couldn't read all there is to show: the disk is gone",
		"At implementing, its call failed: no network.", "Crew goes on from implementing.")
	if screen := ansi.Strip(m.View().Content); !strings.Contains(screen, "Crew goes on from implementing.") {
		t.Errorf("the screen shows %q, want the end of the transcript", screen)
	}
}

// The view reads a call's output against the schema of the step it was made in,
// as the driver does, so it can tell when a turn ends without its result.
func TestTheLiveViewReadsACallAgainstItsStepsSchema(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	f.startCall(t, task, "s", time.Now())
	a := watched(t)
	newAttachView(f.Crew, task, a)
	if want := (worker.Implementing{}).Call().Schema; !bytes.Equal(a.readAs.Schema, want) {
		t.Errorf("the call's output was read against the schema %q, want implementing's", a.readAs.Schema)
	}
}

func TestTheLiveViewSaysWhereAnotherHostsCallWrote(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	start := time.Now()
	add(t, task, Record{At: start, Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: agent.Implementer, Session: "s", Host: "elsewhere"}})
	m := newAttachView(f.Crew, task, agenttest.New())
	if got := strings.Join(uncoloredLines(m.lines), " "); !strings.Contains(got, "It ran on elsewhere, and what it wrote is there") {
		t.Errorf("the view shows %q, want where the call's output is", got)
	}
	m.now = func() time.Time { return start.Add(time.Minute) }
	if got, want := m.topLine(), testTask+" · implementing · call has run for 1m0s"; got != want {
		t.Errorf("the top line is %q, want %q: the call's context and cost are there too", got, want)
	}
}

// The top line says how long the call has run, and its context and cost as of
// the last time the agent gave them.
func TestTheLiveViewsTopLine(t *testing.T) {
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local)
	usage := func(context int, dollars float64) agent.Usage {
		return agent.Usage{Context: context, Models: map[string]agent.Spend{"m": {Input: context, Dollars: dollars}}}
	}
	turnEnds := agent.TurnEnded{Return: agent.Return{Usage: usage(84_000, 5)}}
	const top = testTask + " · implementing · "
	for name, c := range map[string]struct {
		does    []agent.Event
		resumes bool       // an earlier call of its session ended at 08:30
		ended   *CallEnded // how it ended, at 09:12:04
		want    string
	}{
		"a fresh session's first turn": {
			want: "call has run for 5m3s · its context and cost come when its first turn ends",
		},
		"a resumed session's first turn": {
			resumes: true,
			want: "call has run for 5m3s · 60k tokens of context as of 2026-12-01 08:30, when its session's last call ended · " +
				"its cost comes when its first turn ends",
		},
		"a turn has ended, in a session that had spent $2": {
			does: []agent.Event{turnEnds, agent.Said{Text: "More."}}, resumes: true,
			want: "call has run for 5m3s · 84k tokens of context · $3.00 as of the end of its last turn",
		},
		"the call has ended": {
			does: []agent.Event{turnEnds}, ended: &CallEnded{Outcome: callReturned, Result: theReturn, Usage: usage(90_000, 6)},
			want: "last call ran for 12m4s · 90k tokens of context · $6.00",
		},
		"the call died before any turn ended": {
			ended: &CallEnded{Outcome: callDied, Why: "killed"},
			want:  "last call ran for 12m4s · it reported no context or cost",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Implementing{})
			if c.resumes {
				earlier := f.startCall(t, task, "s", start.Add(-time.Hour))
				add(t, task, Record{At: start.Add(-time.Minute), Payload: &CallEnded{Call: earlier.ID, Outcome: callReturned, Result: theReturn,
					Exited: true, Usage: usage(60_000, 2), LastActive: start.Add(-30 * time.Minute)}})
			}
			call := f.startCall(t, task, "s", start)
			f.does(t, call, c.does...)
			if c.ended != nil {
				c.ended.Call = call.ID
				add(t, task, Record{At: start.Add(12*time.Minute + 4*time.Second), Payload: c.ended})
			}
			m := newAttachView(f.Crew, task, agenttest.New())
			m.now = func() time.Time { return start.Add(5*time.Minute + 3*time.Second) }
			if got := m.topLine(); got != top+c.want {
				t.Errorf("the top line is\n%s\nwant\n%s", got, top+c.want)
			}
		})
	}
}

// With no call running, the view ends with how the last one ended and what the
// task waits on.
func TestTheLiveViewSaysWhatTheTaskWaitsOn(t *testing.T) {
	returned := &CallEnded{Outcome: callReturned, Result: theReturn}
	lifts := inAnHour()
	for name, c := range map[string]struct {
		ended *CallEnded                       // how implementing's call ended
		then  func(*testing.T, testCrew, Task) // what happened since
		want  string
	}{
		"no call yet": {
			want: "Crew goes on from implementing.",
		},
		"a call that failed, to run again": {
			ended: &CallEnded{Outcome: callFailed, Why: "no network"},
			want:  "At implementing, its call failed: no network.\nCrew goes on from implementing.",
		},
		"a return whose work waits, whatever holds calls back": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { pause(t, f, "p") },
			want:  "At implementing, its call returned.\nCrew goes on from implementing, to do what that return asks for.",
		},
		"a return whose work waits, as crew noted": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { f.writes(t, "drive.log", "no network\n") },
			want:  "crew: no network\nAt implementing, its call returned.\nCrew goes on from implementing, to do what that return asks for. Its last line above may say what holds it up.",
		},
		"a paused project": {
			ended: &CallEnded{Outcome: callCutShort, Why: "a pause"},
			then:  func(t *testing.T, f testCrew, task Task) { pause(t, f, "p") },
			want:  "At implementing, its call was cut short: a pause.\nThe next call, for implementing, waits: p is paused; 'crew resume --project p' lets its work go on.",
		},
		"a usage limit": {
			ended: &CallEnded{Outcome: callUsageLimited, Until: lifts},
			want: "At implementing, its call reached a usage limit, which lifts at " + lifts.Local().Format(logTime) + ".\n" +
				"The next call, for implementing, waits: p is at a usage limit, which lifts at " + lifts.Local().Format(logTime) + ".",
		},
		"a restack": {
			ended: &CallEnded{Outcome: callFailed, Why: "no network"},
			then: func(t *testing.T, f testCrew, task Task) {
				add(t, task, Record{Payload: &Restack{Reason: "parent moved", Branch: testBranch, From: "a", Base: "main", Cut: "b", Onto: "c", NewBase: "main"}})
			},
			want: "At implementing, its call failed: no network.\n" +
				"The next call, for implementing, waits: crew is restacking " + testTask + ", or was stopped while it did, so no call started.",
		},
		"GitHub, in a step that makes no call": {
			ended: returned,
			then: func(t *testing.T, f testCrew, task Task) {
				f.enter(t, task, worker.HandingOver{})
				f.writes(t, "drive.log", "handing-over waits on origin or GitHub: no network\n")
			},
			want: "crew: handing-over waits on origin or GitHub: no network\nAt implementing, its call returned.\n" +
				"Crew goes on from handing-over. Its last line above may say what holds it up.",
		},
		"a question for the lead": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { f.blockedOn(t, task, "lead", "Red or blue?") },
			want:  "At implementing, its call returned.\nIt waits on the lead to answer: Red or blue?",
		},
		"a question for the goal lead": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { f.blockedOn(t, task, "goal-lead", "Red or blue?") },
			want:  "At implementing, its call returned.\nIt waits on the goal lead to answer: Red or blue?",
		},
		"a question handed on to the user": {
			ended: returned,
			then: func(t *testing.T, f testCrew, task Task) {
				add(t, task, Record{Payload: &HandedOn{Question: f.blockedOn(t, task, "goal-lead", "Red or blue?").ID, Why: "It's a matter of taste."}})
			},
			want: "At implementing, its call returned.\nIt waits on the user to answer: Red or blue?",
		},
		"an answered question": {
			ended: returned,
			then: func(t *testing.T, f testCrew, task Task) {
				add(t, task, Record{Payload: &Answered{Question: f.blockedOn(t, task, "goal-lead", "Red or blue?").ID, Text: "Red."}})
			},
			want: "At implementing, its call returned.\nCrew goes on from blocked.",
		},
		"the user's review": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { f.enter(t, task, worker.WithUser{}) },
			want:  "At implementing, its call returned.\nIt waits on the user, who has its work to review.",
		},
		"a spike's reader": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { f.enter(t, task, worker.WithReader{Reader: "goal-lead"}) },
			want:  "At implementing, its call returned.\nIt waits on the goal lead, who has its report to read.",
		},
		"a split, in a goal": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { f.splitChosen(t, task) },
			want:  "At implementing, its call returned.\nIt waits on the goal lead to open its pieces as tasks and abandon it.",
		},
		"a split the lead handed on": {
			ended: returned,
			then: func(t *testing.T, f testCrew, task Task) {
				add(t, task, Record{Payload: &HandedOn{Question: f.splitChosen(t, task).ID, Why: "It's a matter of taste."}})
			},
			want: "At implementing, its call returned.\nIt waits on the user to open its pieces as tasks and abandon it.",
		},
		"a stopped task": {
			ended: &CallEnded{Outcome: callStopped, Why: "crew attach"},
			then: func(t *testing.T, f testCrew, task Task) {
				f.enter(t, task, worker.Stopped{Then: worker.Implementing{}})
			},
			want: "At implementing, its call was stopped: crew attach.\nIt waits on the user, who stopped it, to release it.",
		},
		"a task merged since, before crew's last move": {
			ended: returned,
			then: func(t *testing.T, f testCrew, task Task) {
				f.enter(t, task, worker.WithUser{})
				end(t, task, Merged)
			},
			want: "At implementing, its call returned.\nThe task has ended: the task was merged.",
		},
		"an ended task": {
			ended: returned,
			then:  func(t *testing.T, f testCrew, task Task) { f.enter(t, task, worker.Delivered{}) },
			want:  "At implementing, its call returned.\nThe task has ended.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Implementing{})
			if c.ended != nil {
				c.ended.Call = f.startCall(t, task, "s", time.Now()).ID
				add(t, task, Record{Payload: c.ended})
			}
			if c.then != nil {
				c.then(t, f, task)
			}
			m := newAttachView(f.Crew, task, agenttest.New())
			m.Update(tea.WindowSizeMsg{Width: 200, Height: 40})
			wantSays(t, m, strings.Split(c.want, "\n")...)
		})
	}
}

// blockedOn has the task wait on a question for the lead or the goal lead.
func (f testCrew) blockedOn(t *testing.T, task Task, who, question string) Record {
	t.Helper()
	q := add(t, task, Record{Payload: &Question{Kind: QuestionWorker, Asker: "worker", For: who, Text: question}})
	f.enter(t, task, worker.Blocked{Question: q.ID, Then: worker.Implementing{}})
	return q
}

// splitChosen has the task wait on the goal lead to open the pieces of its split.
func (f testCrew) splitChosen(t *testing.T, task Task) Record {
	t.Helper()
	q := add(t, task, Record{Payload: &Question{Kind: QuestionOpenPieces, Asker: "crew", For: "goal-lead", Text: "Open its pieces."}})
	f.enter(t, task, worker.SplitChosen{})
	return q
}

// The screen stays at the end as lines come, unless the user has scrolled up.
// A subagent's lines come at the end too, however long ago its call started.
func TestTheLiveViewStaysAtTheEndUnlessScrolledUp(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	call := f.startCall(t, task, "s", time.Now())
	m := newAttachView(f.Crew, task, agenttest.New())
	m.Update(tea.WindowSizeMsg{Width: 200, Height: 5}) // the top line, three lines and the bar
	key := func(k rune) { m.Update(tea.KeyPressMsg{Code: k, Text: string(k)}) }
	wantBody := func(when, want string) {
		t.Helper()
		screen := uncoloredLines(strings.Split(m.View().Content, "\n"))
		if got := strings.Join(screen[1:4], " "); len(screen) != 5 || got != want {
			t.Errorf("%s, the screen shows %q, want %q", when, got, want)
		}
	}
	f.does(t, call, agent.ToolCall{ID: "1", Tool: "Agent", Input: `{"prompt":"Look"}`}, agent.Said{Text: "1\n2\n3\n4"})
	m.Update(beat{})
	wantBody("as lines come", "2 3 4")
	key('k')
	f.does(t, call, agent.Said{Agent: "1", Text: "5"})
	m.Update(beat{})
	wantBody("scrolled up", "1 2 3")
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	wantBody("wheeled down", "4 … Agent: Look   5")
	m.Update(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	wantBody("wheeled up", "1 2 3")
	key('G')
	f.does(t, call, agent.Said{Agent: "1", Text: "6"})
	m.Update(beat{})
	wantBody("back at the end", "… Agent: Look   5   6")
}

// Scrolled up, the screen keeps its place in the text as it reads on, and
// however often its width changes, as it does while a window is dragged.
func TestTheLiveViewKeepsItsPlaceInTheText(t *testing.T) {
	var words []string
	for i := range 200 {
		words = append(words, fmt.Sprintf("word%d", i))
	}
	text := strings.Join(words, " ")
	for name, show := range map[string]func(testCrew, Task){
		"in what the worker said": func(f testCrew, task Task) {
			f.does(t, f.startCall(t, task, "s", time.Now()), agent.Said{Text: text})
		},
		"in the question it waits on": func(f testCrew, task Task) { f.blockedOn(t, task, "lead", text) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Implementing{})
			show(f, task)
			m := newAttachView(f.Crew, task, agenttest.New())
			m.Update(tea.WindowSizeMsg{Width: 60, Height: 12})
			m.Update(tea.KeyPressMsg{Code: 'k', Text: "k"})
			top := func() string { return ansi.Strip(m.lines[m.top]) }
			before := top()
			first, _, _ := strings.Cut(before, " ")
			for _, width := range []int{52, 47, 41, 33, 29, 45, 60} {
				m.Update(tea.WindowSizeMsg{Width: width, Height: 12})
				m.Update(beat{})
				if !strings.Contains(top()+" ", first+" ") {
					t.Errorf("at width %d, the screen starts at %q, want the line with %s", width, top(), first)
				}
			}
			if top() != before {
				t.Errorf("back at its first width, the screen starts at %q, want %q", top(), before)
			}
		})
	}
}

// Watching a task leaves everything as it was, with no driver running: no
// record, commit or file, and nothing that would keep a driver from starting.
func TestWatchingATaskChangesNothing(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	f.does(t, f.startCall(t, task, "s", time.Now()), agent.Said{Text: "Reading."})
	everything := func() string {
		var files []string
		err := filepath.WalkDir(f.Home, func(path string, _ os.DirEntry, err error) error {
			files = append(files, path)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(files, "\n") + ledgerFiles(t, task) + homeState(t, f.Crew)
	}
	before := everything()

	keys, typed := io.Pipe()
	t.Cleanup(func() { keys.Close(); typed.Close() })
	go io.WriteString(typed, "kq")
	var drawn strings.Builder
	if err := f.watchCalls(task, agenttest.New(), tea.WithInput(keys), tea.WithOutput(&drawn), tea.WithWindowSize(160, 40)); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(drawn.String(), "Reading.") {
		t.Errorf("the view drew %q, want what the call said", drawn.String())
	}
	if after := everything(); after != before {
		t.Errorf("after watching, the home holds\n%s\nwant it as it was:\n%s", after, before)
	}
}
