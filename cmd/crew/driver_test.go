package main

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/proc"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// watchedAgent is the fake agent, with a look at what the driver does with it.
// It fails the test when a call starts while another runs.
type watchedAgent struct {
	*agenttest.Fake
	t         *testing.T
	started   []agent.Spec
	starting  func(agent.Spec) error     // before each call starts; its error is Start's
	during    func()                     // once, while a call runs, before a read
	exited    chan struct{}              // closed once the newest call has exited
	call      agent.Call                 // the newest call
	readAs    atomic.Pointer[agent.Spec] // what the newest read was given
	reads     atomic.Int64               // how many reads there have been
	readErr   error                      // why crew can't read any call
	exit      func(error) error          // what each call's Wait gives, from what the fake's gave
	interrupt func() error               // in place of each call's Interrupt
	running   bool
	left      bool // the newest call's driver died while it ran (leavesNextCall)
	sent      int  // how many messages crew has sent into the newest call
}

type watchedCall struct {
	agent.Call
	a      *watchedAgent
	exited chan struct{} // closed once it has exited
}

func watched(t *testing.T, outcomes ...agenttest.Outcome) *watchedAgent {
	a := &watchedAgent{Fake: agenttest.New(), t: t}
	for _, o := range outcomes {
		a.Then(o)
	}
	return a
}

func (a *watchedAgent) Start(spec agent.Spec) (agent.Call, error) {
	if a.starting != nil {
		if err := a.starting(spec); err != nil {
			return nil, err
		}
	}
	if a.left {
		// This driver saw the call's processes end. The dead one's Wait,
		// which says the call isn't running, may return a little later.
		select {
		case <-a.exited:
		case <-time.After(10 * time.Second):
		}
		a.left = false
	}
	if a.running {
		a.t.Errorf("a call started in session %s while another ran", spec.Session)
	}
	a.started = append(a.started, spec)
	call, err := a.Fake.Start(spec)
	a.running = err == nil
	a.call, a.exited, a.sent = call, make(chan struct{}), 0
	return watchedCall{call, a, a.exited}, err
}

func (a *watchedAgent) Read(spec agent.Spec, offset int64) ([]agent.Event, int64, error) {
	if during := a.during; during != nil {
		a.during = nil
		during()
	}
	a.readAs.Store(&spec)
	a.reads.Add(1)
	events, next, err := a.Fake.Read(spec, offset)
	if a.readErr != nil {
		return nil, offset, a.readErr
	}
	return events, next, err
}

func (c watchedCall) Wait() error {
	err := c.Call.Wait()
	c.a.running = false
	close(c.exited)
	if c.a.exit != nil {
		return c.a.exit(err)
	}
	return err
}

func (c watchedCall) Send(text string) (string, error) {
	c.a.sent++
	return c.Call.Send(text)
}

func (c watchedCall) Interrupt() error {
	if c.a.interrupt != nil {
		return c.a.interrupt()
	}
	return c.Call.Interrupt()
}

// The ways a watched call exits, for watchedAgent.exit.
var (
	killed = errors.New("signal: killed")
	// crashes says the call didn't exit of its own accord, however it exited.
	crashes = func(error) error { return killed }

	// limitOver is a usage limit that has lifted by the time the agent tells of
	// it: it stops the driver that met it, and holds back no call after that.
	limitOver = agent.UsageLimit{Until: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
)

// taskAt is a task whose newest record says it's in step, in a committed ledger.
func (f testCrew) taskAt(t *testing.T, step worker.Step, fields ...string) Task {
	t.Helper()
	return f.enter(t, f.task(t, fields...), step)
}

// implemented puts on record that task's implementing call returned.
func implemented(t *testing.T, task Task) Task {
	t.Helper()
	returnedCall(t, task, worker.Implementing{}, json.RawMessage(implementedPaging))
	return task
}

// enter puts the task in step, in a committed ledger.
func (f testCrew) enter(t *testing.T, task Task, step worker.Step) Task {
	t.Helper()
	f.inProcess = true
	f.moves(t, task, "dispatch", step)
	if err := f.commitLedger("a task at " + step.Name()); err != nil {
		t.Fatal(err)
	}
	return task
}

// driveWith runs the driver on the task, each call with its step's testPrompt.
func (c *Crew) driveWith(task Task, a agent.Agent) error {
	return c.drive(task, a, testStepPrompt)
}

// testPrompt is one the fake can take, for the step of that name.
func testPrompt(step string) string { return "- Remember the word " + step + "." }

// testStepPrompt gives a driver testPrompt as each step's own prompt.
func testStepPrompt(_ *Project, _ Task, step worker.Caller) (string, error) {
	return testPrompt(step.Name()), nil
}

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
	declined  = `{"result":{"taken":[],"declined":[{"finding":1,"why":"It says what it means."}]}}`
	addressed = `{"result":{"taken":[],"declined":[]}}` // where nothing was found
	// implementedPaging is an implementing call's return.
	implementedPaging = `{"result":{"head":"abc1234","purpose":"People page through a long list.","summary":"Pages.","no_pin":"all new"}}`
	asks              = `{"question":"Keep the old flag?\nI'd drop it."}`
	// foundAndAsks is malformed: a return is a result or a question.
	foundAndAsks = `{"result":{"findings":[]},"question":"Which?"}`
)

// One start takes the task through three steps, to a question, and a second
// finds it waiting.
func TestDriverRunsATaskUntilItWaits(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{}, "risk: high") // so security-reviewing makes its call
	from, _ := git(f.Home, "rev-parse", "HEAD")
	a := watched(t, agenttest.Returns(foundOne), agenttest.Returns(declined), agenttest.Returns(asks))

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
	t.Parallel()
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
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{}, "model: opus", "effort: high")
	head := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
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
		want := agent.Spec{Role: called.Role, Session: called.Session, Resume: !called.Fresh, Prompt: testPrompt(at.Stepped().Step), Model: called.Model, Effort: called.Effort,
			Schema: spec.Schema, Dirs: []string{f.Home}, Output: f.path("runs", "p", testTask, r.ID+".jsonl"),
			Group: proc.Group{Name: "crew-call-" + testTask + "-" + r.ID, Dir: task.Worktree()}}
		if called.Role == agent.Observer { // it runs in a copy, with no way to the ledger
			want.Dirs, want.Group.Dir = nil, observersCopy(task)
		}
		if !reflect.DeepEqual(spec, want) {
			t.Errorf("the call started from %+v, want %+v", spec, want)
		}
		if called.Head != head {
			t.Errorf("the call is on record from %s, want the branch's head, %s", called.Head, head)
		}
		c := *called
		c.Step, c.Session, c.Head = "", "", ""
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
	if !reflect.DeepEqual(calls, want) {
		t.Errorf("the calls on record are %+v, want %+v", calls, want)
	}
}

