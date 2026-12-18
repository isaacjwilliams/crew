package main

import (
	"cmp"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// watchedAgent is the fake agent, with a look at what the driver does with it.
// It fails the test when a call starts while another runs.
type watchedAgent struct {
	*agenttest.Fake
	t        *testing.T
	started  []agent.Spec
	starting func(agent.Spec) error // before each call starts; its error is Start's
	during   func()                 // once, while a call runs: its input is open, so it can't exit
	crash    error                  // why each call didn't exit of its own accord
	running  bool
}

type watchedCall struct {
	agent.Call
	a *watchedAgent
}

func watched(t *testing.T, outcomes ...agenttest.Outcome) *watchedAgent {
	a := &watchedAgent{Fake: agenttest.New(), t: t}
	for _, o := range outcomes {
		a.Then(o)
	}
	return a
}

func (a *watchedAgent) Start(spec agent.Spec) (agent.Call, error) {
	if a.running {
		a.t.Errorf("a call started in session %s while another ran", spec.Session)
	}
	if a.starting != nil {
		if err := a.starting(spec); err != nil {
			return nil, err
		}
	}
	a.started = append(a.started, spec)
	call, err := a.Fake.Start(spec)
	a.running = err == nil
	return watchedCall{call, a}, err
}

func (a *watchedAgent) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	if during := a.during; during != nil {
		a.during = nil
		during()
	}
	return a.Fake.Read(spec, offset)
}

func (c watchedCall) Wait() error {
	err := c.Call.Wait()
	c.a.running = false
	return cmp.Or(err, c.a.crash)
}

// taskAt is a task whose newest record says it's in step, in a committed ledger.
func (f testCrew) taskAt(t *testing.T, step worker.Step, fields ...string) Task {
	t.Helper()
	return f.enter(t, f.task(t, fields...), step)
}

// enter puts the task in step, in a committed ledger.
func (f testCrew) enter(t *testing.T, task Task, step worker.Step) Task {
	t.Helper()
	f.inProcess = true
	data, err := worker.Data(step)
	if err != nil {
		t.Fatal(err)
	}
	add(t, task, Record{Payload: &Stepped{Step: step.Name(), Move: "dispatch", Data: data}})
	if err := f.commitLedger("a task at " + step.Name()); err != nil {
		t.Fatal(err)
	}
	return task
}

// driveWith runs the driver on the task, each call with its step's testPrompt.
func (c *Crew) driveWith(task Task, a agent.Agent) error {
	return c.drive(task, a, func(step worker.Caller) string { return testPrompt(step.Name()) })
}

// testPrompt is one the fake can take, for the step of that name.
func testPrompt(step string) string { return "- Remember the word " + step + "." }

// recordsAfter are the task's records but the first n.
func recordsAfter(t *testing.T, task Task, n int) []Record {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	return records[n:]
}

// ledgerFiles are the contents of the task's ledger files.
func ledgerFiles(t *testing.T, task Task) string {
	t.Helper()
	var all strings.Builder
	for _, path := range []string{task.Path, task.RecordsPath()} {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		all.Write(b)
	}
	return all.String()
}

// recordCommits are the kinds of record each ledger commit since the one at
// from added to the task, oldest commit first.
func (f testCrew) recordCommits(t *testing.T, task Task, from string) []string {
	t.Helper()
	path, _ := filepath.Rel(f.Home, task.RecordsPath())
	out, err := git(f.Home, "log", "--reverse", "--format=tformat:commit", "-p", "-U0", from+"..", "--", path)
	if err != nil {
		t.Fatal(err)
	}
	var commits []string
	for line := range strings.Lines(out) {
		if line == "commit\n" {
			commits = append(commits, "")
		} else if added, ok := strings.CutPrefix(line, "+{"); ok {
			r, err := parseRecord([]byte("{" + added))
			if err != nil {
				t.Fatal(err)
			}
			commits[len(commits)-1] += payloadKeys[reflect.TypeOf(r.Payload)] + " "
		}
	}
	return commits
}

const (
	foundOne  = `{"result":{"findings":["cmd/crew/a.go:1: a name that lies"]}}`
	foundNone = `{"result":{"findings":[]}}`
	addressed = `{"result":{"taken":[1],"declined":[]}}`
	asks      = `{"question":"Keep the old flag?\nI'd drop it."}`
	// foundAndAsks is malformed: a return is a result or a question.
	foundAndAsks = `{"result":{"findings":[]},"question":"Which?"}`
)

