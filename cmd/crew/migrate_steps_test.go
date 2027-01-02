package main

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// An oldTask is a task as crew left it before the worker state machine ran any.
type oldTask struct {
	fields []string     // its front matter
	did    []oldCommand // what its records say happened, oldest first
}

// An oldCommand is the records that one crew command wrote.
type oldCommand struct {
	by   string
	what []Payload
}

var (
	dispatched = oldCommand{"crew dispatch", []Payload{&StatusChanged{To: Working}}}
	handedOff  = oldCommand{"crew hand-over", []Payload{&StatusChanged{To: PROpen}}}
	// A followup with review rounds changes the status, and one with a note alone,
	// or with a round for a worker that's still on others, doesn't.
	roundsSent     = oldCommand{"crew feedback", []Payload{&StatusChanged{To: AddressingFeedback}, &FollowedUp{}}}
	followed       = oldCommand{"crew followup", []Payload{&FollowedUp{}}}
	answerSent     = oldCommand{"crew followup", roundsSent.what}
	resumedWorking = oldCommand{"crew followup", []Payload{&StatusChanged{To: Working}, &FollowedUp{}}}
	waits          = oldCommand{"crew set", []Payload{&StatusChanged{To: NeedsInput}}}
)

func round(n int, r Round) oldCommand {
	r.Number, r.PR = n, "7"
	return oldCommand{"crew feedback", []Payload{&r}}
}

func commentsRound(n int) oldCommand {
	return round(n, Round{Comments: []UserComment{convo(fmt.Sprint(n), fmt.Sprintf("Comment %d.", n))}})
}

func redRound(n int) oldCommand {
	return round(n, Round{RedCI: RedCI{Head: "abc1234", Checks: []string{"test"}}})
}

func baseRound(n int) oldCommand {
	return round(n, Round{Conflict: BaseConflict{Base: "main", At: "def5678"}})
}

func reviewRound(n int) oldCommand { return round(n, Round{ReviewRequests: []string{"crew review"}}) }

// askedAs asks a question of this kind.
func askedAs(text string, kind QuestionKind) oldCommand {
	asker := "worker"
	if kind == QuestionCollaborator {
		asker = "@sam"
	}
	return oldCommand{"crew ask", []Payload{&Question{Kind: kind, Asker: asker, For: "user", Text: text}}}
}

func asksUser(text string) oldCommand { return askedAs(text, QuestionWorker) }

func userAnswers(text string) oldCommand {
	return oldCommand{"crew answer", []Payload{&Answered{Question: text, Text: "Yes to " + text}}}
}

// write writes the task as id in project p.
func (o oldTask) write(t *testing.T, c *Crew, id string) Task {
	t.Helper()
	task := reportTask(t, c, "p", id, false, append([]string{"project: p", "base: main", "branch: claude/" + id}, o.fields...)...)
	o.record(t, task)
	return task
}

// record writes what the old task did as task's records, each command a minute after
// the one before. An answer's Question is the text of the question it's to.
func (o oldTask) record(t *testing.T, task Task) {
	t.Helper()
	ids := map[string]string{}
	at := time.Now().Add(-24 * time.Hour).Truncate(time.Second)
	var records []Record
	for _, d := range o.did {
		at = at.Add(time.Minute)
		for _, what := range d.what {
			r := newRecord(d.by, records)
			r.At = at
			if a, ok := what.(*Answered); ok {
				what = &Answered{Question: ids[a.Question], Text: a.Text}
			}
			r.Payload = what
			if q := r.Question(); q != nil {
				ids[q.Text] = r.ID
			}
			records = append(records, r)
		}
	}
	if len(records) > 0 {
		if err := task.AddRecords(records...); err != nil {
			t.Fatal(err)
		}
	}
}

// beforeSteps sets project p's ledger to the format before tasks had steps.
func beforeSteps(t *testing.T, c *Crew) {
	t.Helper()
	writeFile(t, c, "12\n", "projects", "p", "ledger-format")
}

