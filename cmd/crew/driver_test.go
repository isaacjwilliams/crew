package main

import (
	"cmp"
	"encoding/json"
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
			f.wantRefused(t, task, worker.Observing{}, c.outcome, c.why)
		})
	}
}

// wantRefused runs the driver on task, in step, whose one call has outcome, and
// checks that crew refuses its return for why, and records only the call and
// its end.
func (f testCrew) wantRefused(t *testing.T, task Task, step worker.Step, outcome agenttest.Outcome, why string) {
	t.Helper()
	from, _ := git(f.Home, "rev-parse", "HEAD")
	a := watched(t, outcome)
	err := f.driveWith(task, a)
	if want := testTask + " stays at " + step.Name() + ", since crew refused its call's return: " + why; err == nil || err.Error() != want {
		t.Errorf("the driver says %v, want %s", err, want)
	}
	if got, want := f.recordCommits(t, task, from), []string{"called ", "call_ended "}; !slices.Equal(got, want) {
		t.Fatalf("the ledger commits added %q, want %q", got, want)
	}
	records := recordsAfter(t, task, 0)
	called, ended := records[len(records)-2], *records[len(records)-1].CallEnded()
	ended.Turns, ended.Usage = 0, agent.Usage{}
	if want := (CallEnded{Call: called.ID, Outcome: callRefused, Why: why, Exited: true}); !reflect.DeepEqual(ended, want) {
		t.Errorf("the call ended %+v, want %+v", ended, want)
	}
	if len(a.started) != 1 {
		t.Errorf("the driver started %d calls, want 1", len(a.started))
	}
}

// splitNaming is a split plan's return, whose one piece names commits.
func splitNaming(commits ...string) string {
	b, err := json.Marshal(commits)
	if err != nil {
		panic(err)
	}
	return `{"result":{"pieces":[{"title":"Docs","commits":` + string(b) + `,"builds_on":""}]}}`
}

// unpushedCommit is a commit only the worktree's repo holds, beside its branch.
func unpushedCommit(wt gitRepo) string {
	return wt.git("commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "unpushed")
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

// The checks every return has to pass, whatever its step: nothing the call did
// can be lost, and it names no commit only this machine has. Each case readies
// the worktree, and gives the call's return and the reasons crew refuses it for.
func TestDriverRefusesWorkThatIsntOnOrigin(t *testing.T) {
	const dirty = "the worktree has uncommitted changes"
	const namesHEAD = `it names "HEAD" as a commit, which isn't a full SHA`
	notOnOrigin := func(commit string) string { return "it names commit " + commit + ", which isn't on origin" }
	// cutOff puts origin out of reach, and gives the reason crew can't check it.
	cutOff := func(wt gitRepo) string {
		gone := filepath.Join(filepath.Dir(wt.repo), "gone")
		wt.git("remote", "set-url", "origin", gone)
		return "crew couldn't fetch origin to check that it has the work: fatal: '" + gone + "' does not appear to be a git repository"
	}
	for name, c := range map[string]struct {
		step  worker.Step
		ready func(t *testing.T, f testCrew, wt gitRepo) (ret string, why []string)
	}{
		"uncommitted changes": {worker.Observing{}, func(t *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			wt.write("left.txt", "")
			return foundNone, []string{dirty}
		}},
		"an unpushed commit, with a result that names none": {worker.Observing{}, func(_ *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			wt.commit("unpushed")
			return foundNone, []string{"the worktree has 1 commit that origin doesn't"}
		}},
		"unpushed commits, with a question": {worker.Observing{}, func(_ *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			wt.commit("unpushed")
			wt.commit("unpushed too")
			return asks, []string{"the worktree has 2 commits that origin doesn't"}
		}},
		"an unpushed commit in a split's piece": {worker.ProposingSplit{}, func(_ *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			unpushed := unpushedCommit(wt)
			return splitNaming(wt.git("rev-parse", "HEAD"), unpushed), []string{notOnOrigin(unpushed)}
		}},
		"a commit only a branch deleted on origin held": {worker.ProposingSplit{}, func(t *testing.T, f testCrew, wt gitRepo) (string, []string) {
			deleted := unpushedCommit(wt)
			wt.git("push", "-q", "origin", deleted+":refs/heads/deleted")
			if err := refreshOrigin(wt.repo); err != nil { // an earlier call's check saw the branch
				t.Fatal(err)
			}
			runIn(t, f.origin, "git", "branch", "-q", "-D", "deleted")
			return splitNaming(deleted), []string{notOnOrigin(deleted)}
		}},
		"a worktree commit only a branch deleted on origin held": {worker.Observing{}, func(t *testing.T, f testCrew, wt gitRepo) (string, []string) {
			wt.commit("pushed, then deleted")
			wt.git("push", "-q", "origin", "HEAD:refs/heads/deleted")
			if err := refreshOrigin(wt.repo); err != nil { // an earlier call's check saw the branch
				t.Fatal(err)
			}
			runIn(t, f.origin, "git", "branch", "-q", "-D", "deleted")
			return foundNone, []string{"the worktree has 1 commit that origin doesn't"}
		}},
		"a commit git doesn't know": {worker.ProposingSplit{}, func(*testing.T, testCrew, gitRepo) (string, []string) {
			unknown := strings.Repeat("0123456789", 4)
			return splitNaming(unknown), []string{notOnOrigin(unknown)}
		}},
		"a commit git can't read": {worker.ProposingSplit{}, func(_ *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			corrupt := corruptCommit(wt)
			return splitNaming(corrupt), []string{"crew couldn't check that origin has commit " + corrupt + ": exit status 128"}
		}},
		"HEAD given as a commit": {worker.ProposingSplit{}, func(*testing.T, testCrew, gitRepo) (string, []string) {
			return splitNaming("HEAD"), []string{namesHEAD}
		}},
		"origin out of reach": {worker.Observing{}, func(_ *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			return foundNone, []string{cutOff(wt)}
		}},
		"every reason at once": {worker.ProposingSplit{}, func(t *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			unpushed := wt.commit("unpushed")
			wt.write("left.txt", "")
			return strings.TrimSuffix(splitNaming(unpushed), "}") + `,"question":"Which?"}`,
				[]string{"it holds both a result and a question", dirty, "the worktree has 1 commit that origin doesn't", notOnOrigin(unpushed)}
		}},
		"HEAD given while origin is out of reach": {worker.ProposingSplit{}, func(_ *testing.T, _ testCrew, wt gitRepo) (string, []string) {
			return splitNaming("HEAD"), []string{namesHEAD, cutOff(wt)}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, c.step)
			ret, why := c.ready(t, f, gitRepo{t, task.Worktree()})
			f.wantRefused(t, task, c.step, agenttest.Returns(ret), strings.Join(why, "\n"))
		})
	}
}

// A return naming commits it pushed makes its move.
func TestDriverTakesWorkThatIsOnOrigin(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.ProposingSplit{})
	wt := gitRepo{t, task.Worktree()}
	pushed := wt.commit("pushed")
	wt.git("push", "-q", "origin", "HEAD")
	if err := f.driveWith(task, watched(t, agenttest.Returns(splitNaming(pushed)))); err != nil {
		t.Fatal(err)
	}
	records := recordsAfter(t, task, 0)
	if moved := records[len(records)-1].Stepped(); moved == nil || moved.Step != "size-question" {
		t.Errorf("the call left %+v, want a move to size-question", records[len(records)-1])
	}
}

