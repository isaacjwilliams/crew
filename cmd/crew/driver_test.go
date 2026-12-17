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
	"testing/synctest"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// watchedAgent is the fake agent, with a look at what the driver does with it.
// It fails the test when a call starts while another runs, or a call's input
// closes while its background work does.
type watchedAgent struct {
	*agenttest.Fake
	t          *testing.T
	started    []agent.Spec
	starting   func(agent.Spec) error // before each call starts; its error is Start's
	during     func()                 // once, while a call runs: its input is open, so it can't exit
	saw        func(agent.Event)      // each event the driver reads
	crash      error                  // why each call didn't exit of its own accord
	running    bool
	background bool // the last the driver read: background work runs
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
	events, next, err := a.Fake.Read(spec, offset)
	for _, e := range events {
		if b, ok := e.(agent.Background); ok {
			a.background = len(b.Running) > 0
		}
		if a.saw != nil {
			a.saw(e)
		}
	}
	return events, next, err
}

func (c watchedCall) CloseInput() error {
	if c.a.background {
		c.a.t.Error("the call's input closed while its background work ran")
	}
	return c.Call.CloseInput()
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
	r := newRecord("test", nil)
	r.Payload = &Stepped{Step: step.Name(), Move: "dispatch", Data: data}
	if err := task.AddRecords(r); err != nil {
		t.Fatal(err)
	}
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

// refuseCommits has git refuse every ledger commit until allow is called. why
// is what a caller that can't go on without the commit is told.
func (f testCrew) refuseCommits(t *testing.T) (why string, allow func()) {
	t.Helper()
	refused := uncommittable["git refuses the commit"]
	refused.breaks(t, f)
	return refused.why, func() {
		if err := os.Remove(f.path(".git", "hooks", "pre-commit")); err != nil {
			t.Fatal(err)
		}
	}
}

// wantNothingLeft checks that the task's ledger files are as they were before a
// commit that failed, and that the next command's commit holds only its own
// lines: crew log's entry and the task's updated key.
func (f testCrew) wantNothingLeft(t *testing.T, task Task, before string) {
	t.Helper()
	if now := ledgerFiles(t, task); now != before {
		t.Errorf("a failed commit left the ledger files\n%s\nwant them as they were\n%s", now, before)
	}
	if err := cmdLog(f.another(), []string{task.ID(), "the next command"}); err != nil {
		t.Fatal(err)
	}
	path, _ := filepath.Rel(f.Home, task.Path)
	changed, err := git(f.Home, "show", "--format=%s", "--numstat", "HEAD")
	if want := "log " + task.ID() + "\n\n2\t0\t" + path; err != nil || changed != want {
		t.Errorf("the next command's commit is %q, %v, want %q", changed, err, want)
	}
}

const (
	foundOne  = `{"result":{"findings":["cmd/crew/a.go:1: a name that lies"]}}`
	foundNone = `{"result":{"findings":[]}}`
	addressed = `{"result":{"taken":[1],"declined":[]}}`
	asks      = `{"question":"Keep the old flag?\nI'd drop it."}`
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
		step := records[len(records)-2].Stepped().Step
		want := agent.Spec{Role: called.Role, Session: called.Session, Prompt: testPrompt(step), Model: called.Model, Effort: called.Effort,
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

// A call's background work can start a turn after one that returned: the move
// is made from the later one, and the next call waits for the first to exit,
// which watchedAgent checks.
func TestDriverMovesFromACallsLastReturn(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	done := make(chan struct{})
	a := watched(t, agenttest.ReturnsThenAgain(foundOne, foundNone, done), agenttest.Returns(asks))
	var returns []agent.Return
	a.saw = func(e agent.Event) {
		if e, ok := e.(agent.TurnEnded); ok {
			if returns = append(returns, e.Return); len(returns) == 1 {
				close(done) // the background work ends only once the driver has the first return
			}
		}
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	records := recordsAfter(t, task, 2)
	ended, stepped := records[0].CallEnded(), records[1].Stepped()
	if last := returns[1]; ended.Turns != 2 || !reflect.DeepEqual(ended.Usage, last.Usage) || reflect.DeepEqual(last.Usage, returns[0].Usage) {
		t.Errorf("the call ended with %d turns and %+v used, want its second return's: %+v", ended.Turns, ended.Usage, last)
	}
	if string(ended.Result) != foundNone || !ended.Exited || stepped.Move != "Nothing" {
		t.Errorf("the call ended %+v and the task moved by %s, want its second return and Nothing", ended, stepped.Move)
	}
}

// How a call's return is malformed is ParseReturn's to say, and its tests'.
func TestDriverRefusesAReturn(t *testing.T) {
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		why     string
	}{
		"a return that isn't one of a result and a question": {
			agenttest.Returns(`{"result":{"findings":[]},"question":"Which?"}`), "it holds both a result and a question"},
		"no result, for the agent's reason": {
			agenttest.GivesUp("there's no diff to read"), "the turn ended without a result that meets the schema: there's no diff to read"},
		"no result, for no reason": {
			agenttest.GivesUp(""), "the turn ended without a result that meets the schema"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, c.outcome)
			err := f.driveWith(task, a)
			if want := testTask + " stays at observing: its call ended refused: " + c.why; err == nil || err.Error() != want {
				t.Errorf("the driver says %v, want %s", err, want)
			}
			wantEndedOnly(t, task, CallEnded{Outcome: callRefused, Why: c.why, Exited: true})
			if len(a.started) != 1 {
				t.Errorf("the driver started %d calls, want 1", len(a.started))
			}
		})
	}
}

// wantEndedOnly checks that the task's one call ended as want says, and left no
// other record.
func wantEndedOnly(t *testing.T, task Task, want CallEnded) {
	t.Helper()
	records := recordsAfter(t, task, 1)
	if len(records) != 2 || records[0].Called() == nil || records[1].CallEnded() == nil {
		t.Fatalf("the call left %+v, want only its start and its end", records)
	}
	got := *records[1].CallEnded()
	if got.Call != records[0].ID {
		t.Errorf("the end on record is call %s's, want %s's", got.Call, records[0].ID)
	}
	if got.Outcome != want.Outcome || got.Why != want.Why || !got.Until.Equal(want.Until) || got.Exited != want.Exited || got.Result != nil {
		t.Errorf("the call ended %+v, want %+v", got, want)
	}
}

func TestDriverRecordsWhyACallFailed(t *testing.T) {
	until := time.Date(2026, 12, 17, 18, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		crash   error
		want    CallEnded
	}{
		"the agent's error": {agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}), nil,
			CallEnded{Outcome: callFailed, Why: "API Error: 529 Overloaded", Exited: true}},
		"the agent's error, with no reason": {agenttest.EndsWith(agent.Failed{}), nil,
			CallEnded{Outcome: callFailed, Why: "the agent gave no reason", Exited: true}},
		"a usage limit": {agenttest.EndsWith(agent.UsageLimit{Until: until}), nil,
			CallEnded{Outcome: callUsageLimited, Until: until, Exited: true}},
		"a usage limit of no known time, then a failed exit": {agenttest.EndsWith(agent.UsageLimit{}), errors.New("exit status 1"),
			CallEnded{Outcome: callUsageLimited}},
		"a crash after a turn returned": {agenttest.Returns(foundNone), errors.New("signal: killed"),
			CallEnded{Outcome: callCutShort, Why: "it crashed after a turn ended: signal: killed"}},
		"a crash after a turn with no result": {agenttest.GivesUp("waiting for the tests"), errors.New("signal: killed"),
			CallEnded{Outcome: callCutShort, Why: "it crashed after a turn ended: signal: killed"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			if c.crash != nil {
				allowGroups(t) // the driver ends a crashed call's group
			}
			a := watched(t, c.outcome)
			a.crash = c.crash
			if err := f.driveWith(task, a); err == nil {
				t.Error("the driver says nothing")
			}
			wantEndedOnly(t, task, c.want)
		})
	}
	t.Run("it didn't start", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.taskAt(t, worker.Observing{})
		a := watched(t)
		a.starting = func(agent.Spec) error { return errors.New("claude isn't installed") }
		if err := f.driveWith(task, a); err == nil {
			t.Error("the driver says nothing")
		}
		wantEndedOnly(t, task, CallEnded{Outcome: callFailed, Why: "it didn't start: claude isn't installed"})
	})
}

