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

// untimed is what crew status and a held driver call a limit with no lift time.
const untimed = "held for a usage limit with no lift time"

// taskIn is another working task, at the step, in the project, with a worktree
// of its own.
func (f testCrew) taskIn(t *testing.T, project, id string, step worker.Step) Task {
	t.Helper()
	wt, branch := filepath.Join(f.work, project, id), "agent/"+id
	runIn(t, f.repo, "git", "worktree", "add", "-q", "-b", branch, wt, "main")
	return f.enter(t, reportTask(t, f.Crew, project, id, false,
		"project: "+project, "status: working", "base: main", "branch: "+branch, "worktree: "+wt), step)
}

// limited puts a call that reached the usage limit on the task's records, as a
// driver would, and gives back the record of its end.
func limited(t *testing.T, f testCrew, task Task, limit agent.UsageLimit) Record {
	t.Helper()
	call := add(t, task, Record{Payload: &Called{Step: recordsAfter(t, task, 0)[0].ID, Role: agent.Observer, Session: "s", Host: f.Host}})
	end := add(t, task, Record{Payload: &CallEnded{Call: call.ID, Outcome: callUsageLimited, Until: limit.Until}})
	if err := f.commitLedger("a usage limit"); err != nil {
		t.Fatal(err)
	}
	return end
}