// One start takes the task through three steps, to a question, and a second
// finds it waiting.
func TestDriverRunsATaskUntilItWaits(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	from, _ := git(f.Home, "rev-parse", "HEAD")
	a := watched(t, agenttest.Returns(foundOne), agenttest.Returns(addressed), agenttest.Returns(asks))

	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	records := recordsAfter(t, task, 0)
	var moves []string
	for _, r := range records {
		if s := r.Stepped(); s != nil {
			moves = append(moves, s.Move+" to "+s.Step)
		}
	}
	want := []string{"dispatch to observing", "Found to addressing-observer", "Addressed to security-reviewing", "Asked to blocked"}
	if !slices.Equal(moves, want) {
		t.Errorf("the moves are %q, want %q", moves, want)
	}
	if head, _ := git(task.Worktree(), "rev-parse", "HEAD"); records[len(records)-1].Stepped().Head != head {
		t.Errorf("the last move's head isn't the worktree's, %s", head)
	}
	commits := []string{"called ", "call_ended stepped ", "called ", "call_ended stepped ", "called ", "call_ended question stepped "}
	if got := f.recordCommits(t, task, from); !slices.Equal(got, commits) {
		t.Errorf("the ledger commits added %q, want %q", got, commits)
	}
	if left, _ := git(f.Home, "status", "--porcelain", "projects"); left != "" {
		t.Errorf("the driver left ledger changes uncommitted:\n%s", left)
	}

	before := ledgerFiles(t, task)
	if err := f.driveWith(task, a); err != nil {
		t.Errorf("a second start at the question = %v, want it to find nothing to run", err)
	}
	if len(a.started) != 3 || ledgerFiles(t, task) != before {
		t.Errorf("a second start at the question made %d more calls, or changed the ledger", len(a.started)-3)
	}
}