// stepsOf are the task's stepped records, a line each: the move, the step, the round
// it names, and for a task that waits, its question and the step it goes on to.
func stepsOf(t *testing.T, task Task) []string {
	t.Helper()
	records, err := task.readRecords()
	if err != nil {
		t.Fatal(err)
	}
	lines := []string{}
	for _, r := range steppedInOrder(records) {
		s := r.Stepped()
		line := s.Move + " " + s.Step
		if s.Round != 0 {
			line += fmt.Sprintf(" round %d", s.Round)
		}
		step, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		if b, ok := step.(worker.Blocked); ok {
			asked := slices.IndexFunc(records, func(r Record) bool { return r.ID == b.Question })
			line += fmt.Sprintf(" on %q then %s", records[asked].Question().Text, b.Then.Name())
		}
		lines = append(lines, line)
	}
	return lines
}

// Each task gets the steps that bring it to where its work was, and the status the last
// of them gives it. That includes which of its rounds it still has to take up, and
// each question it still has to hear the answer of.
func TestMigrateStepsPutsEachTaskWhereItsWorkWas(t *testing.T) {
	t.Parallel()
	const (
		pr    = "pr: " + testPR
		spike = "kind: spike"
	)
	sent := func(n int) string { return fmt.Sprintf("last_round_sent: %d", n) }
	for name, c := range map[string]struct {
		oldTask
		steps  []string
		status Status // the zero one for a task that gets no step
	}{
		"draft":     {oldTask{fields: []string{"status: draft"}}, nil, ""},
		"ready":     {oldTask{fields: []string{"status: ready"}}, nil, ""},
		"merged":    {oldTask{[]string{"status: merged", pr}, []oldCommand{dispatched, handedOff}}, nil, ""},
		"abandoned": {oldTask{[]string{"status: abandoned"}, []oldCommand{dispatched}}, nil, ""},
		"a dismissed spike": {oldTask{[]string{"status: done", spike}, []oldCommand{dispatched, {"crew dismiss", []Payload{&Dismissed{}}}}},
			nil, ""},

		"a done spike": {oldTask{[]string{"status: done", spike}, []oldCommand{dispatched}},
			[]string{"migrate with-reader"}, Reported},
		"working":                {oldTask{[]string{"status: working"}, []oldCommand{dispatched}}, []string{"migrate implementing"}, Working},
		"working, a spike":       {oldTask{[]string{"status: working", spike}, []oldCommand{dispatched}}, []string{"migrate trying"}, Working},
		"working, its PR open":   {oldTask{[]string{"status: working", pr}, []oldCommand{dispatched}}, []string{"migrate handing-over"}, Working},
		"working, but it asked":  {oldTask{[]string{"status: working"}, []oldCommand{dispatched, asksUser("A?")}}, []string{"migrate implementing", `migrate blocked on "A?" then implementing`}, NeedsInput},
		"working, a restack":     {oldTask{[]string{"status: working", pr, sent(1)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, resumedWorking}}, []string{"migrate with-user round 1"}, PROpen},
		"working, a lead's note": {oldTask{[]string{"status: working", pr}, []oldCommand{dispatched, handedOff, resumedWorking}}, []string{"migrate with-user"}, PROpen},
		"a question about a lead's note": {
			oldTask{[]string{"status: needs-input", pr}, []oldCommand{dispatched, handedOff, resumedWorking, asksUser("A?"), waits}},
			[]string{"migrate with-user", "migrate answering", `migrate blocked on "A?" then answering`}, NeedsInput},
		"working, a restack after two rounds sent together": {
			oldTask{[]string{"status: working", pr, sent(2)}, []oldCommand{dispatched, handedOff, commentsRound(1), redRound(2), roundsSent, handedOff, resumedWorking}},
			[]string{"migrate with-user round 2"}, PROpen},
		"a question on a restack after two rounds sent together": {
			oldTask{[]string{"status: needs-input", pr, sent(2)}, []oldCommand{dispatched, handedOff, commentsRound(1), redRound(2), roundsSent, handedOff, resumedWorking, asksUser("A?"), waits}},
			[]string{"migrate with-user round 2", "migrate answering", `migrate blocked on "A?" then answering`}, NeedsInput},
		// The worker set working by hand once its question was answered.
		"working, in a round whose question was answered": {
			oldTask{[]string{"status: working", pr, sent(1)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, asksUser("A?"), waits, userAnswers("A?"), {"crew set", []Payload{&StatusChanged{To: Working}}}}},
			[]string{"migrate with-user"}, PROpen},

		"needs-input": {oldTask{[]string{"status: needs-input"}, []oldCommand{dispatched, asksUser("A?"), waits}},
			[]string{"migrate implementing", `migrate blocked on "A?" then implementing`}, NeedsInput},
		"needs-input, its PR open": {oldTask{[]string{"status: needs-input", pr}, []oldCommand{dispatched, asksUser("A?"), waits}},
			[]string{"migrate implementing", `migrate blocked on "A?" then implementing`}, NeedsInput},
		"needs-input, a spike": {oldTask{[]string{"status: needs-input", spike}, []oldCommand{dispatched, asksUser("A?"), waits}},
			[]string{"migrate trying", `migrate blocked on "A?" then trying`}, NeedsInput},
		"a split proposal": {oldTask{[]string{"status: needs-input"}, []oldCommand{dispatched, askedAs("Split it?", QuestionSplit), waits}},
			[]string{"migrate implementing", `migrate blocked on "Split it?" then implementing`}, NeedsInput},
		"two open questions": {oldTask{[]string{"status: needs-input"}, []oldCommand{dispatched, asksUser("A?"), asksUser("B?"), waits}},
			[]string{"migrate implementing", `migrate blocked on "A?" then implementing`, `migrate blocked on "B?" then implementing`}, NeedsInput},
		"the later of two answered": {oldTask{[]string{"status: needs-input"}, []oldCommand{dispatched, asksUser("A?"), asksUser("B?"), waits, userAnswers("B?")}},
			[]string{"migrate implementing", `migrate blocked on "B?" then implementing`, `migrate blocked on "A?" then implementing`}, NeedsInput},
		"every question answered": {oldTask{[]string{"status: needs-input"}, []oldCommand{dispatched, asksUser("A?"), waits, userAnswers("A?")}},
			[]string{"migrate implementing", `migrate blocked on "A?" then implementing`, "Answered implementing"}, Working},
		"an answer a session was sent": {
			oldTask{[]string{"status: needs-input"}, []oldCommand{dispatched, asksUser("A?"), waits, userAnswers("A?"), resumedWorking, asksUser("B?"), waits}},
			[]string{"migrate implementing", `migrate blocked on "B?" then implementing`}, NeedsInput},
		"a collaborator's comment": {
			oldTask{[]string{"status: working"}, []oldCommand{dispatched, askedAs("Why?", QuestionCollaborator)}},
			[]string{"migrate implementing"}, Working},

		"pr-open": {oldTask{[]string{"status: pr-open", pr, sent(1)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff}},
			[]string{"migrate with-user round 1"}, PROpen},
		"pr-open, no change of status on record": {oldTask{[]string{"status: pr-open", pr}, nil}, []string{"migrate with-user"}, PROpen},
		"pr-open, a round unsent": {
			oldTask{[]string{"status: pr-open", pr, sent(1)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2)}},
			[]string{"migrate with-user round 1"}, PROpen},
		"pr-open, marked for a question": {
			oldTask{[]string{"status: needs-input", pr}, []oldCommand{dispatched, handedOff, askedAs("Why?", QuestionCollaborator), {"crew tick", waits.what}}},
			[]string{"migrate with-user"}, PROpen},
		"pr-open, marked for one since answered": {
			oldTask{[]string{"status: needs-input", pr}, []oldCommand{dispatched, handedOff, asksUser("A?"), {"crew tick", waits.what}, userAnswers("A?")}},
			[]string{"migrate with-user"}, PROpen},

		"a round of comments": {oldTask{[]string{"status: addressing-feedback", pr, sent(1)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent}},
			[]string{"migrate with-user"}, PROpen},
		"a later round": {
			oldTask{[]string{"status: addressing-feedback", pr, sent(2)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2), roundsSent}},
			[]string{"migrate with-user round 1"}, PROpen},
		"a round, and one unsent": {
			oldTask{[]string{"status: addressing-feedback", pr, sent(2)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2), roundsSent, commentsRound(3)}},
			[]string{"migrate with-user round 1"}, PROpen},
		"rounds sent together": {
			oldTask{[]string{"status: addressing-feedback", pr, sent(3)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2), redRound(3), roundsSent}},
			[]string{"migrate with-user round 1"}, PROpen},
		"rounds sent in two followups": {
			oldTask{[]string{"status: addressing-feedback", pr, sent(3)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2), roundsSent, commentsRound(3), followed}},
			[]string{"migrate with-user round 1"}, PROpen},
		"a note after its rounds": {
			oldTask{[]string{"status: addressing-feedback", pr, sent(3)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2), commentsRound(3), roundsSent, followed}},
			[]string{"migrate with-user round 1"}, PROpen},
		// The note that answers a round's question sends no new round.
		"a note after a round's question": {
			oldTask{[]string{"status: addressing-feedback", pr, sent(2)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, asksUser("A?"), waits, userAnswers("A?"), answerSent, handedOff, commentsRound(2), roundsSent}},
			[]string{"migrate with-user round 1"}, PROpen},
		// Round 2 came as round 1 was being sent. Its record is before the followup's,
		// but the worker had only round 1 when it handed over.
		"a round as another was sent": {
			oldTask{[]string{"status: addressing-feedback", pr, sent(2)}, []oldCommand{dispatched, handedOff, commentsRound(1), commentsRound(2), roundsSent, handedOff, roundsSent}},
			[]string{"migrate with-user round 1"}, PROpen},

		"a question in a round of comments": {
			oldTask{[]string{"status: needs-input", pr, sent(2)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2), roundsSent, asksUser("A?"), waits}},
			[]string{"migrate with-user round 1", "migrate answering round 2", `migrate blocked on "A?" then answering`}, NeedsInput},
		"a question in a round, answered": {
			oldTask{[]string{"status: needs-input", pr, sent(1)}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, asksUser("A?"), waits, userAnswers("A?")}},
			[]string{"migrate with-user", "migrate answering round 1", `migrate blocked on "A?" then answering`, "Answered answering"}, AddressingFeedback},
		"a question about red CI": {
			oldTask{[]string{"status: needs-input", pr, sent(1)}, []oldCommand{dispatched, handedOff, redRound(1), roundsSent, asksUser("A?"), waits}},
			[]string{"migrate with-user", "migrate fixing-ci round 1", `migrate blocked on "A?" then fixing-ci`}, NeedsInput},
		// With no clone to find the conflict's commits in, the answer goes to a call of
		// its own, and the conflict's round stays to be taken up.
		"a question about a conflict, with no clone": {
			oldTask{[]string{"status: needs-input", pr, sent(1)}, []oldCommand{dispatched, handedOff, baseRound(1), roundsSent, asksUser("A?"), waits}},
			[]string{"migrate with-user", "migrate answering", `migrate blocked on "A?" then answering`}, NeedsInput},
		"a question in a requested review": {
			oldTask{[]string{"status: needs-input", pr, sent(1)}, []oldCommand{dispatched, handedOff, reviewRound(1), roundsSent, asksUser("A?"), waits}},
			[]string{"migrate with-user", "migrate answering", `migrate blocked on "A?" then answering`}, NeedsInput},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := c.write(t, f.Crew, "001-a")
			beforeSteps(t, f.Crew)
			if err := f.migrateProjectSteps("p"); err != nil {
				t.Fatal(err)
			}
			if got := stepsOf(t, task); !slices.Equal(got, c.steps) {
				t.Errorf("the task's steps are\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.steps, "\n"))
			}
			if err := writeLedgerFormat(task.projectDir()); err != nil {
				t.Fatal(err)
			}
			got := task.stepStatus()
			if driven := c.status != ""; got.driven != driven || got.status != c.status || got.err != nil {
				t.Errorf("the task's status is %q (driven %v, %v), want %q (driven %v)", got.status, got.driven, got.err, c.status, driven)
			}
		})
	}
}