// expireLimit has the time come at which the task's usage limits lift: it makes
// that time a past one in the records, since crew reads the real clock.
func expireLimit(t *testing.T, task Task, until time.Time) {
	t.Helper()
	b, err := os.ReadFile(task.RecordsPath())
	if err != nil {
		t.Fatal(err)
	}
	over := limitOver.Until.Format(time.RFC3339)
	b = bytes.ReplaceAll(b, []byte(until.Format(time.RFC3339)), []byte(over))
	if err := os.WriteFile(task.RecordsPath(), b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// resume runs crew resume on project p, and gives back what it prints.
func (f testCrew) resume(t *testing.T) (string, error) {
	t.Helper()
	said := watchTerminal(t)
	err := cmdResume(f.another(), []string{"--project", "p"})
	return said(), err
}

// resumed is resume, which mustn't fail.
func (f testCrew) resumed(t *testing.T) string {
	t.Helper()
	out, err := f.resume(t)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// statusLine is crew status's line for project p.
func (f testCrew) statusLine() string {
	return projectLine((&statusView{Crew: f.another()}).project("p"))
}

func inAnHour() time.Time { return time.Now().Add(time.Hour).Truncate(time.Second).UTC() }

// Once a call reaches a usage limit, no call starts for any task of its project
// until the limit lifts: at the time the agent gave, or, when it gave none, once
// the user runs crew resume. What already runs in another task carries on and
// makes its move, and another project's calls start. It's the same whether the
// call's own driver records the limit or one that picks the call up.
func TestAUsageLimitHoldsItsProjectsCalls(t *testing.T) {
	until := inAnHour()
	for name, limit := range map[string]struct {
		agent.UsageLimit
		lift func(*testing.T, testCrew, Task)
		says string // a held driver, in drive.log
	}{
		"which lifts at a time": {agent.UsageLimit{Until: until},
			func(t *testing.T, _ testCrew, task Task) { expireLimit(t, task, until) },
			"waits on the usage limit: p is at a usage limit, which lifts at " + until.Local().Format(logTime) + "\n"},
		"with no lift time": {agent.UsageLimit{},
			func(t *testing.T, f testCrew, _ Task) { f.resumed(t) },
			"waits on crew resume: p is " + untimed + "; 'crew resume --project p' lets its calls start\n"},
	} {
		for _, driver := range []string{"its driver alive", "its driver dead"} {
			t.Run(name+", "+driver, func(t *testing.T) {
				f := newTestCrew(t, "git")
				nothingLeftRunning(t)
				first := f.taskAt(t, worker.AddressingObserver{})
				second := f.taskIn(t, "p", "002-second", worker.Observing{})
				env, err := os.ReadFile(f.path("projects", "p", "project.env"))
				if err != nil {
					t.Fatal(err)
				}
				writeFile(t, f.Crew, string(env), "projects", "q", "project.env")
				elsewhere := f.taskIn(t, "q", "003-elsewhere", worker.Observing{})

				firstAgent := watched(t, agenttest.EndsWith(limit.UsageLimit), agenttest.EndsWith(limit.UsageLimit), agenttest.Returns(asks))
				if driver == "its driver dead" {
					f.leaveAReturnedCall(t, first, firstAgent, false)
					firstAgent.during = nil
				}
				drive := func(task Task, a agent.Agent) {
					t.Helper()
					if err := f.another().driveWith(task, a); err != nil {
						t.Error(err)
					}
				}

				// The limit comes while the second task's call runs.
				secondAgent := watched(t, agenttest.Returns(foundOne), agenttest.Returns(asks))
				secondAgent.during = func() {
					secondAgent.during = nil
					drive(first, firstAgent)
				}
				drive(second, secondAgent)
				wantMoves(t, second, "Found")
				wantCalls := func(when string, ofFirst, ofSecond int) {
					t.Helper()
					if len(firstAgent.started) != ofFirst || len(secondAgent.started) != ofSecond {
						t.Fatalf("%s, the tasks had made %d and %d calls, want %d and %d", when, len(firstAgent.started), len(secondAgent.started), ofFirst, ofSecond)
					}
				}
				wantCalls("at the limit", 1, 1)
				if ends := endsOf(t, first, worker.AddressingObserver{}); len(ends) != 1 ||
					ends[0].Outcome != callUsageLimited || !ends[0].Until.Equal(limit.Until) {
					t.Fatalf("the first task's calls ended %+v, want one usage_limited until %s", ends, limit.Until)
				}
				drive(first, firstAgent)
				drive(second, secondAgent)
				wantCalls("before it lifted", 1, 1)
				if log := f.driveLog(t); !strings.HasSuffix(log, limit.says) {
					t.Errorf("drive.log holds\n%s\nwant it to end with %q", log, limit.says)
				}
				otherAgent := watched(t, agenttest.Returns(asks))
				if drive(elsewhere, otherAgent); len(otherAgent.started) != 1 {
					t.Errorf("the other project made %d calls, want 1", len(otherAgent.started))
				}

				// Once it lifts, both tasks' calls start, and the first's reaches
				// another limit.
				limit.lift(t, f, first)
				drive(second, secondAgent)
				wantCalls("once it lifted", 1, 2)
				drive(first, firstAgent)
				wantCalls("once it lifted", 2, 2)
				drive(first, firstAgent)
				wantCalls("at the next limit", 2, 2)
				limit.lift(t, f, first)
				drive(first, firstAgent)
				wantCalls("once that lifted", 3, 2)
				wantMoves(t, first, "Asked")
			})
		}
	}
}

// A limit with a lift time and one without, in two tasks, hold the project until
// both have lifted, each in its own way.
func TestEachUsageLimitLiftsInItsOwnWay(t *testing.T) {
	until := inAnHour()
	timeUp := func(t *testing.T, _ testCrew, second Task) { expireLimit(t, second, until) }
	resume := func(says string) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, f testCrew, _ Task) {
			if got := f.resumed(t); got != says {
				t.Errorf("crew resume says %q, want %q", got, says)
			}
		}
	}
	const lifted = "lifted p's usage limit with no lift time\n"
	for name, lifts := range map[string][]func(*testing.T, testCrew, Task){
		"crew resume, then the time": {
			resume(lifted + "p is at a usage limit, which lifts at " + until.Local().Format(logTime) + "\n"), timeUp},
		"the time, then crew resume": {timeUp, resume(lifted + "p's calls may start again\n")},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			first := f.taskAt(t, worker.Observing{})
			second := f.taskIn(t, "p", "002-second", worker.Observing{})
			limited(t, f, first, agent.UsageLimit{})
			limited(t, f, second, agent.UsageLimit{Until: until})

			a := watched(t, agenttest.Returns(asks))
			for i, lift := range lifts {
				lift(t, f, second)
				if err := f.another().driveWith(first, a); err != nil {
					t.Fatal(err)
				}
				if both := i == len(lifts)-1; (len(a.started) == 1) != both {
					t.Fatalf("after lift %d of %d, the driver had made %d calls", i+1, len(lifts), len(a.started))
				}
			}
		})
	}
}