// A question a call returns is asked as crew ask would ask it, and the task
// waits on it. Who it's for in each case is TestAskedOnWorksOutWhoAsksAndWhoItWaitsOn's.
func TestDriverAsksACallsQuestion(t *testing.T) {
	f := newTestCrew(t, "git")
	_, task := f.goalTask(t)
	f.enter(t, task, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	records := recordsAfter(t, task, 2)
	if len(records) != 3 || records[1].Question() == nil || records[2].Stepped() == nil {
		t.Fatalf("the call left %+v, want its end, its question and a move", records)
	}
	question := records[1]
	want := Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Keep the old flag?\nI'd drop it."}
	if got := *question.Question(); got != want {
		t.Errorf("the question on record is %+v, want %+v", got, want)
	}
	if step, err := records[2].Stepped().Load(); err != nil || !reflect.DeepEqual(step, worker.Blocked{Question: question.ID, Then: worker.Observing{}}) {
		t.Errorf("the task is in %#v, %v, want it blocked on question %s", step, err, question.ID)
	}
	if item := strings.Join(question.questionItem(), "\n"); !strings.Contains(ledgerFiles(t, task), questionsHeading+"\n\n"+item+"\n") {
		t.Errorf("the task file doesn't list the question under Open questions as\n%s\n%s", item, ledgerFiles(t, task))
	}
	if !logged(task, question.askedLine()) {
		t.Errorf("the Log doesn't say %q", question.askedLine())
	}
	if len(a.started) != 1 {
		t.Errorf("the driver started %d calls, want none after the question", len(a.started))
	}
}

// Each call is on record, committed, before it starts, as its step asks.
func TestDriverRecordsACallBeforeItStarts(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{}, "model: opus", "effort: high")
	a := watched(t, agenttest.Returns(foundOne), agenttest.Returns(asks))
	var calls []Called
	a.starting = func(spec agent.Spec) error {
		path, _ := filepath.Rel(f.Home, task.RecordsPath())
		committed, err := git(f.Home, "show", "HEAD:"+path)
		if err != nil {
			t.Fatal(err)
		}
		records := recordsAfter(t, task, 0)
		r := records[len(records)-1]
		called := r.Called()
		if called == nil || called.Session != spec.Session || !strings.Contains(committed, spec.Session) {
			t.Fatalf("the call in session %s started before its record was committed:\n%s", spec.Session, committed)
		}
		at := records[len(records)-2]
		if called.Step != at.ID {
			t.Errorf("the call is on record for step %s, want %s, the task's newest", called.Step, at.ID)
		}
		want := agent.Spec{Role: called.Role, Session: called.Session, Prompt: testPrompt(at.Stepped().Step), Model: called.Model, Effort: called.Effort,
			Schema: spec.Schema, Dirs: []string{f.Home}, Output: f.path("runs", "p", testTask, r.ID+".jsonl"),
			Group: proc.Group{Name: "crew-call-" + testTask + "-" + r.ID, Dir: task.Worktree()}}
		if !reflect.DeepEqual(spec, want) {
			t.Errorf("the call started from %+v, want %+v", spec, want)
		}
		c := *called
		c.Step, c.Session = "", ""
		calls = append(calls, c)
		return nil
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	want := []Called{
		{Role: agent.Observer, Fresh: true, Model: agent.Light, Effort: "high", Fingerprint: string(agent.Observer), Host: "here"},
		{Role: agent.Implementer, Fresh: true, Worker: true, Model: "opus", Effort: "high", Fingerprint: string(agent.Implementer), Host: "here"},
	}
	if !slices.Equal(calls, want) {
		t.Errorf("the calls on record are %+v, want %+v", calls, want)
	}
}

// A move is made from the last of a call's returns, and the next call waits for
// that call to exit, which watchedAgent checks.
func TestDriverMovesFromACallsLastReturn(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	done := make(chan struct{})
	close(done)
	a := watched(t, agenttest.ReturnsThenAgain(foundOne, foundNone, done), agenttest.Returns(asks))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	events, _, _ := a.Read(a.started[0], 0)
	last := events[len(events)-1].(agent.TurnEnded).Return
	records := recordsAfter(t, task, 2)
	ended, stepped := records[0].CallEnded(), records[1].Stepped()
	if ended.Turns != 2 || !reflect.DeepEqual(ended.Usage, last.Usage) || string(ended.Result) != foundNone || !ended.Exited || stepped.Move != "Nothing" {
		t.Errorf("the call ended %+v and the task moved by %s, want its second return, %+v, and Nothing", ended, stepped.Move, last)
	}
}

// Which returns are malformed is ParseReturn's to say, and its tests'.
func TestDriverRefusesAReturn(t *testing.T) {
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		why     string
	}{
		"a return that isn't one of a result and a question": {
			agenttest.Returns(foundAndAsks), "it holds both a result and a question"},
		"no result, for the agent's reason": {
			agenttest.GivesUp("there's no diff to read"), "the turn ended without a result that meets the schema: there's no diff to read"},
		"no result, for no reason": {
			agenttest.GivesUp(""), "the turn ended without a result that meets the schema"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			from, _ := git(f.Home, "rev-parse", "HEAD")
			a := watched(t, c.outcome)
			err := f.driveWith(task, a)
			if want := testTask + " stays at observing, since crew refused its call's return: " + c.why; err == nil || err.Error() != want {
				t.Errorf("the driver says %v, want %s", err, want)
			}
			if got, want := f.recordCommits(t, task, from), []string{"called ", "call_ended "}; !slices.Equal(got, want) {
				t.Fatalf("the ledger commits added %q, want %q", got, want)
			}
			records := recordsAfter(t, task, 1)
			got := *records[1].CallEnded()
			got.Turns, got.Usage = 0, agent.Usage{}
			if want := (CallEnded{Call: records[0].ID, Outcome: callRefused, Why: c.why, Exited: true}); !reflect.DeepEqual(got, want) {
				t.Errorf("the call ended %+v, want %+v", got, want)
			}
			if len(a.started) != 1 {
				t.Errorf("the driver started %d calls, want 1", len(a.started))
			}
		})
	}
}