// Every round an addressing-feedback task was sent since its hand-over is there for the
// step that takes up its kind.
func TestMigrateStepsLeavesEachKindOfRoundToItsStep(t *testing.T) {
	for _, c := range []struct {
		round oldCommand
		step  worker.Step
	}{
		{commentsRound(2), worker.Answering{}},
		{redRound(2), worker.FixingCI{}},
		{baseRound(2), worker.MergingBase{}},
		{reviewRound(2), worker.Reviewing{}},
	} {
		t.Run(c.step.Name(), func(t *testing.T) {
			f := newTestCrew(t, "git")
			old := oldTask{[]string{"status: addressing-feedback", "pr: " + testPR, "last_round_sent: 2"},
				[]oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, c.round, roundsSent}}
			task := old.write(t, f.Crew, "001-a")
			if err := f.migrateProjectSteps("p"); err != nil {
				t.Fatal(err)
			}
			for _, step := range []worker.Step{worker.Answering{}, worker.FixingCI{}, worker.MergingBase{}, worker.Reviewing{}} {
				want := 0
				if step == c.step {
					want = 2
				}
				if got := lastPending(recordsAfter(t, task, 0), step); got != want {
					t.Errorf("the last round left for %s is %d, want %d", step.Name(), got, want)
				}
			}
		})
	}
}