// allowGroups lets a test with a testCrew, whose PATH holds git alone, run real
// groups. It skips the test where they can't run.
func allowGroups(t *testing.T) {
	t.Helper()
	t.Setenv("PATH", goTestPath)
	requireGroups(t)
	onlyOnPath(t, append([]string{"git"}, groupTools...)...)
}

func TestDriverEndsWhatACrashedCallLeftRunning(t *testing.T) {
	f := newTestCrew(t, "git")
	allowGroups(t)
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(foundNone))
	a.crash = errors.New("signal: killed")
	a.during = func() {
		group := a.started[0].Group
		left := group.Command(sleepPath, "600")
		if err := left.Start(); err != nil {
			t.Fatal(err)
		}
		go left.Wait()
		t.Cleanup(func() { group.End(0) })
		for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			if pids, _ := group.Running(); len(pids) > 0 {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("the call's group never held the process it started")
			}
		}
	}
	if err := f.driveWith(task, a); err == nil {
		t.Error("the driver says nothing")
	}
	if pids, err := a.started[0].Group.Running(); err != nil || len(pids) > 0 {
		t.Errorf("processes %v of the crashed call still run (%v)", pids, err)
	}
	wantEndedOnly(t, task, CallEnded{Outcome: callCutShort, Why: "it crashed after a turn ended: signal: killed"})
}

func TestDriverStartsNoCallItCantRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	before := ledgerFiles(t, task)
	why, allow := f.refuseCommits(t)
	a := watched(t)
	err := f.driveWith(task, a)
	if want := "no call started for " + testTask + "'s step observing, since crew couldn't record it: " + why; err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
	if len(a.started) != 0 {
		t.Errorf("the driver started %d calls, want none", len(a.started))
	}
	allow()
	f.wantNothingLeft(t, task, before)
}

func TestDriverStaysWhenItCantRecordAMove(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks)) // a question's move changes the task file too
	var before, why string
	var allow func()
	a.during = func() {
		before = ledgerFiles(t, task)
		why, allow = f.refuseCommits(t)
	}
	err := f.driveWith(task, a)
	if want := testTask + " stays at observing: its call returned, but crew couldn't record the move: " + why; err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
	if len(a.started) != 1 {
		t.Errorf("the driver started %d calls, want 1", len(a.started))
	}
	allow()
	f.wantNothingLeft(t, task, before)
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

// A call that exits before its turn ends leaves its record open, and no other
// call starts until crew knows how it ended.
func TestDriverStartsNoCallBesideOneWithNoEnd(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Exits())
	err := f.driveWith(task, a)
	id := recordsAfter(t, task, 1)[0].ID
	want := testTask + "'s call " + id + ": it exited before its turn ended\nthe agent exited in the middle of its turn (its output is in " +
		f.path("runs", "p", testTask, id+".jsonl") + ")"
	if err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
	err = f.driveWith(task, a)
	if want := testTask + "'s call " + id + " has no end on record, and crew can't pick one up yet"; err == nil || err.Error() != want {
		t.Errorf("started again, the driver says %v, want %s", err, want)
	}
	if len(a.started) != 1 {
		t.Errorf("the driver started %d calls, want 1", len(a.started))
	}
}

// An endedTurn is a call whose turn has ended with a return, and the agent that
// reads it, unless it's unreadable. It exits once the test closes exits.
type endedTurn struct {
	agent.Agent
	agent.Call
	unreadable error
	closed     bool // its input
	exits      chan struct{}
}

func (c *endedTurn) Read(agent.Spec, int64) ([]agent.Event, int64, error) {
	if c.unreadable != nil {
		return nil, 0, c.unreadable
	}
	return []agent.Event{agent.TurnEnded{Return: agent.Return{Result: []byte(foundNone)}}}, 0, nil
}

func (c *endedTurn) CloseInput() error { c.closed = true; return nil }
func (c *endedTurn) Wait() error       { <-c.exits; return nil }

// What crew can't read may hold a later return, so follow fails even when it
// has read one. It still waits for the call to exit, so the driver never lets
// go of a task whose call runs.
func TestFollowFailsWhenItCantReadACall(t *testing.T) {
	unreadable := errors.New("line 1 isn't JSON")
	for name, whileItRuns := range map[string]error{"while it runs": unreadable, "once it has exited": nil} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := &endedTurn{unreadable: whileItRuns, exits: make(chan struct{})}
				followed := make(chan error, 1)
				go func() {
					_, _, err := driver{agent: c}.follow(agent.Spec{}, c)
					followed <- err
				}()
				time.Sleep(2 * followEvery)
				synctest.Wait()
				if !c.closed || len(followed) != 0 {
					t.Errorf("with the call still running, its input closed: %v, and follow returned: %v", c.closed, len(followed) != 0)
				}
				c.unreadable = unreadable
				close(c.exits)
				if err := <-followed; !errors.Is(err, unreadable) {
					t.Errorf("follow says %v, want %v", err, unreadable)
				}
			})
		})
	}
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