// A call with no return to read makes no move and has no end on record, so a
// driver started again starts no call beside what it may have left running.
func TestDriverStopsAtACallThatGivesNoReturn(t *testing.T) {
	killed := errors.New("signal: killed")
	const crashed = "it didn't exit of its own accord: signal: killed"
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		start   error // why it couldn't start
		crash   error
		why     string
		silent  bool // it left no output
	}{
		"it can't start":                {start: errors.New("claude isn't installed"), why: "it didn't start: claude isn't installed", silent: true},
		"the agent's error":             {outcome: agenttest.EndsWith(agent.Failed{Why: "529 Overloaded"}), why: "its last turn ended in an error: 529 Overloaded"},
		"a usage limit":                 {outcome: agenttest.EndsWith(agent.UsageLimit{}), why: "its last turn ended in an error: usage limit reached"},
		"a usage limit and a crash":     {outcome: agenttest.EndsWith(agent.UsageLimit{}), crash: killed, why: "its last turn ended in an error: usage limit reached\n" + crashed},
		"an exit before its turn ended": {outcome: agenttest.Exits(), why: "it exited before a turn ended\nit didn't exit of its own accord: the agent exited in the middle of its turn", silent: true},
		"a crash after a result":        {outcome: agenttest.Returns(foundNone), crash: killed, why: crashed},
		"a crash after a question":      {outcome: agenttest.Returns(asks), crash: killed, why: crashed},
		"a crash after a bad return":    {outcome: agenttest.Returns(foundAndAsks), crash: killed, why: crashed},
		"a crash after no result":       {outcome: agenttest.GivesUp("waiting for the tests"), crash: killed, why: crashed},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, c.outcome)
			a.crash = c.crash
			a.starting = func(agent.Spec) error { return c.start }
			err := f.driveWith(task, a)

			records := recordsAfter(t, task, 1)
			if len(records) != 1 || records[0].Called() == nil {
				t.Fatalf("the call left %+v, want only its start", records)
			}
			id := records[0].ID
			want := testTask + " stays at observing, with no end on record for its call " + id + ": " + c.why
			if !c.silent {
				want += " (its output is in " + f.path("runs", "p", testTask, id+".jsonl") + ")"
			}
			if err == nil || err.Error() != want {
				t.Errorf("the driver says %v, want %s", err, want)
			}

			again := watched(t)
			again.starting = func(agent.Spec) error { t.Error("started again, the driver starts a call"); return nil }
			err = f.driveWith(task, again)
			if want := testTask + "'s call " + id + " has no end on record, and crew can't pick one up yet"; err == nil || err.Error() != want {
				t.Errorf("started again, the driver says %v, want %s", err, want)
			}
		})
	}
}

// driverWrites are the driver's writes to the ledger: the outcome of the call
// that leads to each, whether the write comes while that call runs, and what
// the driver says when it can't make it, up to why.
var driverWrites = map[string]struct {
	outcome       agenttest.Outcome
	duringTheCall bool
	says          string
}{
	"a call":                    {agenttest.Returns(foundOne), false, "no call started for " + testTask + "'s step observing, since crew couldn't record it: "},
	"a call's end with no move": {agenttest.Returns(foundAndAsks), true, "since crew refused its call's return: it holds both a result and a question (and crew couldn't record that: "},
	"a move":                    {agenttest.Returns(foundOne), true, "but crew couldn't record the move from observing: "},
	"a question's move":         {agenttest.Returns(asks), true, "but crew couldn't record the move from observing: "}, // it writes the task file too
}

// driverWriteFailures make the driver's next write fail, at a write or at the
// commit, and give back why, in the failed write's words or git's.
var driverWriteFailures = map[string]func(*testing.T, testCrew, Task) (why string){
	"a write": func(t *testing.T, _ testCrew, task Task) string {
		failWrite(t, task.RecordsPath(), 1)
		return "the write didn't land"
	},
	"the commit": func(t *testing.T, f testCrew, _ Task) string {
		uncommittable["git refuses the commit"].breaks(t, f)
		return uncommittable["git refuses the commit"].why
	},
}

// failWrite has the nth ledger write to path fail, with "the write didn't land".
func failWrite(t *testing.T, path string, n int) {
	t.Cleanup(func() { rename = os.Rename })
	writes := 0
	rename = func(old, new string) error {
		if new == path {
			if writes++; writes == n {
				return errors.New("the write didn't land")
			}
		}
		return os.Rename(old, new)
	}
}

// driveFailingWrite drives the task with the driver's write made to fail at
// failure. It gives back the task's ledger files as they were just before the
// write, what the driver says, why the write failed, and how many calls it
// started.
func (f testCrew) driveFailingWrite(t *testing.T, task Task, write, failure string) (before string, says error, why string, started int) {
	t.Helper()
	w := driverWrites[write]
	a := watched(t, w.outcome)
	breakIt := func() {
		before = ledgerFiles(t, task)
		why = driverWriteFailures[failure](t, f, task)
	}
	if w.duringTheCall {
		a.during = breakIt
	} else {
		breakIt()
	}
	says = f.driveWith(task, a)
	return before, says, why, len(a.started)
}

// The driver goes no further than a write it can't make: the call it was to
// start, or the move it was to make.
func TestDriverStopsAtAWriteItCantMake(t *testing.T) {
	for write, w := range driverWrites {
		t.Run(write, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			_, err, why, started := f.driveFailingWrite(t, task, write, "the commit")
			if err == nil || !strings.Contains(err.Error(), w.says) || !strings.Contains(err.Error(), why) {
				t.Errorf("the driver says %v, want it to say %s and %s", err, w.says, why)
			}
			if started > 0 != w.duringTheCall {
				t.Errorf("the driver started %d calls, want them started: %v", started, w.duringTheCall)
			}
		})
	}
}