// someOldTasks writes a ledger with tasks that M1 moves in different ways, and a
// goal, each with every key it retires. The first three were at work after their
// hand-over.
func someOldTasks(t *testing.T) (*roundsHistory, []Task) {
	t.Helper()
	h := &roundsHistory{testCrew: newTestCrew(t, "git")}
	keys := []string{"worker_job: w1", "worker_session: s1", "restack_sent: abc", "retarget_sent: main", "last_round_sent: 1", "interrupted: yes", "pr: " + testPR}
	var tasks []Task
	for i, o := range []oldTask{
		{[]string{"status: addressing-feedback"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent}},
		{[]string{"status: needs-input"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, asksUser("A?"), asksUser("B?"), waits, userAnswers("A?"), userAnswers("B?")}},
		{[]string{"status: working"}, []oldCommand{dispatched, handedOff, resumedWorking}},
		{[]string{"status: draft"}, nil},
		{[]string{"status: merged"}, []oldCommand{dispatched, handedOff}},
	} {
		o.fields = append(o.fields, keys...)
		tasks = append(tasks, o.write(t, h.Crew, fmt.Sprintf("00%d-a", i+1)))
	}
	writeFile(t, h.Crew, "---\nid: 001-g\nstatus: active\ninterrupted: yes\nlead_job: g1\n---\n# G\n", "projects", "p", "goals", "001-g.md")
	beforeSteps(t, h.Crew)
	return h, tasks
}