// A worker call resumes the worker session while that session's own last call
// leaves it warm and unchanged. A side call resumes the session of its step's
// last call by the same rules, if crew refused that call, and otherwise starts a
// fresh one. Fresh or not, it's told why crew refused the last.
// The fake agent's Cold is Claude Code's rule: idle over an hour with a context
// of 100,000 tokens or more.
func TestDriverChoosesEachCallsSession(t *testing.T) {
	t.Parallel()
	const worked, large, small = "the-worker-session", 150_000, 2_000
	type past struct {
		call    Called
		ago     time.Duration // how long ago it ended
		context int           // the context its usage gave, or 0 for no usage
		outcome CallOutcome
	}
	ours := Called{Role: agent.Implementer, Session: worked, Fresh: true, Worker: true, Model: "opus", Effort: "high",
		Fingerprint: string(agent.Implementer), Host: "here"}
	byWorker := func(ago time.Duration, context int, change ...func(*Called)) past {
		p := past{ours, ago, context, callReturned}
		for _, c := range change {
			c(&p.call)
		}
		return p
	}
	// side is a side call that ended a minute ago, with a large context.
	side := func(role agent.Role, change ...func(*Called)) past {
		p := past{Called{Role: role, Session: agent.NewUUID(), Fresh: true, Model: "opus", Effort: "high",
			Fingerprint: string(role), Host: "here"}, time.Minute, large, callReturned}
		for _, c := range change {
			c(&p.call)
		}
		return p
	}
	// securityReview is a side call in the worker's own role, as
	// SecurityReviewing's is, so only Called.Worker tells it apart.
	securityReview := func(change ...func(*Called)) past { return side(agent.Implementer, change...) }
	elsewhere := func(c *Called) { c.Host = "elsewhere" }
	lowEffort := func(c *Called) { c.Effort = "low" }
	light := func(c *Called) { c.Model = agent.Light }
	other := func(c *Called) { c.Session = "a-side-session" }
	resumed := func(c *Called) { c.Fresh = false }
	// refusedSide is an Observing call in the session worked, which crew refused.
	refusedSide := func(ago time.Duration, change ...func(*Called)) past {
		inWorked := func(c *Called) { c.Session = worked }
		p := side(agent.Observer, append([]func(*Called){inWorked, light}, change...)...)
		p.ago, p.outcome = ago, callRefused
		return p
	}
	for name, c := range map[string]struct {
		past    []past
		step    worker.Step // nil when the past calls are its own step's
		resumes bool
	}{
		"the task's first call":                   {nil, worker.AddressingObserver{}, false},
		"a warm worker session":                   {[]past{byWorker(5*time.Minute, large)}, worker.AddressingObserver{}, true},
		"a cold one":                              {[]past{byWorker(3*time.Hour, large)}, worker.AddressingObserver{}, false},
		"one idle for hours with a small context": {[]past{byWorker(3*time.Hour, small)}, worker.AddressingObserver{}, true},
		"one whose last call ran on another host": {[]past{byWorker(5*time.Minute, large, elsewhere)}, worker.AddressingObserver{}, false},
		"one whose model changed":                 {[]past{byWorker(5*time.Minute, large, func(c *Called) { c.Model = "sonnet" })}, worker.AddressingObserver{}, false},
		"one whose effort changed":                {[]past{byWorker(5*time.Minute, large, lowEffort)}, worker.AddressingObserver{}, false},
		"one whose fingerprint changed":           {[]past{byWorker(5*time.Minute, large, func(c *Called) { c.Fingerprint = "an older implementer" })}, worker.AddressingObserver{}, false},
		"one the agent couldn't resume":           {[]past{{ours, 5 * time.Minute, large, callCannotResume}}, worker.AddressingObserver{}, false},
		"one cold by its own last call, though a security review ended a minute ago": {[]past{byWorker(3*time.Hour, large), securityReview()}, worker.AddressingObserver{}, false},
		"one warm by its own last call, after a side call":                           {[]past{byWorker(5*time.Minute, large), side(agent.Observer, elsewhere)}, worker.AddressingObserver{}, true},
		"one whose last call, with no usage, ended minutes ago":                      {[]past{byWorker(3*time.Hour, large), byWorker(5*time.Minute, 0)}, worker.AddressingObserver{}, true},
		"one whose last call, with no usage, ended hours ago":                        {[]past{byWorker(5*time.Hour, large), byWorker(2*time.Hour, 0)}, worker.AddressingObserver{}, false},
		"one after a security review on another host":                                {[]past{byWorker(5*time.Minute, large), securityReview(elsewhere)}, worker.AddressingObserver{}, true},
		"one after a security review with another effort":                            {[]past{byWorker(5*time.Minute, large), securityReview(lowEffort)}, worker.AddressingObserver{}, true},
		"a side call beside a warm worker session":                                   {[]past{byWorker(5*time.Minute, large)}, worker.Observing{}, false},
		"one after a side call refused, then run again":                              {[]past{byWorker(5*time.Minute, large), refusedSide(time.Minute, other), refusedSide(time.Minute, other, resumed)}, worker.AddressingObserver{}, true},
		"a side call crew refused":                                                   {[]past{refusedSide(5 * time.Minute)}, nil, true},
		"a side call crew refused, gone cold":                                        {[]past{refusedSide(3 * time.Hour)}, nil, false},
		"a side call crew refused on another host":                                   {[]past{refusedSide(5*time.Minute, elsewhere)}, nil, false},
		"a side call crew refused in an earlier step":                                {[]past{refusedSide(5 * time.Minute)}, worker.Observing{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{}, "model: opus", "effort: high")
			stepped := recordsAfter(t, task, 0)[0].ID
			for _, p := range c.past {
				called := p.call
				called.Step = stepped
				at := time.Now().Add(-p.ago)
				id := add(t, task, Record{At: at, Payload: &called}).ID
				ended := &CallEnded{Call: id, Outcome: p.outcome, Exited: true, Usage: agent.Usage{Context: p.context}}
				if p.outcome == callReturned {
					ended.Result = json.RawMessage(asks)
				}
				if p.outcome == callRefused {
					ended.Why = noResult
				}
				add(t, task, Record{At: at, Payload: ended})
			}
			if c.step != nil {
				f.enter(t, task, c.step)
			}
			a := watched(t)
			hold(t, a.Fake, worked)
			a.Then(agenttest.Returns(asks))

			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			records := recordsAfter(t, task, 0)
			called, _ := lastDriverRecord(records, func(r Record) bool { return r.Called() != nil })
			spec := a.started[0]
			if resumed := spec.Session == worked && spec.Resume; resumed != c.resumes || called.Called().Session != spec.Session || called.Called().Fresh == resumed {
				t.Errorf("the call started in session %s with Resume %v, on record as %+v; want it to resume %s: %v",
					spec.Session, spec.Resume, *called.Called(), worked, c.resumes)
			}
			want := told(worker.Observing{}, refusalTold(noResult))
			if c.resumes {
				want = refusalTold(noResult)
			}
			if c.step == nil && spec.Prompt != want {
				t.Errorf("the call was told %q, want %q", spec.Prompt, want)
			}
		})
	}
}