// The driver puts back what it wrote of a write it can't make, so nothing of it
// is left to land with another command's commit. A question's move writes both
// the task's files: the task file, then the records.
func TestDriverPutsBackAWriteItCantMake(t *testing.T) {
	for failure := range driverWriteFailures {
		t.Run("at "+failure, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			before, _, _, _ := f.driveFailingWrite(t, task, "a question's move", failure)
			if now := ledgerFiles(t, task); now != before {
				t.Errorf("the task's files are\n%s\nwant them as they were\n%s", now, before)
			}
		})
	}
}

// After a call's record that couldn't be committed, a driver started again
// starts the call.
func TestDriverStartedAgainStartsTheCallItCouldntRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	f.driveFailingWrite(t, task, "a call", "the commit")
	os.Remove(f.path(".git", "hooks", "pre-commit"))

	again := watched(t, agenttest.Returns(asks))
	if err := f.driveWith(task, again); err != nil || len(again.started) != 1 {
		t.Errorf("started again, the driver says %v after %d calls, want the call started once", err, len(again.started))
	}
}

// When the driver can't put a file back either, it says so too.
func TestDriverSaysWhenItCantPutAFileBack(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundOne))
	a.during = func() {
		uncommittable["git refuses the commit"].breaks(t, f)
		failWrite(t, task.RecordsPath(), 2) // the move's own write is the first
	}
	err := f.driveWith(task, a)
	want := testTask + " goes no further: its call " + recordsAfter(t, task, 1)[0].ID +
		" returned, but crew couldn't record the move from observing: " + uncommittable["git refuses the commit"].why +
		"\ncrew couldn't put " + task.RecordsPath() + " back as it was: the write didn't land"
	if err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
}

// Someone may edit the task file without the ledger lock, after the driver
// wrote to it. When the commit fails, the driver keeps their edit, and says it
// left the file as it is.
func TestDriverKeepsAnEditMadeAfterItWrote(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks)) // a question's move writes the task file too
	var records []byte
	a.during = func() {
		records, _ = os.ReadFile(task.RecordsPath())
		gitHook(t, f.Home, "pre-commit", "echo '- a note meanwhile' >>'"+task.Path+"'; echo 'no commits today' >&2; exit 1")
	}
	err := f.driveWith(task, a)
	if want := "\ncrew left " + task.Path + " as it is: someone changed it after crew wrote it"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("the driver says %v, want it to end %s", err, want)
	}
	if now, _ := os.ReadFile(task.Path); !strings.HasSuffix(string(now), "\n- a note meanwhile\n") {
		t.Error("the note made while the driver committed is gone")
	}
	if now, _ := os.ReadFile(task.RecordsPath()); string(now) != string(records) {
		t.Errorf("the records are\n%s\nwant them put back as\n%s", now, records)
	}
}

// A move that writes only the records leaves the task file to whoever edits
// it, when the move fails.
func TestDriverLeavesAFileItDidntWrite(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundOne))
	a.during = func() {
		failWrite(t, task.RecordsPath(), 1)
		afterWrite(t, task.RecordsPath(), func() { addNote(t, task) })
	}
	if err := f.driveWith(task, a); err == nil || !strings.HasSuffix(err.Error(), "the write didn't land") {
		t.Errorf("the driver says %v, want it to say the write didn't land, and no more", err)
	}
	if now, _ := os.ReadFile(task.Path); !strings.HasSuffix(string(now), " — a note meanwhile\n") {
		t.Error("the note made while the driver wrote is gone")
	}
}

// Someone may edit the task file the moment after the driver wrote to it. When
// the move fails, the driver keeps their edit, and says it left the file as it
// is.
func TestDriverKeepsAnEditMadeJustAfterItWrote(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks)) // a question's move writes the task file, then the records
	a.during = func() {
		failWrite(t, task.RecordsPath(), 1)
		afterWrite(t, task.Path, func() { addNote(t, task) })
	}
	err := f.driveWith(task, a)
	if want := "\ncrew left " + task.Path + " as it is: someone changed it after crew wrote it"; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("the driver says %v, want it to end %s", err, want)
	}
	if now, _ := os.ReadFile(task.Path); !strings.HasSuffix(string(now), " — a note meanwhile\n") {
		t.Error("the note made just after the driver wrote is gone")
	}
}