const (
	putOnSteps  = "p: put 3 task(s) on the step their work was at\n"
	stoppedOnce = "p: an earlier crew migrate was stopped partway, so it may have told you of some of these already\n"
	notesToSend = "p: at work after their hand-over, and perhaps on a note from their lead: 001-a, 002-a, 003-a. crew goes on with a restack or a review round by itself, but doesn't send a note again. " +
		"A note crew followup sent is in the task's Log (crew show <task>), but one sent with SendMessage or typed in its session isn't. Send any that came since its hand-over again: crew followup <task> --note \"…\"\n"
)

// A task is named as one that may have lost a note only when it was at work after a
// hand-over.
func TestMigrateStepsNamesATaskThatMayHaveLostANote(t *testing.T) {
	for name, c := range map[string]struct {
		oldTask
		want bool
	}{
		"working before its hand-over":      {oldTask{[]string{"status: working"}, []oldCommand{dispatched}}, false},
		"working after it":                  {oldTask{[]string{"status: working"}, []oldCommand{dispatched, handedOff, resumedWorking}}, true},
		"on a round":                        {oldTask{[]string{"status: addressing-feedback"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent}}, true},
		"handed over again after its round": {oldTask{[]string{"status: pr-open"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			c.fields = append(c.fields, "pr: "+testPR)
			task := c.write(t, f.Crew, "001-a")
			for _, run := range []string{"first", "second"} { // a second may have to say it again
				did, err := f.migrateTaskSteps(task)
				if err != nil {
					t.Fatal(err)
				}
				if did.noteMayBeLost != c.want {
					t.Errorf("the %s run has noteMayBeLost %t, want %t", run, did.noteMayBeLost, c.want)
				}
			}
		})
	}
}

// crew migrate drops the keys the steps retire from every task file, whatever its
// status, and from no goal's. It names the tasks whose note may be lost. Doing it
// again changes nothing.
func TestMigrateStepsDropsTheRetiredKeysOnce(t *testing.T) {
	h, tasks := someOldTasks(t)
	goal := h.path("projects", "p", "goals", "001-g.md")
	goalWas, err := os.ReadFile(goal)
	if err != nil {
		t.Fatal(err)
	}
	if said := h.mustRun(t, "migrate"); !strings.Contains(said, putOnSteps+notesToSend) {
		t.Errorf("crew migrate said\n%s\nwant in it\n%s", said, putOnSteps+notesToSend)
	}
	for _, task := range tasks {
		text, err := os.ReadFile(task.Path)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"worker_job", "restack_sent", "retarget_sent", "last_round_sent", "interrupted"} {
			if strings.Contains(string(text), "\n"+key+":") {
				t.Errorf("%s still has %s", task.ID(), key)
			}
		}
		if task.Get("worker_session") != "s1" || task.PR() != testPR {
			t.Errorf("%s lost a key it keeps:\n%s", task.ID(), text)
		}
	}
	if is, _ := os.ReadFile(goal); string(is) != string(goalWas) {
		t.Errorf("the goal's file is now\n%s", is)
	}

	whole := treeSnapshot(t, h.path("projects"))
	if err := h.migrateProjectSteps("p"); err != nil {
		t.Fatal(err)
	}
	if again := treeSnapshot(t, h.path("projects")); again != whole {
		t.Errorf("a second run changed the ledger's files from\n%s\nto\n%s", whole, again)
	}
}