// hold has the agent hold session, as one an earlier call started.
func hold(t *testing.T, a *agenttest.Fake, session string) {
	t.Helper()
	dir := t.TempDir()
	call, err := a.Start(agent.Spec{Session: session, Prompt: testPrompt("earlier"), Output: filepath.Join(dir, "earlier.jsonl"),
		Group: proc.Group{Name: "crew-test-" + session, Dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	call.CloseInput()
	if err := call.Wait(); err != nil {
		t.Fatal(err)
	}
}

// Each call_ended record holds what its own call spent, per model, though the
// agent reports its session's totals: those count an earlier call only once it
// exited of its own accord, and totals of zero say nothing. The calls here are
// refused, cut short, or ask, each in turn: each later one resumes the session,
// told only why crew refused the one before, or all of it after one cut short.
func TestDriverRecordsWhatEachCallSpent(t *testing.T) {
	t.Parallel()
	first := len(testPrompt(worker.AddressingObserver{}.Name()))
	refused := len(refusalTold(noResult))
	again := len(told(worker.AddressingObserver{}, refusalTold(noResult), cutShortTold))
	side := len(testPrompt(worker.Observing{}.Name()))
	sideRefused := len(refusalTold("it holds both a result and a question"))
	own := func(prompt int, result string) agent.Spend { return agenttest.Spent(prompt, len(result)) }
	only := func(prompt int, result string) map[string]agent.Spend {
		return map[string]agent.Spend{"opus": own(prompt, result)}
	}
	looked := agenttest.Spent(0, len("looked"))
	for name, c := range map[string]struct {
		step     worker.Step
		outcomes []agenttest.Outcome
		want     []map[string]agent.Spend // each call's, in turn
	}{
		"the second of three calls killed after it returned": {
			worker.AddressingObserver{},
			[]agenttest.Outcome{agenttest.Returns(foundOne), agenttest.ReturnsThenDies(foundNone), agenttest.Returns(asks)},
			[]map[string]agent.Spend{only(first, foundOne), only(refused, foundNone), only(again, asks)},
		},
		"calls on two models, one of them used by only one call": {
			worker.AddressingObserver{},
			[]agenttest.Outcome{agenttest.Returns(foundOne), agenttest.ReturnsAfterSubagent(agent.Light, "looked", foundNone), agenttest.Returns(asks)},
			[]map[string]agent.Spend{only(first, foundOne), {"opus": own(refused, foundNone), agent.Light: looked}, only(refused, asks)},
		},
		"a call whose totals came back all zero": {
			worker.AddressingObserver{},
			[]agenttest.Outcome{agenttest.Returns(foundOne), agenttest.ReturnsWithNoUsage(foundNone), agenttest.Returns(asks)},
			[]map[string]agent.Spend{only(first, foundOne), nil, {"opus": own(refused, foundNone).Plus(own(refused, asks))}},
		},
		"a side call refused twice, each of its calls on two models": {
			worker.Observing{},
			[]agenttest.Outcome{
				agenttest.ReturnsAfterSubagent("opus", "looked", foundAndAsks),
				agenttest.ReturnsAfterSubagent("opus", "looked again", foundAndAsks),
				agenttest.ReturnsAfterSubagent("opus", "looked", asks),
			},
			[]map[string]agent.Spend{
				{agent.Light: own(side, foundAndAsks), "opus": looked},
				{agent.Light: own(sideRefused, foundAndAsks), "opus": agenttest.Spent(0, len("looked again"))},
				{agent.Light: own(sideRefused, asks), "opus": looked},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step, "model: opus")
			a := watched(t, c.outcomes...)
			for range c.outcomes {
				if f.driveWith(task, a) == nil { // the task waits on its question
					break
				}
			}
			if spent := spentByCall(t, task); !sameSpends(spent, c.want) {
				t.Errorf("the calls' ends hold %+v, want %+v", spent, c.want)
			}
		})
	}
}

// A fresh worker session counts none of the session it replaced: nothing of
// that is taken off what its first call spent.
func TestDriverTakesNothingOfAReplacedSessionOffItsSuccessor(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.AddressingObserver{}, "risk: high", "model: opus", "effort: high") // high, so security-reviewing makes its call
	a := watched(t, agenttest.Returns(addressed), agenttest.Returns(asks), agenttest.Returns(asks))
	if err := f.driveWith(task, a); err != nil { // to security-reviewing, a side call, and its question
		t.Fatal(err)
	}
	if err := task.Set("effort", "low"); err != nil {
		t.Fatal(err)
	}
	f.enter(t, task, worker.AddressingObserver{})
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if a.started[2].Resume || a.started[2].Session == a.started[0].Session {
		t.Fatalf("the worker call after the effort changed resumed session %s, want a fresh one", a.started[2].Session)
	}
	prompt := func(step worker.Step) int { return len(testPrompt(step.Name())) }
	want := []map[string]agent.Spend{
		{"opus": agenttest.Spent(prompt(worker.AddressingObserver{}), len(addressed))},
		{"opus": agenttest.Spent(prompt(worker.SecurityReviewing{}), len(asks))},
		{"opus": agenttest.Spent(prompt(worker.AddressingObserver{}), len(asks))},
	}
	if spent := spentByCall(t, task); !sameSpends(spent, want) {
		t.Errorf("the calls' ends hold %+v, want %+v", spent, want)
	}
}

// spentByCall is what each of the task's call_ended records holds, in turn.
func spentByCall(t *testing.T, task Task) []map[string]agent.Spend {
	t.Helper()
	var spent []map[string]agent.Spend
	for _, end := range callEnds(t, task) {
		spent = append(spent, end.Usage.Models)
	}
	return spent
}

// sameSpends is whether got and want hold the same models, with the same
// tokens and dollars to within a rounding error.
func sameSpends(got, want []map[string]agent.Spend) bool {
	return slices.EqualFunc(got, want, func(g, w map[string]agent.Spend) bool {
		return maps.EqualFunc(g, w, func(g, w agent.Spend) bool {
			dollars := math.Abs(g.Dollars-w.Dollars) < 1e-12
			g.Dollars, w.Dollars = 0, 0
			return g == w && dollars
		})
	})
}

// A move is made from the last of a call's returns, and the next call waits for
// that call to exit, which watchedAgent checks.
func TestDriverMovesFromACallsLastReturn(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
			f.wantRefused(t, task, worker.Observing{}, c.outcome, c.why)
		})
	}
}