// crew status says when a usage limit holds the project's calls until crew
// resume, which lifts every such limit in it, once each. One with a lift time
// lifts by itself, so neither says a word of it.
func TestResumeLiftsEveryUsageLimitWithNoLiftTime(t *testing.T) {
	const (
		heldLine = "  " + untimed + " (crew resume --project p)"
		lifted   = "lifted p's usage limit with no lift time\np's calls may start again\n"
	)
	for name, c := range map[string]struct {
		limit  agent.UsageLimit
		paused bool
		line   string // the project's, in crew status
		says   string // crew resume
		lifts  int    // the records it adds to each task
	}{
		"no lift time": {line: "p" + heldLine, says: lifted, lifts: 1},
		"no lift time, in a paused project": {paused: true, line: "p  paused (crew resume --project p)" + heldLine, lifts: 1,
			says: lifted + "resumed p\nthe next crew tick follows up the work the pause interrupted\n"},
		"a lift time": {limit: agent.UsageLimit{Until: inAnHour()}, line: "p", says: "p isn't paused\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			tasks := []Task{f.taskAt(t, worker.Observing{}), f.taskIn(t, "p", "002-second", worker.Observing{})}
			var limits []Record
			for _, task := range tasks {
				limits = append(limits, limited(t, f, task, c.limit))
			}
			if c.paused {
				pause(t, f, "p")
				if err := f.commitLedger("a pause"); err != nil {
					t.Fatal(err)
				}
			}

			if got := f.statusLine(); got != c.line {
				t.Errorf("crew status says %q, want %q", got, c.line)
			}
			if got := f.resumed(t); got != c.says {
				t.Errorf("crew resume says %q, want %q", got, c.says)
			}
			if got := f.statusLine(); got != "p" {
				t.Errorf("after it, crew status says %q, want p alone", got)
			}
			for i, task := range tasks {
				added := recordsAfter(t, task, 3)
				if len(added) != c.lifts {
					t.Fatalf("crew resume added %d records to %s, want %d", len(added), task.ID(), c.lifts)
				}
				for _, r := range added {
					if l, ok := r.Payload.(*LimitLifted); !ok || l.Limit != limits[i].ID || r.By != "crew resume" {
						t.Errorf("crew resume added %+v to %s, want it to lift %s", r, task.ID(), limits[i].ID)
					}
				}
			}
			if changed := (gitRepo{t, f.Home}).git("status", "--porcelain", "projects"); changed != "" {
				t.Errorf("crew resume left uncommitted\n%s", changed)
			}
			if got := f.resumed(t); got != "p isn't paused\n" {
				t.Errorf("run again, crew resume says %q", got)
			}
		})
	}
}

// Only the user's own crew resume lifts a limit. The one crew upgrade makes ends
// its pause alone.
func TestUpgradesResumeLiftsNoUsageLimit(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	limited(t, f, task, agent.UsageLimit{})
	p, err := f.ledgerProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.pause([]*Project{p}, pausedByUpgrade, false); err != nil {
		t.Fatal(err)
	}
	if err := f.liftUpgradePause([]*Project{p}); err != nil {
		t.Fatal(err)
	}
	if want := "p  " + untimed + " (crew resume --project p)"; f.statusLine() != want {
		t.Errorf("after crew upgrade, crew status says %q, want %q", f.statusLine(), want)
	}
	if added := recordsAfter(t, task, 3); len(added) != 0 {
		t.Errorf("crew upgrade added %+v, want nothing", added)
	}
}

// A records file that names a usage limit and can't be read may hold one that
// stands. So no call starts for the project, and crew resume, which lifts the
// limits it can read, fails naming the file.
func TestARecordsFileCrewCantReadHoldsItsProjectsCalls(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	limited(t, f, task, agent.UsageLimit{})
	other := reportTask(t, f.Crew, "p", "002-second", false)
	if err := os.WriteFile(other.RecordsPath(), []byte("usage_limited, but no record\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const cantTell = "crew can't tell whether a usage limit holds p's calls back: 002-second.records.jsonl:1: "
	wantHeld := func() {
		t.Helper()
		a := watched(t, agenttest.Returns(asks))
		err := f.another().driveWith(task, a)
		want := "no call started for " + testTask + "'s step observing: " + cantTell
		if err == nil || !strings.HasPrefix(err.Error(), want) || len(a.started) > 0 {
			t.Errorf("the driver made %d calls and says %v, want no call and %s…", len(a.started), err, want)
		}
	}
	wantHeld()
	says, err := f.resume(t)
	if err == nil || !strings.HasPrefix(err.Error(), cantTell) {
		t.Errorf("crew resume fails with %v, want %s…", err, cantTell)
	}
	if want := "lifted p's usage limit with no lift time\n"; says != want {
		t.Errorf("crew resume says %q, want %q", says, want)
	}
	if open := openLimits(recordsAfter(t, task, 0)); len(open) != 0 {
		t.Errorf("crew resume left %+v open in the task it could read", open)
	}
	wantHeld()
}

// A records file crew can't read that names no usage limit holds nothing back.
func TestAnUnreadableRecordsFileWithNoUsageLimitHoldsNothing(t *testing.T) {
	f := newTestCrew(t, "git")
	other := reportTask(t, f.Crew, "p", "002-second", false)
	if err := os.WriteFile(other.RecordsPath(), []byte("no record\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.heldByLimit("p"); err != nil {
		t.Errorf("the project's calls are held back: %v", err)
	}
	if got := f.resumed(t); got != "p isn't paused\n" {
		t.Errorf("crew resume says %q", got)
	}
}