// The job crew migrate drops can be all that names the old worker, when it was slow to
// report its session at its launch. So its session is recorded first, or, when crew can't
// list the sessions, the job is kept for the next run.
func TestMigrateStepsRecordsTheSessionOfTheJobItDrops(t *testing.T) {
	for name, c := range map[string]struct{ recorded, want string }{
		"none on record":     {"", "w1-session"},
		"another on record":  {"s1", "w1-session"},
		"the job's, already": {"w1-other", "w1-other"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.listsOldSession("working", true)
			task := oldTask{[]string{"status: working", "worker_job: w1", "worker_session: " + c.recorded}, []oldCommand{dispatched}}.write(t, f.Crew, "001-a")
			if _, err := f.migrateTaskSteps(task); err != nil {
				t.Fatal(err)
			}
			if got := task.Get("worker_session"); got != c.want || task.Get("worker_job") != "" {
				t.Errorf("the task has session %q and job %q, want session %q and no job", got, task.Get("worker_job"), c.want)
			}
		})
	}
	for name, c := range map[string]struct {
		set  func(*fakeClaude)
		want string
	}{
		"the listing fails":             {func(f *fakeClaude) { f.ListingFails = true }, "crew can't tell which session job w1 runs: "},
		"it has reported no session":    {func(f *fakeClaude) { f.Jobs[0].SessionID = "" }, "job w1 is running but hasn't reported its session, "},
		"it has reported a passing one": {func(f *fakeClaude) { f.Jobs[0].SessionID = "x1-session" }, "job w1 is running but hasn't reported its session, "},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.listsOldSession("working", true)
			c.set(&f.fakes.claude)
			task := oldTask{[]string{"status: working", "worker_job: w1", "worker_session: "}, []oldCommand{dispatched}}.write(t, f.Crew, "001-a")
			if _, err := f.migrateTaskSteps(task); err == nil || !strings.HasPrefix(err.Error(), c.want) {
				t.Errorf("crew migrate said %v, want %q", err, c.want)
			}
			if task.Get("worker_job") != "w1" {
				t.Error("the task lost its job")
			}
		})
	}
	t.Run("it exited with no session", func(t *testing.T) {
		f := newTestCrew(t, "git")
		f.listsOldSession("failed", false)
		f.fakes.claude.Jobs[0].SessionID = ""
		task := oldTask{[]string{"status: working", "worker_job: w1", "worker_session: "}, []oldCommand{dispatched}}.write(t, f.Crew, "001-a")
		if _, err := f.migrateTaskSteps(task); err != nil || task.Get("worker_job") != "" {
			t.Errorf("crew migrate said %v and left job %q, want the job dropped", err, task.Get("worker_job"))
		}
	})
}