// afterWrite runs then once, just after the next ledger write to path, whether
// or not that write landed.
func afterWrite(t *testing.T, path string, then func()) {
	t.Cleanup(func() { rename = os.Rename })
	inner := rename
	rename = func(old, new string) error {
		err := inner(old, new)
		if new == path {
			rename = inner
			then()
		}
		return err
	}
}

// addNote logs a note in the task file, as someone without the ledger lock would.
func addNote(t *testing.T, task Task) {
	if err := task.Log("a note meanwhile"); err != nil {
		t.Fatal(err)
	}
}

// git may fail after it has committed, when a post-commit hook runs too long.
// The driver takes the write as made, and carries on.
func TestDriverCarriesOnWhenGitFailsAfterItCommits(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks)) // a question's move, after which the task waits
	a.during = func() { gitHook(t, f.Home, "post-commit", "kill -9 $PPID") }
	if err := f.driveWith(task, a); err != nil {
		t.Errorf("the driver says %v, want it to make the move", err)
	}
	if want := `git failed after it committed "drive ` + testTask + `: from observing": git commit: signal: killed`; len(f.warnings) != 1 || !strings.HasPrefix(f.warnings[0], want) {
		t.Errorf("the driver warned %q, want %s", f.warnings, want)
	}
	if left, err := git(f.Home, "status", "--porcelain", "--", "projects"); left != "" || err != nil {
		t.Errorf("the home holds %q, %v, want the files as git committed them", left, err)
	}
}

// A commit git refused isn't taken as made, even when git doesn't track the
// task's records, so its work tree and HEAD agree that there are none.
func TestDriverPutsBackRecordsGitDoesntTrack(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	var before string
	a.during = func() {
		for _, args := range [][]string{{"rm", "-q", "--cached", "--", task.RecordsPath()}, {"commit", "-qm", "untrack the records"}} {
			if out, err := gitCombined(f.Home, args...); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		}
		before = ledgerFiles(t, task)
		uncommittable["git refuses the commit"].breaks(t, f)
	}
	if err := f.driveWith(task, a); err == nil {
		t.Error("the driver made the move git refused to commit")
	}
	if now := ledgerFiles(t, task); now != before {
		t.Errorf("the task's files are\n%s\nwant them as they were\n%s", now, before)
	}
}

func TestOneDriverRunsATask(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	a.during = func() {
		before := ledgerFiles(t, task)
		second := watched(t)
		err := f.another().driveWith(task, second)
		if want := "another driver is running " + testTask + " already"; err == nil || err.Error() != want {
			t.Errorf("the second driver says %v, want %s", err, want)
		}
		if len(second.started) != 0 || ledgerFiles(t, task) != before {
			t.Error("the second driver started a call, or changed the ledger")
		}
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
}

func TestLedgerIsFreeWhileACallRuns(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	var landed func()
	a.during = func() { landed = f.logMeanwhile(t, task) }
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	landed()
}

// A security review moves the task by whether it found anything.
func TestReadingOfASecurityReview(t *testing.T) {
	for result, want := range map[string]stepMove{
		foundOne:  {"Found", worker.AddressingSecurity{}},
		foundNone: {"Nothing", worker.GatheringEvidence{}},
	} {
		if got, err := readingOf(worker.SecurityReviewing{})([]byte(result)); err != nil || got.next != want {
			t.Errorf("%s makes the move %+v, %v, want %+v", result, got.next, err, want)
		}
	}
}

func TestDriverRefusesAStepItCantRun(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Implementing{})
	a := watched(t)
	err := f.driveWith(task, a)
	if want := "crew can't run " + testTask + "'s step implementing yet"; err == nil || err.Error() != want || len(a.started) != 0 {
		t.Errorf("the driver says %v after %d calls, want %s and no call", err, len(a.started), want)
	}
}

// Crew's wiring gives the driver its agent: neither it nor a record knows
// which one.
func TestDriverAndRecordsImportNoAgentImplementation(t *testing.T) {
	var files []string
	for _, glob := range []string{"driver*.go", "record*.go"} {
		matches, err := filepath.Glob(glob)
		if err != nil || len(matches) == 0 {
			t.Fatalf("no files match %s: %v", glob, err)
		}
		files = append(files, matches...)
	}
	for _, name := range files {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, i := range file.Imports {
			if strings.HasSuffix(i.Path.Value, `/agent/claude"`) {
				t.Errorf("%s imports %s", name, i.Path.Value)
			}
		}
	}
}