// wantRefused runs the driver on task, in step, whose first call has outcome,
// and checks that crew refuses its return for why, with a record of its end
// alone. The step's call then runs again, so wantRefused lets no other start,
// and checks only what the first left.
func (f testCrew) wantRefused(t *testing.T, task Task, step worker.Step, outcome agenttest.Outcome, why string) {
	t.Helper()
	from, _ := git(f.Home, "rev-parse", "HEAD")
	before := len(recordsAfter(t, task, 0))
	a := watched(t, outcome)
	a.starting = onlyOneStarts(a)
	f.driveWith(task, a)
	if got, want := f.recordCommits(t, task, from), []string{"called ", "call_ended "}; len(got) < 2 || !slices.Equal(got[:2], want) {
		t.Fatalf("the ledger commits added %q, want %q first", got, want)
	}
	records := recordsAfter(t, task, before)
	called, ended := records[0], *records[1].CallEnded()
	ended.Turns, ended.Usage, ended.Head = 0, agent.Usage{}, ""
	if want := (CallEnded{Call: called.ID, Outcome: callRefused, Why: why, Exited: true}); !reflect.DeepEqual(ended, want) {
		t.Errorf("the call ended %+v, want %+v", ended, want)
	}
}

// onlyOneStarts has a's first call start, and no other.
func onlyOneStarts(a *watchedAgent) func(agent.Spec) error {
	return func(agent.Spec) error {
		if len(a.started) > 0 {
			return errors.New("only one call starts here")
		}
		return nil
	}
}

// splitNaming is a split plan's return, whose one piece names commits. The
// driver takes it with uncheckedSplits.
func splitNaming(commits ...string) string {
	piece := worker.Piece{Commits: []worker.Commit{}}
	for _, c := range commits {
		piece.Commits = append(piece.Commits, worker.Commit(c))
	}
	return returning(worker.SplitPlan{Pieces: []worker.Piece{piece}, Recommends: worker.ChoseSplit})
}

// uncheckedSplits has the driver take any split plan, asking nothing, so a test
// sees only what it does with every return that names commits.
func (f testCrew) uncheckedSplits() {
	swapReading(f, func(s worker.ProposingSplit) reading {
		return readAs(func(r worker.SplitPlan) stepMove { return stepMove{"Proposed", s.Proposed(r, "unasked")} })
	})
}

// strayCommit is a commit the worktree's repo holds that isn't on its branch.
func strayCommit(wt gitRepo) string {
	return wt.git("commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "stray")
}

// corruptCommit names an object in the worktree's repo that git can't read, so
// any check of it fails.
func corruptCommit(wt gitRepo) string {
	name := strings.Repeat("1", 40)
	dir := filepath.Join(wt.git("rev-parse", "--path-format=absolute", "--git-common-dir"), "objects", name[:2])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		wt.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name[2:]), []byte("not an object"), 0o444); err != nil {
		wt.t.Fatal(err)
	}
	return name
}

// cutOff puts the worktree's origin out of reach.
func cutOff(wt gitRepo) {
	wt.git("remote", "set-url", "origin", filepath.Join(filepath.Dir(wt.repo), "gone"))
}

// The checks every return has to pass, whatever its step: nothing the call did
// is left uncommitted, the worktree is on the task's branch, and the return
// names only commits that branch holds. Each case readies the worktree, and
// gives the call's return and the reasons crew refuses it for.
func TestDriverRefusesWorkItCouldLoseOrCantFind(t *testing.T) {
	t.Parallel()
	const dirty = "the worktree has uncommitted changes"
	const namesHEAD = `it names "HEAD" as a commit, which isn't a full SHA`
	const notOnBranch = "the worktree isn't on the task's branch, " + testBranch
	offBranch := func(commit string) string { return "it names commit " + commit + ", which isn't on the task's branch" }
	for name, c := range map[string]struct {
		step  worker.Step
		ready func(wt gitRepo) (ret string, why []string)
	}{
		"uncommitted changes": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			wt.write("left.txt", "")
			return splitNaming(wt.git("rev-parse", "HEAD")), []string{dirty}
		}},
		"uncommitted changes, with a question": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			wt.write("left.txt", "")
			return asks, []string{dirty}
		}},
		// Not a base-checked step, which would fail before its call starts.
		"a HEAD git can't read": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			if err := os.WriteFile(wt.git("rev-parse", "--path-format=absolute", "--git-path", "HEAD"), []byte("ref: refs/heads/a..b\n"), 0o644); err != nil {
				wt.t.Fatal(err)
			}
			return asks, []string{"crew couldn't check that the worktree is on the task's branch: exit status 128"}
		}},
		"a commit the branch doesn't hold, in a split's piece": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			stray := strayCommit(wt)
			return splitNaming(wt.git("rev-parse", "HEAD"), stray), []string{offBranch(stray)}
		}},
		"a commit git doesn't know": {worker.ProposingSplit{}, func(gitRepo) (string, []string) {
			unknown := strings.Repeat("0123456789", 4)
			return splitNaming(unknown), []string{offBranch(unknown)}
		}},
		"a commit git can't read": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			corrupt := corruptCommit(wt)
			return splitNaming(corrupt), []string{"crew couldn't check that the task's branch holds commit " + corrupt + ": exit status 128"}
		}},
		"HEAD given as a commit": {worker.ProposingSplit{}, func(gitRepo) (string, []string) {
			return splitNaming("HEAD"), []string{namesHEAD}
		}},
		"every reason at once": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			stray := strayCommit(wt)
			wt.write("left.txt", "")
			return strings.TrimSuffix(splitNaming(stray), "}") + `,"question":"Which?"}`,
				[]string{"it holds both a result and a question", dirty, offBranch(stray)}
		}},
		"HEAD and a commit the branch doesn't hold": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			stray := strayCommit(wt)
			return splitNaming("HEAD", stray), []string{namesHEAD, offBranch(stray)}
		}},
		"the worktree on another branch": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			wt.git("switch", "--quiet", "-c", "other")
			other := wt.commit("other")
			return splitNaming(other), []string{notOnBranch, offBranch(other)}
		}},
		"a detached HEAD": {worker.ProposingSplit{}, func(wt gitRepo) (string, []string) {
			wt.git("switch", "--quiet", "--detach")
			detached := wt.commit("detached")
			return splitNaming(detached), []string{notOnBranch, offBranch(detached)}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.uncheckedSplits()
			task := f.taskAt(t, c.step)
			ret, why := c.ready(gitRepo{t, task.Worktree()})
			f.wantRefused(t, task, c.step, agenttest.Returns(ret), strings.Join(why, "\n"))
		})
	}
}

