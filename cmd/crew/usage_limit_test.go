package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// secondTask is another task of the first one's project, at the step, with a
// worktree of its own.
func (f testCrew) secondTask(t *testing.T, step worker.Step) Task {
	t.Helper()
	wt := filepath.Join(f.work, "p", "002-second")
	runIn(t, f.repo, "git", "worktree", "add", "-q", "-b", "agent/second", wt, "main")
	return f.enter(t, reportTask(t, f.Crew, "p", "002-second", false,
		"project: p", "status: working", "base: main", "branch: agent/second", "worktree: "+wt), step)
}

// Once a call reaches a usage limit, no call starts for any task of the
// project until it lifts: at the time the agent gave, or when the user says so
// if it gave none. What already runs in another task carries on, and makes its
// move. It's the same whether the call's own driver recorded the limit or one
// that picked the call up.
func TestAUsageLimitHoldsItsProjectsCalls(t *testing.T) {
	until := time.Now().Add(time.Hour).Truncate(time.Second).UTC()
	for name, limit := range map[string]struct {
		agent.UsageLimit
		lift func(*testing.T, testCrew, Task)
	}{
		"which lifts at a time": {agent.UsageLimit{Until: until}, func(t *testing.T, f testCrew, task Task) {
			// The hour goes by.
			b, err := os.ReadFile(task.RecordsPath())
			if err != nil {
				t.Fatal(err)
			}
			passed := bytes.ReplaceAll(b, []byte(until.Format(time.RFC3339)), []byte("2026-01-01T00:00:00Z"))
			if err := os.WriteFile(task.RecordsPath(), passed, 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		"with no lift time": {agent.UsageLimit{}, func(t *testing.T, f testCrew, _ Task) { f.resumed(t) }},
	} {
		for _, driver := range []string{"its driver alive", "its driver dead"} {
			t.Run(name+", "+driver, func(t *testing.T) {
				f := newTestCrew(t, "git")
				nothingLeftRunning(t)
				first := f.taskAt(t, worker.AddressingObserver{})
				second := f.secondTask(t, worker.Observing{})
				limited := watched(t, agenttest.EndsWith(limit.UsageLimit), agenttest.EndsWith(limit.UsageLimit), agenttest.Returns(asks))
				if driver == "its driver dead" {
					f.driveUntilDead(t, first, limited, func() { <-limited.exited })
				}
				drive := func(task Task, a agent.Agent) {
					t.Helper()
					if err := f.another().driveWith(task, a); err != nil {
						t.Error(err)
					}
				}

				// The limit comes while the second task's call runs.
				running := watched(t, agenttest.Returns(foundOne), agenttest.Returns(asks))
				running.during = func() { drive(first, limited) }
				drive(second, running)
				wantMoves(t, second, "Found")
				wantCalls := func(when string, first, second int) {
					t.Helper()
					if len(limited.started) != first || len(running.started) != second {
						t.Fatalf("%s, the tasks had made %d and %d calls, want %d and %d", when, len(limited.started), len(running.started), first, second)
					}
				}
				wantCalls("at the limit", 1, 1)
				drive(first, limited)
				drive(second, running)
				wantCalls("before it lifted", 1, 1)

				limit.lift(t, f, first)
				drive(second, running)
				wantCalls("once it lifted", 1, 2)
				drive(first, limited)
				wantCalls("once it lifted", 2, 2)
				drive(first, limited)
				wantCalls("at the next limit", 2, 2)
				limit.lift(t, f, first)
				drive(first, limited)
				wantCalls("once that lifted", 3, 2)
				wantMoves(t, first, "Asked")
			})
		}
	}
}

// resumed runs crew resume on the project, and gives back what it says.
func (f testCrew) resumed(t *testing.T) string {
	t.Helper()
	said := watchTerminal(t)
	err := cmdResume(f.Crew, []string{"--project", "p"})
	out := said()
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A driver that can't read a task's records can't tell whether a limit there
// holds the project's calls, so it starts none.
func TestDriverStartsNoCallWhenItCantReadTheProjectsLimits(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	other := reportTask(t, f.Crew, "p", "002-second", false)
	if err := os.WriteFile(other.RecordsPath(), []byte("usage_limited, but no record\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a := watched(t, agenttest.Returns(asks))
	err := f.driveWith(task, a)
	want := "no call started for " + testTask + "'s step observing: crew can't tell whether a usage limit holds p's calls back: 002-second.records.jsonl:1: "
	if err == nil || !strings.HasPrefix(err.Error(), want) || len(a.started) > 0 {
		t.Errorf("the driver made %d calls and says %v, want no call and %s…", len(a.started), err, want)
	}
}

// crew status says when a usage limit holds the project's calls until the user
// lifts it, and crew resume lifts it, once. One with a time lifts by itself, so
// neither says a word of it.
func TestResumeLiftsAUsageLimitWithNoTime(t *testing.T) {
	const held = "  held for a usage limit with no lift time (crew resume --project p)"
	for name, c := range map[string]struct {
		until  time.Time
		paused bool
		line   string // the project's, in crew status
		says   string // crew resume
		lifts  int    // the records it adds
	}{
		"no lift time": {line: "p" + held, says: "p's calls may start again after its usage limit\n", lifts: 2},
		"no lift time, in a paused project": {paused: true, line: "p  paused (crew resume --project p)" + held, lifts: 2,
			says: "p's calls may start again after its usage limit\nresumed p\nthe next crew tick follows up the work the pause interrupted\n"},
		"a lift time": {until: time.Now().Add(time.Hour), line: "p", says: "p isn't paused\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			for range 2 {
				call := add(t, task, Record{Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: agent.Observer, Session: "s", Host: f.Host}})
				add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callUsageLimited, Until: c.until}})
			}
			if c.paused {
				pause(t, f, task)
			}
			if err := f.commitLedger("two limits"); err != nil {
				t.Fatal(err)
			}
			line := func() string {
				v := &statusView{Crew: f.Crew}
				return projectLine(v.project("p"))
			}
			if got := line(); got != c.line {
				t.Errorf("crew status says %q, want %q", got, c.line)
			}
			if says := f.resumed(t); says != c.says {
				t.Errorf("crew resume says %q, want %q", says, c.says)
			}
			if got := line(); got != "p" {
				t.Errorf("after it, crew status says %q, want p alone", got)
			}
			if n := len(recordsAfter(t, task, 5)); n != c.lifts {
				t.Errorf("crew resume added %d records, want %d", n, c.lifts)
			}
			if changed := (gitRepo{t, f.Home}).git("status", "--porcelain", "projects"); changed != "" {
				t.Errorf("crew resume left uncommitted\n%s", changed)
			}
			if says := f.resumed(t); says != "p isn't paused\n" {
				t.Errorf("run again, crew resume says %q", says)
			}
		})
	}
}
