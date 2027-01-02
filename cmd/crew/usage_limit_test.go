package main

import (
	"bytes"
	"errors"
	"io/fs"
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

// cantTell is how crew begins when 002-second's records file can't be read, and
// names a usage limit.
const cantTell = "crew can't tell whether a usage limit holds p's calls back: 002-second.records.jsonl:1: "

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

// resume runs crew resume on the scope, and gives back what it prints.
func (f testCrew) resume(t *testing.T, scope ...string) (string, error) {
	t.Helper()
	said := watchTerminal(t)
	err := cmdResume(f.another(), scope)
	return said(), err
}

// resumed is crew resume on project p, which mustn't fail.
func (f testCrew) resumed(t *testing.T) string {
	t.Helper()
	out, err := f.resume(t, "--project", "p")
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// garble leaves the task's records file holding only a line that isn't a record.
func garble(t *testing.T, task Task, line string) {
	t.Helper()
	if err := os.WriteFile(task.RecordsPath(), []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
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
		died bool // the call's own driver
		lift func(*testing.T, testCrew, Task)
		says string // a held driver, in drive.log
	}{
		"which lifts at a time": {agent.UsageLimit{Until: until}, false,
			func(t *testing.T, _ testCrew, task Task) { expireLimit(t, task, until) },
			"waits on the usage limit: p is at a usage limit, which lifts at " + until.Local().Format(logTime) + "\n"},
		"with no lift time, its driver dead": {agent.UsageLimit{}, true,
			func(t *testing.T, f testCrew, _ Task) { f.resumed(t) },
			"waits on crew resume: p is " + untimed + "; 'crew resume --project p' lets its calls start\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			first := f.taskAt(t, worker.AddressingObserver{})
			second := f.taskIn(t, "p", "002-second", worker.Observing{})
			writeFile(t, f.Crew, contents(t, Doc{Path: f.path("projects", "p", "project.env")}), "projects", "q", "project.env")
			writeFile(t, f.Crew, contents(t, Doc{Path: f.path("projects", "p", "local.env")}), "projects", "q", "local.env")
			elsewhere := f.taskIn(t, "q", "003-elsewhere", worker.Observing{})

			firstAgent := watched(t, agenttest.EndsWith(limit.UsageLimit), agenttest.EndsWith(limit.UsageLimit), agenttest.Returns(asks))
			if limit.died {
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

// A project's calls are held until every usage limit in it has lifted: one with
// a lift time once that time has passed, and one without once it's lifted.
func TestAProjectIsHeldUntilItsLastUsageLimitLifts(t *testing.T) {
	t.Parallel()
	type met struct {
		agent.UsageLimit
		lifted bool
	}
	soon := inAnHour()
	later := soon.Add(time.Hour)
	atALimit := func(until time.Time) error {
		return wait{"the usage limit", "p is at a usage limit, which lifts at " + until.Local().Format(logTime)}
	}
	untilResume := wait{"crew resume", "p is " + untimed + "; 'crew resume --project p' lets its calls start"}
	for name, c := range map[string]struct {
		first, second met
		want          error
	}{
		"the later time in the second task": {met{UsageLimit: agent.UsageLimit{Until: soon}}, met{UsageLimit: agent.UsageLimit{Until: later}}, atALimit(later)},
		"the later time in the first task":  {met{UsageLimit: agent.UsageLimit{Until: later}}, met{UsageLimit: agent.UsageLimit{Until: soon}}, atALimit(later)},
		"one time passed":                   {met{UsageLimit: limitOver}, met{UsageLimit: agent.UsageLimit{Until: soon}}, atALimit(soon)},
		"both times passed":                 {met{UsageLimit: limitOver}, met{UsageLimit: limitOver}, nil},
		"no lift time, and a time to come":  {met{}, met{UsageLimit: agent.UsageLimit{Until: soon}}, untilResume},
		"no lift time, and a time passed":   {met{}, met{UsageLimit: limitOver}, untilResume},
		"one of two lifted":                 {met{lifted: true}, met{}, untilResume},
		"both lifted":                       {met{lifted: true}, met{lifted: true}, nil},
		"one lifted, and a time to come":    {met{lifted: true}, met{UsageLimit: agent.UsageLimit{Until: soon}}, atALimit(soon)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			for id, limit := range map[string]met{"001-first": c.first, "002-second": c.second} {
				task := f.enter(t, reportTask(t, f.Crew, "p", id, false), worker.Observing{})
				if end := limited(t, f, task, limit.UsageLimit); limit.lifted {
					add(t, task, Record{Payload: &LimitLifted{Limit: end.ID}})
				}
			}
			if got := f.heldByLimit("p"); got != c.want {
				t.Errorf("the project is held by %v, want %v", got, c.want)
			}
		})
	}
}

// A records file crew can't parse holds its project's calls back only when it
// names a usage limit, since that limit may still stand.
func TestAGarbledRecordsFileHoldsItsProjectOnlyWhenItNamesAUsageLimit(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", "002-second", false)
	garble(t, task, "no record")
	if err := f.heldByLimit("p"); err != nil {
		t.Errorf("the project is held by %v, though the file names no usage limit", err)
	}
	garble(t, task, "usage_limited, but no record")
	if err := f.heldByLimit("p"); err == nil || !strings.HasPrefix(err.Error(), cantTell) {
		t.Errorf("the project is held by %v, want %s…", err, cantTell)
	}
}

// A records file crew can't open may name a usage limit, so it holds its project's
// calls back.
func TestARecordsFileCrewCantOpenHoldsItsProject(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", "002-second", false)
	garble(t, task, "no record")
	makeUnreadable(t, task.RecordsPath())
	if err := f.heldByLimit("p"); !errors.Is(err, fs.ErrPermission) {
		t.Errorf("the project is held by %v, want %v", err, fs.ErrPermission)
	}
}

// A driver that can't tell whether a usage limit holds the project starts no
// call, and fails saying why: unlike a limit, that needs someone to look.
func TestDriverFailsWhenItCantTellOfAUsageLimit(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	garble(t, reportTask(t, f.Crew, "p", "002-second", false), "usage_limited, but no record")
	a := watched(t, agenttest.Returns(asks))
	err := f.driveWith(task, a)
	if err == nil || !strings.HasPrefix(err.Error(), cantTell) || len(a.started) > 0 {
		t.Errorf("the driver made %d calls and says %v, want no call and %s…", len(a.started), err, cantTell)
	}
}

// crew status says on the project's line when a usage limit holds it until crew
// resume, or when crew can't tell. A limit with a lift time lifts by itself, so
// status doesn't mention it.
func TestStatusSaysWhenAUsageLimitHoldsAProject(t *testing.T) {
	const held = "  " + untimed + " (crew resume --project p)"
	for name, c := range map[string]struct {
		limit  agent.UsageLimit
		paused bool
		want   string
	}{
		"no lift time":                      {want: "p" + held},
		"no lift time, in a paused project": {paused: true, want: "p  paused (crew resume --project p)" + held},
		"a lift time":                       {limit: agent.UsageLimit{Until: inAnHour()}, want: "p"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			limited(t, f, f.taskAt(t, worker.Observing{}), c.limit)
			if c.paused {
				pause(t, f, "p")
			}
			if got := f.statusLine(); got != c.want {
				t.Errorf("crew status says %q, want %q", got, c.want)
			}
		})
	}
	t.Run("the records of a merged task that crew can't read", func(t *testing.T) {
		f := newTestCrew(t, "git")
		garble(t, reportTask(t, f.Crew, "p", "002-second", false, "status: merged"), "usage_limited, but no record")
		if got := f.statusLine(); !strings.HasPrefix(got, "p  "+cantTell) {
			t.Errorf("crew status says %q, want p  %s…", got, cantTell)
		}
	})
}

// crew resume lifts every usage limit in the project that has no lift time, with
// a record beside each, and says calls may start again only when no other limit
// holds them.
func TestResumeLiftsEveryUsageLimitWithNoLiftTime(t *testing.T) {
	const lifted = "lifted p's usage limit with no lift time\n"
	timed := agent.UsageLimit{Until: inAnHour()}
	for name, c := range map[string]struct {
		limits [2]agent.UsageLimit // each task's
		paused bool
		says   string
	}{
		"in two tasks": {says: lifted + "p's calls may start again\n"},
		"in a paused project": {paused: true,
			says: lifted + "p's calls may start again\nresumed p\nthe next crew tick follows up the work the pause interrupted\n"},
		"beside one with a lift time": {limits: [2]agent.UsageLimit{{}, timed},
			says: lifted + "p is at a usage limit, which lifts at " + timed.Until.Local().Format(logTime) + "\n"},
		"but none with a lift time": {limits: [2]agent.UsageLimit{timed, timed}, says: "p isn't paused\n"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			tasks := []Task{f.taskAt(t, worker.Observing{}), f.taskIn(t, "p", "002-second", worker.Observing{})}
			var limits []Record
			for i, task := range tasks {
				limits = append(limits, limited(t, f, task, c.limits[i]))
			}
			if c.paused {
				pause(t, f, "p")
				if err := f.commitLedger("a pause"); err != nil {
					t.Fatal(err)
				}
			}

			if got := f.resumed(t); got != c.says {
				t.Errorf("crew resume says %q, want %q", got, c.says)
			}
			for i, task := range tasks {
				added := recordsAfter(t, task, 3)
				if !c.limits[i].Until.IsZero() {
					if len(added) != 0 {
						t.Errorf("crew resume added %+v to %s, whose limit lifts by itself", added, task.ID())
					}
					continue
				}
				if len(added) != 1 {
					t.Fatalf("crew resume added %d records to %s, want 1", len(added), task.ID())
				}
				if l, ok := added[0].Payload.(*LimitLifted); !ok || l.Limit != limits[i].ID || added[0].By != "crew resume" {
					t.Errorf("crew resume added %+v to %s, want it to lift %s", added[0], task.ID(), limits[i].ID)
				}
			}
			if changed := (gitRepo{t, f.Home}).git("status", "--porcelain", "projects"); changed != "" {
				t.Errorf("crew resume left uncommitted\n%s", changed)
			}
		})
	}
}

// When crew resume can't read a records file that names a usage limit, it fails
// naming the file, and says nothing of calls starting. It still lifts the limits
// it can read, and resumes the other projects.
func TestResumeCarriesOnPastARecordsFileItCantRead(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	limited(t, f, task, agent.UsageLimit{})
	garble(t, reportTask(t, f.Crew, "p", "002-second", false), "usage_limited, but no record")
	writeFile(t, f.Crew, "", "projects", "q", "project.env")
	pause(t, f, "q")

	says, err := f.resume(t, "--all")
	if err == nil || !strings.HasPrefix(err.Error(), cantTell) {
		t.Errorf("crew resume fails with %v, want %s…", err, cantTell)
	}
	if want := "lifted p's usage limit with no lift time\nresumed q\nthe next crew tick follows up the work the pause interrupted\n"; says != want {
		t.Errorf("crew resume says %q, want %q", says, want)
	}
	if open := openLimits(recordsAfter(t, task, 0)); len(open) != 0 {
		t.Errorf("crew resume left %+v open in the task it could read", open)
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