// crew starts no fresh worker call when it can't tell what work the call would
// pick up: the call could redo that work, or discard it.
func TestDriverStartsNoFreshWorkerCallWhenItCantTellWhatItPicksUp(t *testing.T) {
	for name, c := range map[string]struct {
		fields []string
		ready  func(wt gitRepo)
		want   string
	}{
		"whether changes are uncommitted": {nil, breakIndex,
			"crew can't tell whether 001-task's worktree has uncommitted changes: exit status 128"},
		"where the task's commits start": {[]string{"base: agent/gone"}, func(gitRepo) {},
			"crew can't tell where 001-task's own commits start: origin/agent/gone is gone, and no base_sha says where "},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.ProposingSplit{}, c.fields...)
			c.ready(gitRepo{t, task.Worktree()})
			a := watched(t)
			if err := f.driveWith(task, a); err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("the driver returned %v, want %s", err, c.want)
			}
			if len(a.started) != 0 {
				t.Errorf("the driver started %d calls, want none", len(a.started))
			}
		})
	}
}

// A return is refused too when crew can't check that nothing is left
// uncommitted. git can read the worktree until the call runs: crew starts no
// fresh worker call in one it can't read.
func TestDriverRefusesAReturnFromAWorktreeItCantCheck(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.ProposingSplit{})
	wt := gitRepo{t, task.Worktree()}
	a := watched(t, agenttest.Returns(asks))
	a.starting = onlyOneStarts(a)
	a.during = func() { breakIndex(wt) }
	f.driveWith(task, a)
	ends := callEnds(t, task)
	if len(ends) == 0 {
		t.Fatal("no call's end is on record")
	}
	const why = "crew couldn't check that the worktree is clean: exit status 128"
	if ends[0].Outcome != callRefused || ends[0].Why != why {
		t.Errorf("the call ended %+v, want it refused: %s", ends[0], why)
	}
}

// breakIndex leaves wt's index unreadable, so git can't say what's uncommitted.
func breakIndex(wt gitRepo) {
	wt.t.Helper()
	if err := os.WriteFile(wt.git("rev-parse", "--path-format=absolute", "--git-path", "index"), []byte("not an index"), 0o644); err != nil {
		wt.t.Fatal(err)
	}
}

// Whether origin has a return's commits decides nothing, so a return naming
// commits only the branch here holds makes its move, even with origin out of
// reach.
func TestDriverTakesWorkOriginLacks(t *testing.T) {
	t.Parallel()
	for name, ready := range map[string]func(gitRepo){
		"origin lacks its commits": func(gitRepo) {},
		"origin out of reach":      cutOff,
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.uncheckedSplits()
			task := f.taskAt(t, worker.ProposingSplit{})
			wt := gitRepo{t, task.Worktree()}
			unpushed := wt.commit("unpushed")
			ready(wt)
			if err := f.driveWith(task, watched(t, agenttest.Returns(splitNaming(unpushed)))); err != nil {
				t.Fatal(err)
			}
			records := recordsAfter(t, task, 0)
			if moved := records[len(records)-1].Stepped(); moved == nil || moved.Step != "size-question" {
				t.Errorf("the call left %+v, want a move to size-question", records[len(records)-1])
			}
		})
	}
}

// What a call that didn't return left running may commit until crew ends it, so
// the call's end keeps the branch's head as it is after that.
func TestDriverRecordsTheHeadOnceAllACallStartedHasEnded(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	var late string
	was := endCallGroup
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) {
		late = gitRepo{t, task.Worktree()}.commit("late")
		return nil, nil
	}
	t.Cleanup(func() { endCallGroup = was })
	f.driveWith(task, watched(t, agenttest.EndsWith(agent.UsageLimit{})))
	if ends := endsOf(t, task, worker.Observing{}); len(ends) != 1 || ends[0].Head != late {
		t.Errorf("the calls ended %+v, want one with the head %s", ends, late)
	}
}