// A crew migrate stopped at any of its writes, then run again, leaves the steps, the
// files and the output of one that wasn't stopped. When the first may have named the
// tasks whose note could be lost, the second says that it was stopped.
func TestMigrateStepsAfterARunCutShort(t *testing.T) {
	type result struct {
		steps []string
		files []string
	}
	left := func(t *testing.T, tasks []Task) (r result) {
		for _, task := range tasks {
			text, err := os.ReadFile(task.Path)
			if err != nil {
				t.Fatal(err)
			}
			r.steps, r.files = append(r.steps, strings.Join(stepsOf(t, task), "; ")), append(r.files, string(text))
		}
		return r
	}
	h, tasks := someOldTasks(t)
	_, writes := h.stopAt(t, 0, "migrate")
	whole := left(t, tasks)
	// Three tasks' steps, five tasks' keys, and the format.
	if writes != 9 {
		t.Fatalf("a whole run made %d writes, want 9", writes)
	}
	for write := 1; write <= writes; write++ {
		t.Run(fmt.Sprintf("stopped at write %d of %d", write, writes), func(t *testing.T) {
			h, tasks := someOldTasks(t)
			if err, _ := h.stopAt(t, write, "migrate"); err == nil {
				t.Fatal("crew migrate didn't say it stopped")
			}
			want := putOnSteps
			if write > 1 { // the first run put a task on its steps
				want += stoppedOnce
			}
			want += notesToSend
			if said := h.mustRun(t, "migrate"); !strings.Contains(said, want) {
				t.Errorf("the second run said\n%s\nwant in it\n%s", said, want)
			}
			got := left(t, tasks)
			if !slices.Equal(got.steps, whole.steps) {
				t.Errorf("the tasks' steps are\n%s\nwant\n%s", strings.Join(got.steps, "\n"), strings.Join(whole.steps, "\n"))
			}
			if !slices.Equal(got.files, whole.files) {
				t.Errorf("the tasks' files are\n%s\nwant\n%s", strings.Join(got.files, "\n"), strings.Join(whole.files, "\n"))
			}
		})
	}
}