// crew checks origin against branches it fetches into a namespace of its own,
// so the clone's remote-tracking refs stay as its config has them: here one
// that a fetch of origin's branches with --prune would delete.
func TestCheckingOriginLeavesTheClonesRemoteRefs(t *testing.T) {
	f := newTestCrew(t, "git")
	wt := gitRepo{t, f.taskAt(t, worker.Observing{}).Worktree()}
	wt.git("update-ref", "refs/remotes/origin/pr/1", "HEAD")
	if err := onOrigin(wt.repo, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := git(wt.repo, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/pr/1"); err != nil {
		t.Error("checking origin deleted the clone's refs/remotes/origin/pr/1")
	}
}

// A spike's own commits stay off origin. The driver can't run a spike's step
// yet, so this checks its return as the driver will.
func TestASpikesCommitsNeedntBeOnOrigin(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Trying{})
	gitRepo{t, task.Worktree()}.commit("tried")
	read := readAs(func(r worker.Concluded) stepMove { return stepMove{"Concluded", worker.Trying{}.Concluded(r)} })
	ret := agent.Return{Result: json.RawMessage(`{"result":{"conclusion":"yes"}}`)}
	if _, err := (driver{Crew: f.Crew, task: task}).check(worker.Trying{}, ret, read); err != nil {
		t.Errorf("crew refuses a spike's return: %v", err)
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

// The driver goes no further than the change it can't commit: the call it was
// to start, or the move it was to make.
func TestDriverStopsWhenItCantCommit(t *testing.T) {
	refused := uncommittable["git refuses the commit"]
	for name, c := range map[string]struct {
		duringTheCall bool
		says          string
	}{
		"a call": {false, "no call started for " + testTask + "'s step observing, since crew couldn't record it: "},
		"a move": {true, "but crew couldn't record the move from observing: "},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.taskAt(t, worker.Observing{})
			a := watched(t, agenttest.Returns(foundOne))
			if c.duringTheCall {
				a.during = func() { refused.breaks(t, f) }
			} else {
				refused.breaks(t, f)
			}
			if err := f.driveWith(task, a); err == nil || !strings.HasSuffix(err.Error(), c.says+refused.why) {
				t.Errorf("the driver says %v, want it to end %s", err, c.says+refused.why)
			}
			if started := len(a.started) > 0; started != c.duringTheCall {
				t.Errorf("the driver started a call: %v, want %v", started, c.duringTheCall)
			}
		})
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