// A usage limit stops the driver where it is, with how the call ended on record,
// even when the limit has lifted since. That's no failure: the task stays at its
// step, and once nothing holds the project's calls, the next driver makes the
// step's next call. Which ending a call's return and exit come to is
// TestAReadingSaysHowACallEnded's; here, each ending as the driver records and
// says it.
func TestDriverStopsWhenACallIsLimited(t *testing.T) {
	t.Parallel()
	until := time.Date(2026, 12, 17, 18, 0, 0, 0, time.UTC)
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		exit    func(error) error
		want    CallEnded // with the turns and usage of the agent's last return, when it gave one
		says    string    // how the driver says it ended
	}{
		"a usage limit that has lifted": {outcome: agenttest.EndsWith(agent.UsageLimit{Until: until}),
			want: CallEnded{Outcome: callUsageLimited, Until: until, Exited: true},
			says: "its call reached a usage limit, which lifts at " + until.Local().Format(logTime)},
		"a usage limit of no known time, then a bad exit": {outcome: agenttest.EndsWith(agent.UsageLimit{}), exit: crashes,
			want: CallEnded{Outcome: callUsageLimited}, says: "its call reached a usage limit"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, c.outcome)
			a.exit = c.exit
			if err := f.driveWith(task, a); err != nil {
				t.Errorf("the driver fails with %v, want no failure", err)
			}

			records := recordsAfter(t, task, 0)
			if len(records) != 3 || records[1].Called() == nil || records[2].CallEnded() == nil {
				t.Fatalf("the call left %+v, want its start and its end", records[1:])
			}
			at, call := records[0], records[1]
			want := c.want
			want.Call, want.Head = call.ID, call.Called().Head
			events, _, _ := a.Read(a.started[0], 0)
			for _, e := range events {
				if ended, ok := e.(agent.TurnEnded); ok {
					want.Turns, want.Usage = ended.Return.Turns, ended.Return.Usage
				}
			}
			if got := *records[2].CallEnded(); !reflect.DeepEqual(got, want) {
				t.Errorf("the call ended %+v, want %+v", got, want)
			}
			says := "observing waits on the usage limit: " + testTask + " stays at observing, since " + c.says + "\n"
			if log := f.driveLog(t); !strings.HasSuffix(log, says) {
				t.Errorf("drive.log holds\n%s\nwant it to end with %q", log, says)
			}

			if c.want.Until.IsZero() {
				add(t, task, Record{Payload: &LimitLifted{Limit: records[2].ID}})
			}
			again := watched(t, agenttest.Returns(asks))
			if err := f.driveWith(task, again); err != nil {
				t.Fatalf("started again, the driver says %v", err)
			}
			next := recordsAfter(t, task, 3)
			if c.want.Until.IsZero() {
				next = next[1:] // the lift
			}
			if len(again.started) != 1 || next[0].Called() == nil || next[0].Called().Step != at.ID {
				t.Errorf("started again, the driver made %d calls, the first on record as %+v, want one for step %s", len(again.started), next[0], at.ID)
			}
		})
	}
}

// A usage limit, a session the agent couldn't resume or another of its errors is
// how a call ended, whatever its process did next. Short of those, a call died
// when no turn ended, or when its process didn't exit of its own accord;
// otherwise crew takes its return or refuses it, as TestDriverRefusesAReturn checks.
func TestAReadingSaysHowACallEnded(t *testing.T) {
	until := time.Date(2026, 12, 17, 18, 0, 0, 0, time.UTC)
	usage := agent.Usage{Models: map[string]agent.Spend{"a-model": {Input: 3, Output: 5, Dollars: 0.01}}, Context: 8}
	const (
		turns  = 2
		see    = " (its output is in run.jsonl)"
		notOwn = "it didn't exit of its own accord after a turn ended: signal: killed" + see
		noTurn = "it exited before a turn ended"
	)
	turn := func(err error, result string) *agent.Return {
		return &agent.Return{Err: err, Result: []byte(result), Turns: turns, Usage: usage}
	}
	for name, c := range map[string]struct {
		resume bool
		last   *agent.Return
		crash  error
		want   CallEnded
	}{
		"no turn ended, then an exit of its own accord": {want: CallEnded{Outcome: callDied, Why: noTurn + see, Exited: true}},
		"no turn ended, then a bad exit":                {crash: killed, want: CallEnded{Outcome: callDied, Why: noTurn + ": signal: killed" + see}},
		"a usage limit": {last: turn(agent.UsageLimit{Until: until}, ""),
			want: CallEnded{Outcome: callUsageLimited, Until: until, Turns: turns, Usage: usage, Exited: true}},
		"a usage limit, then a bad exit": {last: turn(agent.UsageLimit{}, ""), crash: killed,
			want: CallEnded{Outcome: callUsageLimited, Turns: turns, Usage: usage}},
		"the agent's error": {last: turn(agent.Failed{Why: "API Error: 529 Overloaded"}, ""),
			want: CallEnded{Outcome: callFailed, Why: "API Error: 529 Overloaded", Turns: turns, Usage: usage, Exited: true}},
		"the agent's error, then a bad exit": {last: turn(agent.Failed{Why: "API Error: 529 Overloaded"}, ""), crash: killed,
			want: CallEnded{Outcome: callFailed, Why: "API Error: 529 Overloaded", Turns: turns, Usage: usage}},
		"the agent's error, with no reason": {last: turn(agent.Failed{}, ""),
			want: CallEnded{Outcome: callFailed, Why: "the agent gave no reason" + see, Turns: turns, Usage: usage, Exited: true}},
		"a resume the agent can't make": {resume: true, last: turn(agent.ErrCannotResume, ""),
			want: CallEnded{Outcome: callCannotResume, Why: agent.ErrCannotResume.Error(), Turns: turns, Usage: usage, Exited: true}},
		"the same, then a bad exit": {resume: true, last: turn(agent.ErrCannotResume, ""), crash: killed,
			want: CallEnded{Outcome: callCannotResume, Why: agent.ErrCannotResume.Error(), Turns: turns, Usage: usage}},
		"a fresh call that says it can't resume": {last: turn(agent.ErrCannotResume, ""),
			want: CallEnded{Outcome: callFailed, Why: agent.ErrCannotResume.Error(), Turns: turns, Usage: usage, Exited: true}},
		"a bad exit after a result": {last: turn(nil, foundNone), crash: killed,
			want: CallEnded{Outcome: callDied, Why: notOwn, Turns: turns, Usage: usage}},
		"a bad exit after a question": {last: turn(nil, asks), crash: killed,
			want: CallEnded{Outcome: callDied, Why: notOwn, Turns: turns, Usage: usage}},
		"a bad exit after a return crew would refuse": {last: turn(nil, foundAndAsks), crash: killed,
			want: CallEnded{Outcome: callDied, Why: notOwn, Turns: turns, Usage: usage}},
		"a bad exit after no result": {last: turn(agent.ErrNoResult, ""), crash: killed,
			want: CallEnded{Outcome: callDied, Why: notOwn, Turns: turns, Usage: usage}},
		"a result, then an exit of its own accord": {last: turn(nil, foundNone),
			want: CallEnded{Outcome: callReturned, Result: []byte(foundNone), Turns: turns, Usage: usage, Exited: true}},
		"no result, then an exit of its own accord": {last: turn(agent.ErrNoResult, ""),
			want: CallEnded{Outcome: callRefused, Why: agent.ErrNoResult.Error(), Turns: turns, Usage: usage, Exited: true}},
	} {
		t.Run(name, func(t *testing.T) {
			got, _ := readingOf(worker.Observing{}).end(c.last, c.crash, agent.Spec{Resume: c.resume, Output: "run.jsonl"})
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("the call ended %+v, want %+v", got, c.want)
			}
		})
	}
}

// nothingLeftRunning has every driver find nothing running in a call's group, with no
// systemd to ask. TestMain calls it, so that's what a test's driver finds unless the
// test sets something else (restoreGroupCalls, allowGroups).
func nothingLeftRunning() {
	endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return nil, nil }
	callGroupRunning = func(proc.Group) ([]int, error) { return nil, nil }
}

// restoreGroupCalls puts endCallGroup and callGroupRunning back once t ends, so t can
// set them.
func restoreGroupCalls(t *testing.T) {
	t.Helper()
	notParallel(t)
	ends, running := endCallGroup, callGroupRunning
	t.Cleanup(func() { endCallGroup, callGroupRunning = ends, running })
}

// What a call that made no move left running is ended before its end goes on
// record, however its process exited, and no other call starts beside it.
func TestDriverEndsWhatACallLeftBeforeRecordingItsEnd(t *testing.T) {
	for name, c := range map[string]struct {
		outcome agenttest.Outcome
		exit    func(error) error
		ends    CallOutcome
	}{
		"its process died": {agenttest.Returns(foundNone), crashes, callDied},
		"it ended with an error and exited by itself": {agenttest.EndsWith(agent.Failed{Why: "API Error: 529 Overloaded"}), nil, callFailed},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			allowGroups(t)
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, c.outcome)
			a.exit = c.exit
			a.starting = onlyOneStarts(a)
			a.during = func() { runInGroup(t, a.started[0].Group) }
			ends := endCallGroup
			ended := false
			endCallGroup = func(g proc.Group, grace time.Duration) ([]int, error) {
				if ended {
					return nil, nil // for a call that couldn't start
				}
				if records := recordsAfter(t, task, 2); len(records) > 0 {
					t.Errorf("the call's end went on record before its group ended: %+v", records)
				}
				left, err := ends(g, grace)
				if pids, err := g.Running(); err != nil || len(pids) > 0 {
					t.Errorf("processes %v still run once the call's group has ended (%v)", pids, err)
				}
				ended = true
				return left, err
			}
			t.Cleanup(func() { endCallGroup = ends })

			f.driveWith(task, a)
			if !ended {
				t.Error("the driver didn't end the call's group")
			}
			if records := recordsAfter(t, task, 2); len(records) == 0 || records[0].CallEnded().Outcome != c.ends {
				t.Errorf("the call left %+v, want its end, %s, first", records, c.ends)
			}
		})
	}
}

// allowGroups lets a test, whose PATH holds git alone, run real groups, and the
// fake agent's commands in them. It skips the test where they can't run.
func allowGroups(t *testing.T) {
	t.Helper()
	requireGroups(t)
	onlyOnPath(t, append([]string{"git", "sh", "perl", "sleep"}, groupTools...)...)
	restoreGroupCalls(t)
	endCallGroup, callGroupRunning = proc.Group.End, proc.Group.Running
}

// A call's end stays off the record while crew can't be sure nothing it
// started still runs: when End leaves a process, or fails. No test can start a
// process End leaves, since every process dies at a SIGKILL, so End is swapped
// here.
func TestDriverRecordsNoEndForACallItCouldntEndAllOf(t *testing.T) {
	for name, c := range map[string]struct {
		left []int
		err  error
		why  string
	}{
		"a process that won't end": {left: []int{42}, why: "processes [42] still run"},
		"an End that fails":        {err: errors.New("systemd is gone"), why: "systemd is gone"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			ends := endCallGroup
			endCallGroup = func(proc.Group, time.Duration) ([]int, error) { return c.left, c.err }
			t.Cleanup(func() { endCallGroup = ends })
			task := f.taskAt(t, worker.Observing{})
			err := f.driveWith(task, watched(t, agenttest.Exits()))
			wantNoEndKept(t, f, task, err, c.why)
		})
	}
}

// wantNoEndKept checks that the task's only call has no end on record, since
// crew couldn't end all it started, for the reason that starts why, and that the
// driver started again starts no call.
func wantNoEndKept(t *testing.T, f testCrew, task Task, err error, why string) {
	t.Helper()
	id := onlyStarted(t, task)
	want := testTask + " stays at observing, with no end on record for its call " + id + ", since crew couldn't end all it started: " + why
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("the driver says %v, want %s…", err, want)
	}
	again := watched(t)
	again.starting = func(agent.Spec) error { t.Error("started again, the driver starts a call"); return nil }
	err = f.driveWith(task, again)
	if err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("started again, the driver says %v, want %s…", err, want)
	}
}

// onlyStarted checks that the task's only call has its start on record and no
// end, and gives back its ID.
func onlyStarted(t *testing.T, task Task) string {
	t.Helper()
	records := recordsAfter(t, task, 0)
	for i, r := range slices.Backward(records) {
		if r.Stepped() != nil {
			records = records[i+1:] // since the task entered its step
			break
		}
	}
	if len(records) != 1 || records[0].Called() == nil {
		t.Fatalf("the call left %+v, want only its start", records)
	}
	return records[0].ID
}

// A call crew can't read keeps its task's driver until it exits, and has no
// end on record, so crew learns how it ended from its output.
func TestDriverWaitsForACallItCantRead(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	working := make(chan struct{})
	a := watched(t, agenttest.ReturnsThenAgain(foundOne, foundNone, working))
	a.readErr = errors.New("a line that isn't JSON")
	a.during = func() { // at the read that fails first
		a.during = func() { // at a read after it, while the call works on
			if !a.running {
				t.Error("the call exited while it worked on")
			}
			err := f.another().driveWith(task, watched(t))
			if want := "another driver is running " + testTask + " already"; err == nil || err.Error() != want {
				t.Errorf("a second driver says %v while the call runs, want %s", err, want)
			}
			close(working)
		}
	}
	err := f.driveWith(task, a)
	if a.running {
		t.Error("the driver let go of the task while its call ran")
	}
	id := onlyStarted(t, task)
	want := testTask + " stays at observing, with no end on record for its call " + id + ", since crew can't read what it did: a line that isn't JSON (its output is in " +
		f.path("runs", "p", testTask, id+".jsonl") + ")"
	if err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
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
	"a call":                    {agenttest.Returns(foundOne), false, "no call started for " + testTask + "'s step observing: "},
	"a call's end with no move": {agenttest.Returns(foundAndAsks), true, "since crew refused its call's return: it holds both a result and a question (and crew couldn't record that: "},
	"a move":                    {agenttest.Returns(foundOne), true, "but crew couldn't record the move from observing: "},
	"a question's move":         {agenttest.Returns(asks), true, "but crew couldn't record the move from observing: "},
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
	notParallel(t)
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
			// With its base on record, as dispatch leaves it, the base check writes nothing.
			task := f.taskAt(t, worker.Observing{}, "base_sha: "+gitRepo{t, f.repo}.git("rev-parse", "main"))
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
// is left to land with another command's commit.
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

// A task with no records yet, such as a draft dispatched with --force, takes its first
// one, and is left with none when it can't be committed.
func TestDriverCommitsATasksFirstRecord(t *testing.T) {
	for name, commits := range map[string]bool{"committed": true, "git refuses the commit": false} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: draft")
			if err := os.Remove(task.RecordsPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			first, err := firstStepped(KindBuild, "aaa1111")
			if err != nil {
				t.Fatal(err)
			}
			if !commits {
				uncommittable[name].breaks(t, f)
			}
			r := newRecord("test", nil)
			r.Payload = first
			err = driver{Crew: f.Crew, task: task}.commitRecords("dispatched", []Record{r})
			if n := len(recordsAfter(t, task, 0)); (err == nil) != commits || (n == 1) != commits {
				t.Errorf("commitRecords = %v, leaving %d records; want the record kept: %v", err, n, commits)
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

// Records that the driver can neither commit nor put back stand: it takes the
// write as made, and carries on.
func TestDriverCarriesOnWhenItCantPutTheRecordsBack(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks)) // a question's move, after which the task waits
	a.during = func() {
		uncommittable["git refuses the commit"].breaks(t, f)
		failWrite(t, task.RecordsPath(), 2) // the move's own write is the first
	}
	if err := f.driveWith(task, a); err != nil {
		t.Errorf("the driver says %v, want it to make the move", err)
	}
	if at := lastStep(t, task); at != "blocked" {
		t.Errorf("the task is at %s, want blocked", at)
	}
	want := testTask + `'s records "from observing" stand, and land with the ledger's next commit: crew couldn't commit them (` +
		uncommittable["git refuses the commit"].why + "), nor put " + task.RecordsPath() + " back as it was (the write didn't land)"
	if len(f.warnings) == 0 || f.warnings[0] != want {
		t.Errorf("the driver warned %q, want %s first", f.warnings, want)
	}
}

// The driver records no move its step doesn't have, though another step does.
func TestDriverRefusesAnotherStepsMove(t *testing.T) {
	f := newTestCrew(t, "git")
	swapReading(f, func(worker.Observing) reading {
		return readAs(func(worker.Observed) stepMove { return stepMove{"Clean", worker.HandingOver{}} })
	})
	task := f.taskAt(t, worker.Observing{})
	err := f.driveWith(task, watched(t, agenttest.Returns(foundNone)))
	if want := `couldn't record the move from observing: step observing has no move named "Clean"`; err == nil || !strings.HasSuffix(err.Error(), want) {
		t.Errorf("the driver says %v, want it to end %q", err, want)
	}
	for _, r := range recordsAfter(t, task, 1) {
		if r.Stepped() != nil {
			t.Errorf("the driver recorded the move %+v", r.Stepped())
		}
	}
}

// A question's item and Log line come after its move is committed. When the
// driver can't write them, the question is still asked, and the driver warns.
func TestDriverAsksAQuestionItCantList(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	a.during = func() { failWrite(t, task.Path, 1) }
	if err := f.driveWith(task, a); err != nil {
		t.Errorf("the driver says %v, want it to make the move", err)
	}
	records := recordsAfter(t, task, 1)
	if len(records) != 4 || records[2].Question() == nil || records[3].Stepped().Step != "blocked" {
		t.Fatalf("the call left %+v, want its end, its question and a move to blocked", records[1:])
	}
	want := "crew couldn't list question " + records[2].ID + " in " + task.Path + ": the write didn't land"
	if len(f.warnings) != 1 || f.warnings[0] != want {
		t.Errorf("the driver warned %q, want %s", f.warnings, want)
	}
}

// No answer can come between a question's move and its listing, or the task
// file would show a settled question unchecked: the driver lists the question
// under the ledger lock it took for the move.
func TestDriverListsAQuestionUnderItsMovesLock(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	var moved, listed *heldLock
	a.during = func() {
		t.Cleanup(func() { rename = os.Rename })
		rename = func(old, new string) error {
			switch new {
			case task.RecordsPath():
				moved = f.ledgerLock
			case task.Path:
				listed = f.ledgerLock
			}
			return os.Rename(old, new)
		}
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if moved == nil || listed != moved {
		t.Errorf("the driver listed the question under lock %p, want the move's, %p", listed, moved)
	}
}

// git may fail after it has committed, when a post-commit hook runs too long.
// The driver takes the write as made, and carries on.
func TestDriverCarriesOnWhenGitFailsAfterItCommits(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks)) // a question's move, after which the task waits
	// The hook kills the move's commit, and lets the question's listing commit.
	a.during = func() { gitHook(t, f.Home, "post-commit", `[ -e "$0.ran" ] && exit; : >"$0.ran"; kill -9 $PPID`) }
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

// crew status holds the driver's lock for a moment to see whether a driver runs. A
// driver that starts then waits for it, rather than leave the task to the next tick.
func TestDriverStartsWhileCrewLooksForOne(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	look, err := f.driverLock(task)
	if err != nil {
		t.Fatal(err)
	}
	f.fakes.onSleep = func(time.Duration) { look.Close() } // the driver waits for the lock
	a := watched(t, agenttest.Returns(asks))
	if err := f.driveWith(task, a); err != nil || len(a.started) != 1 {
		t.Errorf("the driver started %d calls and says %v, want one call", len(a.started), err)
	}
}

func TestOneDriverRunsATask(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
		got, err := readingOf(worker.SecurityReviewing{})([]byte(result))
		if err != nil {
			t.Fatal(err)
		}
		if next, _, err := got.next(driver{}); err != nil || next != want {
			t.Errorf("%s makes the move %+v, %v, want %+v", result, next, err, want)
		}
	}
}

func TestDriverRefusesAStepItCantRun(t *testing.T) {
	t.Parallel()
	f := newTestCrew(t, "git")
	swapReading(f, func(worker.Observing) reading { return nil })
	task := f.taskAt(t, worker.Observing{})
	a := watched(t)
	err := f.driveWith(task, a)
	if want := "crew can't run " + testTask + "'s step observing yet"; err == nil || err.Error() != want || len(a.started) != 0 {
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
