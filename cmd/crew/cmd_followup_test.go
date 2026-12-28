package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// crew followup hands the note to the task's driver, and --now asks for it at once.
func TestFollowupHandsTheNoteToTheDriver(t *testing.T) {
	step := worker.Implementing{}
	for flag, says := range map[string]string{
		"":      "the note waits for the next call of 001-task's worker: the task is stopped",
		"--now": "001-task is released, and goes on at implementing, with the note",
	} {
		t.Run(flag, func(t *testing.T) {
			f := newTestCrew(t, "git")
			recordSteps(t)
			task := f.taskAt(t, worker.Stop(step))
			args := []string{"followup", testTask, "--note", testNote}
			if flag != "" {
				args = append(args, flag)
			}
			wantSaid(t, crewPrints(t, f.Crew, args...), says)
			if ids := waitingNotes(recordsAfter(t, task, 0)); len(ids) != 1 {
				t.Errorf("%d notes wait for the worker's call, want 1", len(ids))
			}
		})
	}
}

// What crew followup did without a note, or with --fresh, crew does by itself.
func TestFollowupSaysWhatSendsRoundsAndStartsFreshSessions(t *testing.T) {
	for want, args := range map[string][]string{
		"crew followup only sends a note: crew tick sends a task's review rounds":            {testTask},
		"crew chooses when a worker starts a fresh session, so crew followup has no --fresh": {testTask, "--fresh", "--note", testNote},
		"usage: crew followup TASK [--now] --note TEXT":                                      {testTask, "--note", "Use", "the", "flag."},
	} {
		f := newTestCrew(t, "git")
		refuses(t, f, f.taskAt(t, worker.WithUser{}), want, append([]string{"followup"}, args...)...)
	}
}

// workers has claude agents list w1 alone, in state, with its process open or
// not.
func (f testCrew) workers(state string, open bool) {
	w := fakeJob{ID: "w1", State: state, SessionID: "w1-session", Open: open}
	if open {
		w.Status = "busy"
	}
	f.fakes.claude.Jobs = []fakeJob{w}
}

// claudeSays has every claude launch print out alone and exit with code.
func (f testCrew) claudeSays(out string, code int) {
	f.fakes.claude.LaunchSays, f.fakes.claude.LaunchExit = out, code
}

// lastLaunch is the arguments of claude's last launch.
func (f testCrew) lastLaunch(t *testing.T) []string {
	t.Helper()
	ls := f.fakes.claude.Launches
	if len(ls) == 0 {
		t.Fatal("claude launched nothing")
	}
	return ls[len(ls)-1]
}

// lastPrompt is the prompt of claude's last launch.
func (f testCrew) lastPrompt(t *testing.T) string {
	t.Helper()
	l := f.lastLaunch(t)
	return l[len(l)-1]
}

// resumable records the task's worker as one followup would resume: started by
// the launcher followup builds now.
func (f testCrew) resumable(t *testing.T, task Task) {
	t.Helper()
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	start, err := f.launchWorker(p, task.Model(), task.Effort())
	if err != nil {
		t.Fatal(err)
	}
	if err := task.Set("worker_fingerprint", start.fingerprint); err != nil {
		t.Fatal(err)
	}
}

// followupInProcess runs followup as code inside a long-lived crew process
// does, and fails the test if it writes to the process's stdout or stderr, or
// leaves the ledger lock held when it returns.
func (f testCrew) followupInProcess(t *testing.T, task Task, with followupWith) (followupSent, []string, error) {
	t.Helper()
	said := watchTerminal(t)
	sent, warnings, err := runInProcess(f.Crew, func(op *Crew) (followupSent, error) { return op.followup(task, "crew followup", with) })
	if out := said(); out != "" {
		t.Errorf("followup wrote to the terminal:\n%s", out)
	}
	lock, lockErr := flock(f.path(".crew.lock"), 0, time.Sleep)
	if lockErr != nil {
		t.Errorf("the ledger lock is still held after followup returned: %v", lockErr)
	} else {
		lock.Close()
	}
	return sent, warnings, err
}

// watchTerminal swaps the process's stdout and stderr for a pipe until the
// function it returns is called, which gives back what was written to either.
func watchTerminal(t *testing.T) func() string {
	t.Helper()
	stdout, stderr := os.Stdout, os.Stderr
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout, os.Stderr = w, w
	read := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		read <- string(b)
	}()
	return func() string {
		os.Stdout, os.Stderr = stdout, stderr
		w.Close()
		defer r.Close()
		return <-read
	}
}

// refused fails the test unless err is a refusal: an error with a reason, not
// one of the outcomes that are neither sent nor refused.
func refused(t *testing.T, err error) {
	t.Helper()
	switch {
	case err == nil:
		t.Fatal("followup sent the note")
	case errors.As(err, new(unrecordedSession)), errors.As(err, new(worktreeError)):
		t.Fatalf("followup ended in %T, want a refusal: %v", err, err)
	case strings.TrimSpace(err.Error()) == "":
		t.Fatal("followup refused without a reason")
	}
}

func lastLog(task Task) string {
	es := task.LogEntries()
	if len(es) == 0 {
		return ""
	}
	return es[len(es)-1].msg
}

func TestFollowupSendsANote(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t)
	if err := f.noteRefusal(task); err != nil {
		t.Errorf("asked first, followup would refuse a note: %v", err)
	}
	sent, warnings, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	if err != nil {
		t.Fatalf("followup refused: %v", err)
	}
	if got := lastLog(task); !strings.HasPrefix(got, "followup (fresh") || !strings.HasSuffix(got, "— note: carry on") {
		t.Errorf("the Log says %q, want a fresh followup with the note", got)
	}
	if task.WorkerJob() == "w1" || task.WorkerJob() == "" {
		t.Errorf("worker_job is %q, want the fresh worker's", task.WorkerJob())
	}
	want := followupSent{job: task.WorkerJob(), mode: "fresh: its instructions or settings changed"}
	if sent != want || len(warnings) != 0 {
		t.Errorf("followup sent %+v with warnings %q, want %+v and none", sent, warnings, want)
	}
}

// A worker whose session won't resume gets a fresh one, and followup's caller
// hears why.
func TestFollowupSendsANoteWithWarnings(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t)
	f.resumable(t, task)
	f.fakes.claude.FailResume = true
	sent, warnings, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	if err != nil {
		t.Fatalf("followup refused: %v", err)
	}
	if sent.mode != "fresh" || sent.job != task.WorkerJob() {
		t.Errorf("followup sent %+v, want a fresh worker, %s", sent, task.WorkerJob())
	}
	want := "couldn't resume session w1-session, so crew tried a fresh one instead; claude said:\nError: session not found"
	if len(warnings) != 1 || warnings[0] != want {
		t.Errorf("followup warned %q, want %q", warnings, want)
	}
}

// A second followup from the same process finds the ledger lock free, as do
// other crew commands.
func TestFollowupTwiceInOneProcess(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	for _, note := range []string{"first", "second"} {
		f.workers("done", false)
		if _, _, err := f.followupInProcess(t, task, followupWith{note: note}); err != nil {
			t.Fatalf("followup with the %s note refused: %v", note, err)
		}
		if got := lastLog(task); !strings.HasSuffix(got, "— note: "+note) {
			t.Errorf("the Log says %q, want the %s note", got, note)
		}
	}
}

// A long-lived process outlives a change to crew.env, so each in-process
// followup reads it again, as a crew followup process would.
func TestFollowupReadsCrewEnvEachTime(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.workers("done", false)
	if _, _, err := f.followupInProcess(t, task, followupWith{note: "first"}); err != nil {
		t.Fatalf("the first followup refused: %v", err)
	}
	writeFile(t, f.Crew, "not a setting\n", "config", "crew.env")
	f.workers("done", false)
	_, _, err := f.followupInProcess(t, task, followupWith{note: "second"})
	if err == nil || !strings.Contains(err.Error(), "crew.env") {
		t.Errorf("followup after crew.env went bad gave %v, want crew.env's error", err)
	}
	if got := lastLog(task); !strings.HasSuffix(got, "— note: first") {
		t.Errorf("the Log says %q, want only the first note", got)
	}
}

func TestFollowupRefusesWithNothingNew(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t)
	_, _, err := f.followupInProcess(t, task, followupWith{})
	refused(t, err)
	if want := "nothing new for 001-task: no new review round (run 'crew feedback 001-task') and no --note"; err.Error() != want {
		t.Errorf("followup said %q, want %q", err, want)
	}
	if len(f.fakes.claude.Launches) != 0 {
		t.Errorf("claude launched %q, want nothing", f.fakes.claude.Launches)
	}
}

// A new review round resumes the worker's recorded session, and tells it
// whether to reply on the PR, as the project's REPLY_TO_THREADS says.
func TestFollowupResumesOnANewRound(t *testing.T) {
	for _, tc := range []struct{ replies, says string }{
		{"yes", "Reply to each GitHub comment in those rounds with `crew reply`."},
		{"no", "Don't reply to the comments on the PR: this project has REPLY_TO_THREADS off."},
	} {
		t.Run("REPLY_TO_THREADS="+tc.replies, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.setting(t, "REPLY_TO_THREADS="+tc.replies)
			f.workers("done", false)
			task := f.task(t, "review_rounds: 1")
			f.resumable(t, task)
			sent, warnings, err := f.followupInProcess(t, task, followupWith{})
			if err != nil {
				t.Fatalf("followup refused: %v", err)
			}
			if sent.mode != "resume" || len(warnings) != 0 {
				t.Errorf("followup sent %+v with warnings %q, want a resume and none", sent, warnings)
			}
			if got := f.lastLaunch(t); !slices.Equal(got[:3], []string{"--resume", "w1-session", "--bg"}) {
				t.Errorf("claude ran with %q, want a resume of w1-session", got)
			}
			if prompt := f.lastPrompt(t); !strings.Contains(prompt, "New review feedback is in round 1 under '## Review rounds'") || !strings.Contains(prompt, tc.says) {
				t.Errorf("the worker was sent %q, want round 1 and %q", prompt, tc.says)
			}
			if task.Status() != AddressingFeedback || task.Get("last_round_sent") != "1" {
				t.Errorf("the task is %s with last_round_sent %q, want addressing-feedback and 1", task.Status(), task.Get("last_round_sent"))
			}
		})
	}
}

// A note hands a task that waits on the user back to its worker, in the
// status it asked from.
func TestFollowupNoteHandsANeedsInputTaskBack(t *testing.T) {
	for _, askedIn := range []Status{Working, AddressingFeedback} {
		t.Run(string(askedIn), func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.workers("done", false)
			task := f.task(t, "status: pr-open")
			for _, s := range []Status{askedIn, NeedsInput} {
				if err := task.SetStatus(s, "crew set"); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := f.followupInProcess(t, task, followupWith{note: "over to you"}); err != nil {
				t.Fatalf("followup refused: %v", err)
			}
			if task.Status() != askedIn {
				t.Errorf("the task is %s, want %s", task.Status(), askedIn)
			}
		})
	}
}

// A fresh worker sent a review round starts from the rounds and the brief's
// bounds, and is led to the changes an earlier session left uncommitted.
func TestFollowupLeadsAFreshWorkerToUncommittedChanges(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t, "review_rounds: 1")
	if err := os.WriteFile(filepath.Join(f.worktree(), "wip.txt"), []byte("half done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sent, _, err := f.followupInProcess(t, task, followupWith{})
	if err != nil {
		t.Fatalf("followup refused: %v", err)
	}
	if !strings.HasPrefix(sent.mode, "fresh") {
		t.Errorf("followup sent %+v, want a fresh worker", sent)
	}
	prompt := f.lastPrompt(t)
	for _, want := range []string{
		"You are picking up review rounds on task 001-task in project p, which already has work on its branch.",
		"Start from the rounds named below and the task file's Goal, Acceptance criteria, Out of scope and Decisions",
		"crew show " + task.Path + " prints the file with its decisions.",
		"An earlier session left changes uncommitted in your worktree. Read git status and git diff before you act",
		"New input for task 001-task",
	} {
		i := strings.Index(prompt, want)
		if i < 0 {
			t.Fatalf("the worker was sent %q, want it to say %q", prompt, want)
		}
		prompt = prompt[i+len(want):]
	}
}

// Followup carries on as soon as a launched session has written its prompt. One
// that never does is slow, not failed: after 30 seconds followup records it and
// carries on. One that never even shows in claude agents is recorded as its job
// alone, with a warning.
func TestFollowupWaitsUpToThirtySecondsForALaunch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		never    func(*fakeClaude)
		waited   time.Duration
		session  string
		warnings []string
	}{
		{name: "not once it has its prompt", never: func(*fakeClaude) {}, session: "00000001-fake"},
		{name: "for its prompt", never: func(c *fakeClaude) { c.NeverPrompted = true }, waited: 30 * time.Second, session: "00000001-fake"},
		{name: "for its session", never: func(c *fakeClaude) { c.NeverListed = true }, waited: 30 * time.Second, warnings: []string{
			"job 00000001 hasn't reported its session after 30s, so crew can't confirm it started or record its session; check 'claude agents', then record its session as worker_session in "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.workers("done", false)
			task := f.task(t)
			tc.never(&f.fakes.claude)
			sent, warnings, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
			if err != nil {
				t.Fatalf("followup refused: %v", err)
			}
			if f.fakes.slept != tc.waited {
				t.Errorf("followup waited %v for the launch, want %v", f.fakes.slept, tc.waited)
			}
			if sent.job != "00000001" || task.WorkerJob() != "00000001" || task.Get("worker_session") != tc.session {
				t.Errorf("followup sent %+v and recorded job %q, session %q; want job 00000001, session %q", sent, task.WorkerJob(), task.Get("worker_session"), tc.session)
			}
			for i := range tc.warnings {
				tc.warnings[i] += task.Path
			}
			if !slices.Equal(warnings, tc.warnings) {
				t.Errorf("followup warned %q, want %q", warnings, tc.warnings)
			}
		})
	}
}

func TestFollowupRefusals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		setup  func(f testCrew)
		fields []string
		state  string
		open   bool
		want   string
	}{
		{name: "no worker", fields: []string{"worker_job: ", "worktree: "}, state: "done",
			want: "001-task has no worker yet; dispatch it first"},
		{name: "a busy worker", state: "working", open: true,
			want: "worker w1 is busy (working). Wait for it, answer it in your terminal with crew attach 001-task, or SendMessage crew-p-001-task a note"},
		{name: "a busy worker with a round waiting", fields: []string{"review_rounds: 2", "last_round_sent: 1"}, state: "working", open: true,
			want: "worker w1 is busy (working). 'crew followup 001-task' sends round 2 once it's free"},
		{name: "a finished task", fields: []string{"status: merged"}, state: "done",
			want: "001-task is merged; not resuming its worker"},
		{name: "a finished task whose worker is busy", fields: []string{"status: merged"}, state: "working", open: true,
			want: "001-task is merged; not resuming its worker"},
		{name: "a finished task in a paused project", fields: []string{"status: merged"}, state: "done",
			setup: func(f testCrew) { writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused") },
			want:  "001-task is merged; not resuming its worker"},
		{name: "a paused project", setup: func(f testCrew) { writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused") }, state: "done",
			want: "p is paused; 'crew resume --project p' lets its work go on"},
		{name: "a project not yet migrated, with a note that hands the task back", fields: []string{"status: needs-input"},
			setup: func(f testCrew) { os.Remove(ledgerFormatPath(f.path("projects", "p"))) }, state: "done",
			want: "not sending 001-task's worker anything, since crew can't tell which status it moves to: p's ledger isn't migrated to this crew's records yet: run crew migrate"},
		{name: "a project not yet migrated, with a round that moves the task to addressing-feedback", fields: []string{"status: pr-open", "review_rounds: 1"},
			setup: func(f testCrew) { os.Remove(ledgerFormatPath(f.path("projects", "p"))) }, state: "done",
			want: "not sending 001-task's worker anything, since crew can't record the status it moves to: p's ledger isn't migrated to this crew's records yet: run crew migrate"},
		{name: "a machine that doesn't run the crew", setup: func(f testCrew) { writeFile(t, f.Crew, "laptop\n", "host") }, state: "done",
			want: "crew runs on laptop; this machine can only read (crew host up --take moves it here)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			f.workers(tc.state, tc.open)
			task := f.task(t, tc.fields...)
			if tc.setup != nil {
				tc.setup(f)
			}
			before := contents(t, task.Doc)
			_, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
			refused(t, err)
			if err.Error() != tc.want {
				t.Errorf("followup said %q, want %q", err, tc.want)
			}
			if launches := len(f.fakes.claude.Launches); launches != 0 {
				t.Errorf("followup started %d worker(s), want none", launches)
			}
			if after := contents(t, task.Doc); after != before {
				t.Errorf("followup changed the task file to\n%s\nfrom\n%s", after, before)
			}
			if ask := f.noteRefusal(task); ask == nil || ask.Error() != err.Error() {
				t.Errorf("asked first, followup said %v, want %q", ask, err)
			}
		})
	}
}

// When claude agents can't list the sessions, crew can't tell whether the
// worker is busy, so followup sends neither a note nor a round, and says why.
func TestFollowupRefusesWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		for _, tc := range []struct {
			name   string
			fields []string
			with   followupWith
		}{
			{"a note", nil, followupWith{note: "carry on"}},
			{"a round", []string{"status: pr-open", "pr: https://github.com/o/r/pull/7", "review_rounds: 1"}, followupWith{}},
		} {
			t.Run(b.name+", "+tc.name, func(t *testing.T) {
				f := newTestCrew(t, "git")
				f.workers("done", false)
				task := f.task(t, tc.fields...)
				b.breaks(f.fakes)
				before := contents(t, task.Doc)

				_, _, err := f.followupInProcess(t, task, tc.with)
				if want := "not sending 001-task's worker anything, since crew can't tell whether it's busy: " + b.says; err == nil || err.Error() != want {
					t.Errorf("followup said %v, want %q", err, want)
				}
				f.sessionsLeftAlone(t)
				if after := contents(t, task.Doc); after != before {
					t.Errorf("followup changed the task file to\n%s\nfrom\n%s", after, before)
				}
				if ask := f.noteRefusal(task); ask == nil || err == nil || ask.Error() != err.Error() {
					t.Errorf("asked first, followup said %v, want %v", ask, err)
				}
			})
		}
	}
}

// Before crew migrate, a followup that leaves the status as it is has nothing
// to record, so it goes: a note to a task in its worker's turn, here. It
// can't count the task's rounds against MAX_REVIEW_ROUNDS, and says so rather
// than take the task for one with none.
func TestFollowupThatChangesNoStatusGoesBeforeMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t)
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	if err := f.noteRefusal(task); err != nil {
		t.Errorf("asked first, followup said %v, want it to send", err)
	}
	_, warnings, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	if err != nil {
		t.Fatalf("followup refused: %v", err)
	}
	want := "can't count " + testTask + "'s rounds of review against MAX_REVIEW_ROUNDS: p's ledger isn't migrated to this crew's records yet: run crew migrate"
	if !slices.Contains(warnings, want) {
		t.Errorf("followup warned %q, want %q among them", warnings, want)
	}
	if launches := len(f.fakes.claude.Launches); launches != 1 || task.Status() != Working {
		t.Errorf("followup started %d worker(s) and left the task %s, want one, and working", launches, task.Status())
	}
}

func TestFollowupWhenClaudeStartsNoSession(t *testing.T) {
	f := newTestCrew(t, "git")
	f.claudeSays("Error: out of credits", 1)
	task := f.task(t)
	_, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	refused(t, err)
	if want := "could not start a session; claude said:\nError: out of credits"; err.Error() != want {
		t.Errorf("followup said %q, want %q", err, want)
	}
	if task.WorkerJob() != "w1" {
		t.Errorf("worker_job is %q, want w1 still", task.WorkerJob())
	}
}

// When claude refuses the resume and then the fresh start, the warning about
// the resume mustn't say a session started.
func TestFollowupWhenClaudeResumesNothingAndStartsNoSession(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.resumable(t, task)
	f.claudeSays("Error: out of credits", 1)
	_, warnings, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	refused(t, err)
	if want := "could not start a session; claude said:\nError: out of credits"; err.Error() != want {
		t.Errorf("followup said %q, want %q", err, want)
	}
	want := []string{"couldn't resume session w1-session, so crew tried a fresh one instead; claude said:\nError: out of credits"}
	if !slices.Equal(warnings, want) {
		t.Errorf("followup warned %q, want %q", warnings, want)
	}
}

func TestFollowupWhenClaudeStartsASessionCrewCantRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	f.claudeSays("backgrounded · not/a/job · stub", 0)
	task := f.task(t)
	_, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	var unrecorded unrecordedSession
	if !errors.As(err, &unrecorded) || !strings.HasSuffix(unrecorded.why, "can't read its job ID from this output; find it in 'claude agents' and record it with 'crew set':\nbackgrounded · not/a/job · stub") {
		t.Errorf("followup said %v, want that claude started a session crew couldn't record", err)
	}
	if task.WorkerJob() != "w1" {
		t.Errorf("worker_job is %q, want w1 still", task.WorkerJob())
	}
}

// A task whose worktree is on another machine: its branch is on origin only.
func TestFollowupRebuildsAWorktreeThatIsntHere(t *testing.T) {
	for _, tool := range []string{"git", "worktrunk"} {
		t.Run(tool, func(t *testing.T) {
			f := newTestCrew(t, tool)
			f.workers("done", false)
			task := f.task(t, "worktree: /elsewhere/"+testTask)
			runIn(t, f.repo, "git", "worktree", "remove", f.worktree())
			runIn(t, f.repo, "git", "branch", "-D", testBranch)
			sent, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
			if err != nil {
				t.Fatalf("followup refused: %v", err)
			}
			if want := "recreated worktree from origin/" + testBranch; sent.worktree != want {
				t.Errorf("followup says the worktree came back %q, want %q", sent.worktree, want)
			}
			if task.Worktree() != f.worktree() || !isDir(f.worktree()) {
				t.Errorf("the worktree is %q (made: %v), want %s", task.Worktree(), isDir(f.worktree()), f.worktree())
			}
			if log := task.Section("## Log"); !strings.Contains(log, "recreated worktree from origin/"+testBranch) {
				t.Errorf("the Log doesn't say how the worktree came back:\n%s", log)
			}
		})
	}
}

// Followup in-process, rebuilding a worktree while origin never answers: crew
// stops asking it at the limit, and the operation says so in its warnings,
// not on the terminal, then makes the worktree from the refs it has.
func TestFollowupInProcessSaysItsFetchTimedOut(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t, "worktree: /elsewhere/"+testTask)
	runIn(t, f.repo, "git", "worktree", "remove", f.worktree())
	runIn(t, f.repo, "git", "remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
	shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
	sent, warnings, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	if err != nil {
		t.Fatalf("followup refused: %v", err)
	}
	if want := "git fetch origin failed: origin didn't answer within 300ms; using local refs"; !slices.Contains(warnings, want) {
		t.Errorf("followup warned %q, want %q among them", warnings, want)
	}
	if !isDir(f.worktree()) || sent.worktree == "" {
		t.Errorf("the worktree wasn't made (followup says %q)", sent.worktree)
	}
}

// A task whose worktree isn't here and can't be made: git finds its branch
// checked out elsewhere, and wt has hooks that need approval.
func TestFollowupWhenTheWorktreeCantBeMade(t *testing.T) {
	for tool, want := range map[string]string{
		"git":       "git couldn't create the worktree: fatal: '" + testBranch + "' is already used by worktree at",
		"worktrunk": "✗ Cannot prompt for approval in non-interactive environment",
	} {
		t.Run(tool, func(t *testing.T) {
			f := newTestCrew(t, tool)
			f.workers("done", false)
			task := f.task(t, "worktree: /elsewhere/"+testTask)
			runIn(t, f.repo, "git", "worktree", "remove", f.worktree())
			if tool == "git" {
				runIn(t, f.repo, "git", "worktree", "add", "-q", filepath.Join(t.TempDir(), "other"), testBranch)
			} else {
				runIn(t, f.repo, "git", "branch", "-D", testBranch)
				f.fakes.wt.Unapproved = true
			}
			_, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
			if !errors.As(err, new(worktreeError)) || !strings.Contains(err.Error(), want) {
				t.Errorf("followup said %v, want a worktreeError that says %q", err, want)
			}
			if task.WorkerJob() != "w1" || isDir(f.worktree()) {
				t.Errorf("worker_job is %q and the worktree made: %v; want w1 and none", task.WorkerJob(), isDir(f.worktree()))
			}
		})
	}
}

// seededAgents is what claude agents lists as jobs, each with the transcript
// given for its session, if any, as the fake claude finds them.
func seededAgents(t *testing.T, jobs []fakeJob, transcripts map[string]string) Agents {
	t.Helper()
	onlyOnPath(t, "git")
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	dir := filepath.Join(config, "projects", "-home-me-work")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for session, content := range transcripts {
		if err := os.WriteFile(filepath.Join(dir, session+".jsonl"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fakes := newFakes(t)
	fakes.claude.Jobs = jobs
	return listed(t, &Crew{Home: t.TempDir(), tools: tools{toolset: fakes}})
}

// A worker isn't stalled while a background subagent it started runs, from its
// launch, or its resume by SendMessage, to its last notice, nor when crew can't
// tell whether that notice has come. A notice that the subagent waits on its own
// background work isn't its last. Once every subagent's last notice has come,
// the worker is stalled when its transcript has been quiet for stallAfter since,
// however often other agents started the subagent again, and even if crew
// can't follow a background command it started.
func TestStalledLeavesAWorkerWaitingOnItsBackgroundSubagent(t *testing.T) {
	interim := coldReviewLaunched + turnEnd + coldReviewWaiting + turnEnd
	resumed := intakeLaunched + intakeFinished + intakeResumed + turnEnd
	as := seededAgents(t, []fakeJob{
		{ID: "launched", State: "working", Status: "busy", SessionID: "launched-s", Open: true},
		{ID: "waiting-on-its-own", State: "working", Status: "busy", SessionID: "waiting-on-its-own-s", Open: true},
		{ID: "resumed", State: "working", Status: "busy", SessionID: "resumed-s", Open: true},
		{ID: "unreadable-after-launch", State: "working", Status: "busy", SessionID: "unreadable-after-launch-s", Open: true},
		{ID: "notice-of-unknown-shape", State: "working", Status: "busy", SessionID: "notice-of-unknown-shape-s", Open: true},
		{ID: "finished", State: "done", Status: "idle", SessionID: "finished-s", Open: true},
		{ID: "finished-listed-working", State: "working", Status: "busy", SessionID: "finished-listed-working-s", Open: true},
		{ID: "waited-then-finished", State: "done", Status: "idle", SessionID: "waited-then-finished-s", Open: true},
		{ID: "resumed-then-finished", State: "done", Status: "idle", SessionID: "resumed-then-finished-s", Open: true},
		{ID: "finished-beside-a-command-lost", State: "working", Status: "busy", SessionID: "finished-beside-a-command-lost-s", Open: true},
		{ID: "finished-beside-a-notice-of-nothing", State: "working", Status: "busy", SessionID: "finished-beside-a-notice-of-nothing-s", Open: true},
		{ID: "working-again-for-two-agents", State: "working", Status: "busy", SessionID: "working-again-for-two-agents-s", Open: true},
	}, map[string]string{
		"launched-s": reviewLaunched + turnEnd, "waiting-on-its-own-s": interim, "resumed-s": resumed,
		"unreadable-after-launch-s": reviewLaunched + `{"type":"user","mess` + "\n" + reviewFinished + turnEnd,
		"notice-of-unknown-shape-s": reviewLaunched + turnEnd + strings.ReplaceAll(reviewFinished, " finished<", " handed back<") + turnEnd,
		"finished-s":                reviewLaunched + turnEnd + reviewFinished + turnEnd,
		"finished-listed-working-s": reviewLaunched + turnEnd + reviewFinished + turnEnd,
		"waited-then-finished-s":    interim + coldReviewFinished + turnEnd,
		"resumed-then-finished-s":   resumed + intakeFinishedAgain + turnEnd,
		"finished-beside-a-command-lost-s": reviewLaunched + background("b1", "bin/rails server") + turnEnd + reviewFinished +
			queued(`<task-id>b1</task-id>\n<status>stopped</status>\n<summary>Background shell command didn't finish before the previous session ended</summary>`) + turnEnd,
		"finished-beside-a-notice-of-nothing-s": reviewLaunched + background("b1", "bin/rails server") + turnEnd + reviewFinished +
			queued(`<status>completed</status>`) + turnEnd,
		"working-again-for-two-agents-s": reviewLaunched + turnEnd + reviewFinished + reviewWorkingAgain("lead") + reviewFinishedElsewhere +
			reviewWorkingAgain("reviewer") + reviewFinishedElsewhere + turnEnd,
	})
	task := learnTask(t, "---\nid: 001-a\nstatus: working\n---\n# a\n\n## Open questions\n\n## Log\n")
	for _, quiet := range []time.Duration{7 * time.Minute, 9 * time.Minute, 3 * time.Hour} {
		for job, ends := range map[string]bool{
			"launched": false, "waiting-on-its-own": false, "resumed": false, "unreadable-after-launch": false, "notice-of-unknown-shape": false,
			"finished": true, "finished-listed-working": true, "waited-then-finished": true, "resumed-then-finished": true,
			"finished-beside-a-command-lost": true, "finished-beside-a-notice-of-nothing": true, "working-again-for-two-agents": true,
		} {
			a := as.find(job)
			at := time.Now().Add(-quiet)
			os.Chtimes(transcript(a.SessionID), at, at)
			if got, want := stalled(task, a), ends && quiet >= stallAfter; got != want {
				t.Errorf("%s, quiet for %v: stalled = %v; want %v", job, quiet, got, want)
			}
		}
	}
}

// A worker waiting on a background command it started isn't stalled, however
// long the command runs. Any other worker whose turn ended with the task in its
// hands is, once its transcript has been quiet for stallAfter: one crew can't
// read so as before, one with nothing in the background, and one whose
// background command finished before its last turn.
func TestStalledLeavesAWorkerWaitingOnItsBackgroundCommand(t *testing.T) {
	waiting := background("b1", "Run the clone checks") + turnEnd
	finished := waiting + notice("b1", "completed") + turnEnd
	as := seededAgents(t, []fakeJob{
		{ID: "waits", State: "working", Status: "busy", SessionID: "waits-s", Open: true},
		{ID: "gone", State: "working", SessionID: "gone-s"},
		{ID: "done", State: "done", Status: "idle", SessionID: "done-s", Open: true},
		{ID: "unread", State: "working", Status: "busy", SessionID: "unread-s", Open: true},
		{ID: "unknown", State: "working", Status: "busy", SessionID: "unknown-s", Open: true},
		{ID: "shell", State: "working", Status: "busy", SessionID: "shell-s", Open: true},
		{ID: "idle", State: "done", Status: "idle", SessionID: "idle-s", Open: true},
		{ID: "finished", State: "done", Status: "idle", SessionID: "finished-s", Open: true},
		{ID: "lags", State: "working", Status: "busy", SessionID: "lags-s", Open: true},
	}, map[string]string{
		"waits-s": waiting, "gone-s": waiting, "done-s": waiting,
		"unread-s":  `{"type":"assistant","mess` + "\n" + waiting,
		"unknown-s": waiting + queued(`<status>completed</status>`),
		"shell-s":   turnEnd, "idle-s": turnEnd, "finished-s": finished, "lags-s": finished,
	})
	task := learnTask(t, "---\nid: 001-a\nstatus: working\n---\n# a\n\n## Open questions\n\n## Log\n")
	for _, quiet := range []time.Duration{9 * time.Minute, 3 * time.Hour} {
		for job, want := range map[string]bool{
			"waits": false,
			"gone":  true, "done": true, "unread": true, "unknown": true, "shell": true,
			"idle": true, "finished": true, "lags": true,
		} {
			a := as.find(job)
			at := time.Now().Add(-quiet)
			os.Chtimes(transcript(a.SessionID), at, at)
			if got := stalled(task, a); got != want {
				t.Errorf("%s, quiet for %v: stalled = %v; want %v", job, quiet, got, want)
			}
		}
	}
}

// stackedOnAMovedParent writes 002-child, a task with a worker, in status st,
// stacked on 001-task, whose branch has moved on since the child's base_sha.
func stackedOnAMovedParent(t *testing.T, f testCrew, st Status) Task {
	t.Helper()
	f.task(t, "status: pr-open")
	g := gitRepo{t, f.repo}
	parentTip := g.git("rev-parse", "origin/"+testBranch)
	g.git("push", "-q", "origin", parentTip+":refs/heads/agent/child")
	f.pushFromElsewhere(t, testBranch, "parent.txt", "moved on")
	return reportTask(t, f.Crew, "p", "002-child", false, "project: p", "status: "+string(st), "base: "+testBranch, "branch: agent/child",
		"base_sha: "+parentTip, "worker_job: w2")
}

// Before crew migrate, restack refuses: it can't record that a pr-open task is
// working again, nor tell whether a task in another status has been handed
// over. It refuses before it makes a worktree or starts a worker.
func TestRestackRefusesBeforeMigrate(t *testing.T) {
	for st, want := range map[Status]string{
		PROpen:             "not restacking 002-child, since crew can't record that it's working: p's ledger isn't migrated to this crew's records yet: run crew migrate",
		AddressingFeedback: "not restacking 002-child, since crew can't tell whether it has been handed over: p's ledger isn't migrated to this crew's records yet: run crew migrate",
	} {
		t.Run(string(st), func(t *testing.T) {
			f := newTestCrew(t, "git")
			child := stackedOnAMovedParent(t, f, st)
			if err := os.Remove(ledgerFormatPath(child.projectDir())); err != nil {
				t.Fatal(err)
			}
			before := contents(t, child.Doc)

			if err := restackByWorker(f.Crew, []string{"002-child"}); err == nil || err.Error() != want {
				t.Errorf("restack before crew migrate = %v, want %q", err, want)
			}
			if launches := len(f.fakes.claude.Launches); launches != 0 {
				t.Errorf("restack started %d worker(s), want none", launches)
			}
			if after := contents(t, child.Doc); after != before {
				t.Errorf("restack changed the task file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// When claude agents can't list the sessions, restack can't tell whether the
// worker is busy in the worktree, so it starts no session and records nothing.
func TestRestackRefusesWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			child := stackedOnAMovedParent(t, f, PROpen)
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.ensureWorktree(p, child); err != nil {
				t.Fatal(err)
			}
			b.breaks(f.fakes)
			before := contents(t, child.Doc)

			err = restackByWorker(f.Crew, []string{"002-child"})
			if want := "not restacking 002-child, since crew can't tell whether its worker is busy: " + b.says; err == nil || err.Error() != want {
				t.Errorf("restack said %v, want %q", err, want)
			}
			f.sessionsLeftAlone(t)
			if after := contents(t, child.Doc); after != before {
				t.Errorf("restack changed the task file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// A rebase's worker starts in a worktree set up as any worker's is: a
// WORKTREE_COPY file missing there is put back first. The repo doesn't ignore
// the file, so the worktree holds a change crew didn't commit, and the rebase
// is a session's rather than crew's own.
func TestRestackSetsUpTheWorktreeForARebase(t *testing.T) {
	f := newTestCrew(t, "git")
	child := stackedOnAMovedParent(t, f, PROpen)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ensureWorktree(p, child); err != nil {
		t.Fatal(err)
	}
	wt := p.taskWorktree(child)
	f.setting(t, "WORKTREE_COPY=.env.local")
	if err := os.WriteFile(filepath.Join(f.repo, ".env.local"), []byte("SECRET=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	onlyOnPath(t, "git", "cp") // crew copies WORKTREE_COPY files with cp

	if err := restackByWorker(f.Crew, []string{"002-child"}); err != nil {
		t.Fatalf("restack: %v", err)
	}
	f.unlock()
	if n := len(f.fakes.claude.Launches); n != 1 {
		t.Errorf("the rebase started %d session(s), want 1", n)
	}
	if !exists(filepath.Join(wt, ".env.local")) {
		t.Error("the rebase's worker started without .env.local in its worktree")
	}
}

// Before crew migrate, settle can't read the task's questions, so it refuses
// and leaves the task needs-input rather than guess the status it had before.
func TestSettleRefusesBeforeMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	for _, s := range []Status{PROpen, NeedsInput} {
		if err := task.SetStatus(s, "crew tick"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	err := cmdSettle(f.Crew, []string{testTask})
	if want := "can't settle a nudge question on 001-task: p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("settle before crew migrate = %v, want %q", err, want)
	}
	if task.Status() != NeedsInput {
		t.Errorf("settle left the task %s, want needs-input", task.Status())
	}
}

// Before crew migrate, crew nudge can't read a task's questions, so it can't
// tell whether the worker waits on an answer: it refuses, saying why, rather
// than take the worker for stalled or for waiting.
func TestNudgeRefusesBeforeMigrate(t *testing.T) {
	f := newTestCrew(t, "git")
	f.workers("done", false)
	task := f.task(t)
	if err := os.Remove(ledgerFormatPath(f.path("projects", "p"))); err != nil {
		t.Fatal(err)
	}
	err := cmdNudge(f.Crew, []string{task.ID()})
	want := "can't tell whether 001-task waits on a question: p's ledger isn't migrated to this crew's records yet: run crew migrate"
	if err == nil || err.Error() != want {
		t.Errorf("nudge said %v, want %q", err, want)
	}
}

// When claude agents can't list the sessions, crew nudge can't tell whether
// the worker stalled: it neither resumes it nor asks the lead.
func TestNudgeRefusesWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.stalls(t, task)
			b.breaks(f.fakes)
			before := contents(t, task.Doc)

			err := cmdNudge(f.Crew, []string{task.ID()})
			if want := "can't tell whether 001-task's worker stalled: " + b.says; err == nil || err.Error() != want {
				t.Errorf("nudge said %v, want %q", err, want)
			}
			f.sessionsLeftAlone(t)
			if after := contents(t, task.Doc); after != before {
				t.Errorf("nudge changed the task file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// Once a nudge question's worker has moved on, crew settle settles it, and a
// task that waited on nothing else goes back to the status it had before
// needs-input: a handed-over one to pr-open, not to its worker's turn.
func TestSettlePutsATaskBackInTheStatusItHadBeforeNeedsInput(t *testing.T) {
	for _, before := range []Status{PROpen, AddressingFeedback} {
		t.Run(string(before), func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			if err := task.SetStatus(before, "crew hand-over"); err != nil {
				t.Fatal(err)
			}
			// crew nudge asked the lead at a commit the branch has since moved past.
			if err := task.recordNudge(Nudged{Head: "0000000"}); err != nil {
				t.Fatal(err)
			}
			opened(t, task, Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Its worker's turn ended mid-task again."})
			if err := task.SetStatus(NeedsInput, "crew tick"); err != nil {
				t.Fatal(err)
			}
			if err := cmdSettle(f.Crew, []string{testTask}); err != nil {
				t.Fatalf("settle refused: %v", err)
			}
			if task.Status() != before || openNudgeQuestions(t, task) != 0 {
				t.Errorf("after settle the task is %s with %d open nudge question(s), want %s and none", task.Status(), openNudgeQuestions(t, task), before)
			}
		})
	}
}

// stalls has the task's worker end its turn mid-task, its transcript quiet
// for longer than stallAfter, as crew nudge finds a stalled worker.
func (f testCrew) stalls(t *testing.T, task Task) {
	t.Helper()
	session := task.Get("worker_session")
	f.fakes.claude.Jobs = []fakeJob{{ID: task.WorkerJob(), State: "done", Status: "idle", SessionID: session}}
	if transcript(session) == "" {
		if err := appendTranscript(session, f.worktree(), map[string]any{"type": "system", "subtype": "turn_duration"}); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now().Add(-2 * stallAfter)
	if err := os.Chtimes(transcript(session), at, at); err != nil {
		t.Fatal(err)
	}
}

// nudge stalls the task's worker and runs crew nudge on it. It says what crew
// nudge did: "resumed" the worker, "asked" the lead a nudge question, or ""
// for neither.
func (f testCrew) nudge(t *testing.T, task Task) string {
	t.Helper()
	f.stalls(t, task)
	launches, questions := len(f.fakes.claude.Launches), openNudgeQuestions(t, task)
	if err := cmdNudge(f.Crew, []string{task.ID()}); err != nil {
		t.Fatalf("nudge: %v", err)
	}
	switch {
	case len(f.fakes.claude.Launches) > launches:
		return "resumed"
	case openNudgeQuestions(t, task) > questions:
		return "asked"
	}
	return ""
}

// askTheLead has crew nudge ask the lead about the task's stalled worker, and
// crew tick mark the task needs-input for the question.
func (f testCrew) askTheLead(t *testing.T, task Task) {
	t.Helper()
	if got := f.nudge(t, task); got != "asked" {
		t.Fatalf("nudge did %q, want it to ask the lead", got)
	}
	if err := task.SetStatus(NeedsInput, "crew tick"); err != nil {
		t.Fatal(err)
	}
}

// settle runs crew settle on the task, and gives what its answer to the nudge
// question says settled it, or "" when crew settle left the question open.
func (f testCrew) settle(t *testing.T, task Task) string {
	t.Helper()
	err := cmdSettle(f.Crew, []string{task.ID()})
	if quiet := (*exitError)(nil); errors.As(err, &quiet) && quiet.code == 3 {
		return ""
	}
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	nudges := ofKind(questions, QuestionNudge)
	settled := nudges[len(nudges)-1].Settled()
	if len(settled) == 0 {
		t.Fatal("settle succeeded, leaving the nudge question open")
	}
	return settled[0].Answered().Text
}

// newCommit commits to the task's branch, in its worktree, and gives the
// commit's short SHA.
func (f testCrew) newCommit(t *testing.T) string {
	t.Helper()
	return shortSHA(gitRepo{t, f.worktree()}.commit("more work"))
}

// crew nudge resumes a worker only in a worktree on this machine. One the task
// records at a path that isn't here gets the lead's question, and crew makes
// no worktree for it. One here at another path, as another machine's layout
// would leave it, is made at this machine's path, where the worker is resumed.
func TestNudgeMakesTheWorktreeOnlyFromOneThatsHere(t *testing.T) {
	for _, c := range []struct {
		name     string
		recorded func(t *testing.T) string // the worktree the task records
		did      string                    // "resumed" or "asked"
	}{
		{"missing here", func(t *testing.T) string { return filepath.Join(t.TempDir(), "gone") }, "asked"},
		{"here at another path", func(t *testing.T) string { return t.TempDir() }, "resumed"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.resumable(t, task)
			runIn(t, f.repo, "git", "worktree", "remove", f.worktree())
			recorded := c.recorded(t)
			if err := task.Set("worktree", recorded); err != nil {
				t.Fatal(err)
			}
			var resumedIn string
			f.fakes.claude.StandIn = func(dir string) { resumedIn = dir }

			if got := f.nudge(t, task); got != c.did {
				t.Fatalf("nudge did %q, want %q", got, c.did)
			}
			if c.did == "asked" {
				if task.Worktree() != recorded || isDir(f.worktree()) {
					t.Errorf("the task records the worktree %s, and %s is there: %v; want %s recorded and no worktree made", task.Worktree(), f.worktree(), isDir(f.worktree()), recorded)
				}
				return
			}
			if task.Worktree() != f.worktree() || resumedIn != f.worktree() || !gitOK(f.worktree(), "rev-parse", "--is-inside-work-tree") {
				t.Errorf("the task records the worktree %s, and the worker resumed in %s; want both %s, a worktree", task.Worktree(), resumedIn, f.worktree())
			}
		})
	}
}

// stalledElsewhere is a task whose worker stalled, and whose worktree is here
// but not where this machine keeps it, with tool as the worktree tool.
func stalledElsewhere(t *testing.T, tool string) (testCrew, Task) {
	t.Helper()
	f := newTestCrew(t, tool)
	task := f.task(t)
	f.resumable(t, task)
	runIn(t, f.repo, "git", "worktree", "remove", f.worktree())
	if err := task.Set("worktree", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	f.stalls(t, task)
	return f, task
}

// nudgeInBackground starts crew nudge on the task, and gives back a func that
// waits for it to end, with what it returned.
func (f testCrew) nudgeInBackground() func() error {
	done := make(chan error, 1)
	go func() {
		err := cmdNudge(f.Crew, []string{testTask})
		f.unlock()
		done <- err
	}()
	return func() error { return <-done }
}

// holdWorktreeHooks holds Worktrunk's wt switch, which runs the repo's hooks,
// until the test lets it go.
func holdWorktreeHooks(t *testing.T, f testCrew) (started, release func()) {
	return holdRun(t, f, "crew never made the worktree", "wt", "-C", f.repo, "switch")
}

// While crew nudge makes a worktree at this machine's path, another crew
// command takes the ledger lock at once, and what it writes stays. The nudge
// then resumes the worker there.
func TestNoCrewCommandWaitsOnTheWorktreeANudgeMakes(t *testing.T) {
	for _, h := range []struct {
		name, tool string
		hold       func(t *testing.T, f testCrew) (started, release func())
	}{
		{"while it fetches", "git", holdFetch},
		{"while the worktree's hooks run", "worktrunk", holdWorktreeHooks},
	} {
		t.Run(h.name, func(t *testing.T) {
			f, task := stalledElsewhere(t, h.tool)
			started, release := h.hold(t, f)
			nudged := f.nudgeInBackground()
			started()
			landed := f.logMeanwhile(t, task)
			release()
			if err := nudged(); err != nil {
				t.Fatalf("nudge: %v", err)
			}
			landed()
			if n := len(f.fakes.claude.Launches); n != 1 || task.Worktree() != f.worktree() {
				t.Errorf("the nudge resumed the worker %d time(s), with the worktree %s; want once, in %s", n, task.Worktree(), f.worktree())
			}
		})
	}
}

// crew nudge decides again once it has made the worktree, from the task as it
// is then: a worker resumed meanwhile, or a task no longer in its worker's
// turn, isn't nudged, and one nudged meanwhile at the same head gets the
// lead's question rather than a second resume.
func TestANudgeDecidesAgainOnceItHasMadeTheWorktree(t *testing.T) {
	for _, c := range []struct {
		name      string
		meanwhile func(t *testing.T, f testCrew, task Task)
		asked     bool // whether it asks the lead; if not, it has nothing to do
	}{
		{"its worker resumed", func(t *testing.T, f testCrew, task Task) {
			// As a resume from agent view would: a new turn in its transcript.
			f.fakes.change(func() { f.workers("working", true) })
			if err := appendTranscript(task.Get("worker_session"), f.worktree(), map[string]any{"type": "user"}); err != nil {
				t.Error(err)
			}
		}, false},
		{"its status changed", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(NeedsInput, "test"); err != nil {
				t.Error(err)
			}
		}, false},
		{"nudged at the same head", func(t *testing.T, f testCrew, task Task) {
			head := shortSHA(gitRepo{t, f.repo}.git("rev-parse", testBranch))
			if err := task.recordNudge(Nudged{Head: head, Resumed: true}); err != nil {
				t.Error(err)
			}
		}, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task := stalledElsewhere(t, "worktrunk")
			f.whileRuns([]string{"wt", "-C", f.repo, "switch"}, func() {
				other := f.another()
				defer other.unlock()
				if err := other.lock(); err != nil {
					t.Error(err)
					return
				}
				c.meanwhile(t, f, task)
			})

			err := cmdNudge(f.Crew, []string{testTask})
			f.unlock()
			var quiet *exitError
			nothing := errors.As(err, &quiet) && quiet.code == 3
			if c.asked && err != nil || !c.asked && !nothing {
				t.Errorf("nudge = %v; want it to exit 3, with nothing to do, only when it doesn't ask the lead", err)
			}
			if n := len(f.fakes.claude.Launches); n != 0 {
				t.Errorf("the nudge resumed the worker %d time(s), want none", n)
			}
			if asked := openNudgeQuestions(t, task) > 0; asked != c.asked {
				t.Errorf("the nudge asked the lead: %v, want %v", asked, c.asked)
			}
			if task.Worktree() != f.worktree() {
				t.Errorf("the task records the worktree %s, want the one the nudge made, %s", task.Worktree(), f.worktree())
			}
		})
	}
}

// While crew nudge makes the worktree, a second nudge, or a followup, waits
// for it rather than make the worktree or resume the worker too.
func TestOneNudgeOrFollowupAtATimeMakesTheWorktree(t *testing.T) {
	for _, c := range []struct {
		name string
		run  func(other *Crew, task Task) error
	}{
		{"a second nudge", func(other *Crew, task Task) error { return cmdNudge(other, []string{task.ID()}) }},
		{"a followup", func(other *Crew, task Task) error {
			_, err := other.followup(task, "crew followup", followupWith{note: "carry on"})
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task := stalledElsewhere(t, "worktrunk")
			f.whileRuns([]string{"wt", "-C", f.repo, "switch"}, func() {
				other := f.another()
				err := c.run(other, task)
				other.unlock()
				var waits *exitError
				if want := "another crew command is working in 001-task's worktree; this one can run once it's done"; !errors.As(err, &waits) || waits.code != exitNotYet || err.Error() != want {
					t.Errorf("%s while crew nudge makes the worktree = %v, want it to exit %d saying %q", c.name, err, exitNotYet, want)
				}
			})
			if err := cmdNudge(f.Crew, []string{testTask}); err != nil {
				t.Fatalf("nudge: %v", err)
			}
			f.unlock()
			made := 0
			for _, ran := range f.fakes.ran {
				if strings.HasPrefix(ran, "wt -C "+f.repo+" switch") {
					made++
				}
			}
			if n := len(f.fakes.claude.Launches); made != 1 || n != 1 {
				t.Errorf("the worktree was made %d time(s), and the worker resumed %d time(s); want once each", made, n)
			}
		})
	}
}

// crew cleanup --force can't remove the worktree while crew nudge decides or
// resumes the worker in it: it leaves it, saying why. A worktree gone all the
// same by the time crew nudge looks, here or once it's made, is missing: the
// lead gets the question, and crew makes no worktree.
func TestAWorktreeGoneWhileNudgeRunsIsMissing(t *testing.T) {
	t.Run("cleanup --force", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.task(t)
		f.resumable(t, task)
		p, err := f.loadProject("p")
		if err != nil {
			t.Fatal(err)
		}
		// Once, as crew nudge lists the sessions: cleanup lists them too.
		cleaned := false
		f.fakes.change(func() {
			f.fakes.onRun = func(ran []string) {
				if cleaned || !slices.Equal(ran[:2], []string{"claude", "agents"}) {
					return
				}
				cleaned = true
				why, err := f.another().cleanUp(p, task, true)
				if want := "another crew command is working in 001-task's worktree; this one can run once it's done"; err != nil || why != want {
					t.Errorf("cleanup --force while crew nudge runs = %q, %v; want %q", why, err, want)
				}
			}
		})
		if got := f.nudge(t, task); got != "resumed" || !isDir(f.worktree()) {
			t.Errorf("nudge did %q, leaving the worktree there: %v; want it resumed in the worktree", got, isDir(f.worktree()))
		}
	})
	for _, c := range []struct {
		name    string
		listing int // the claude agents listing the worktree is gone by
		task    func(t *testing.T) (testCrew, Task)
	}{
		{"here", 1, func(t *testing.T) (testCrew, Task) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.resumable(t, task)
			f.stalls(t, task)
			return f, task
		}},
		{"made at this machine's path", 2, func(t *testing.T) (testCrew, Task) { return stalledElsewhere(t, "git") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task := c.task(t)
			listings := 0
			f.fakes.change(func() {
				f.fakes.onRun = func(ran []string) {
					if slices.Equal(ran[:2], []string{"claude", "agents"}) {
						if listings++; listings == c.listing {
							runIn(t, f.repo, "git", "worktree", "remove", "--force", f.worktree())
						}
					}
				}
			})
			if err := cmdNudge(f.Crew, []string{testTask}); err != nil {
				t.Fatalf("nudge: %v", err)
			}
			f.unlock()
			if n, asked := len(f.fakes.claude.Launches), openNudgeQuestions(t, task); n != 0 || asked != 1 || isDir(f.worktree()) {
				t.Errorf("the nudge resumed the worker %d time(s), asked %d question(s) and left a worktree: %v; want no resume, the question and no worktree", n, asked, isDir(f.worktree()))
			}
		})
	}
}

// A new commit or a change of status since the last nudge is progress, so a
// worker that stalls after either is resumed again.
func TestNudgeResumesAgainAfterProgress(t *testing.T) {
	for name, progress := range map[string]func(f testCrew, task Task){
		"a new commit": func(f testCrew, _ Task) { f.newCommit(t) },
		"a change of status": func(_ testCrew, task Task) {
			if err := task.SetStatus(AddressingFeedback, "crew feedback"); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.resumable(t, task)
			f.nudge(t, task)
			progress(f, task)
			if got := f.nudge(t, task); got != "resumed" {
				t.Fatalf("the nudge after %s did %q, want it to resume the worker", name, got)
			}
			if got := f.nudge(t, task); got != "asked" {
				t.Errorf("the next nudge at the same head did %q, want it to ask the lead", got)
			}
		})
	}
}

// crew settle settles the lead's nudge question once the worker moved on after
// it: a new commit, a change of status other than needs-input, or a followup.
// What came before the question doesn't settle it: here a change of status, a
// new commit and the nudges' own followups.
func TestSettleOnceTheWorkerMovesOnAfterTheQuestion(t *testing.T) {
	for name, tc := range map[string]struct {
		moveOn func(f testCrew, task Task) string // what crew settle should say settled it
	}{
		"a new commit": {func(f testCrew, _ Task) string { return "new commit " + f.newCommit(t) }},
		"a change of status": {func(_ testCrew, task Task) string {
			if err := task.SetStatus(Working, "crew set"); err != nil {
				t.Fatal(err)
			}
			return "status working"
		}},
		"a followup": {func(f testCrew, task Task) string {
			if _, err := f.followup(task, "crew followup", followupWith{note: "Carry on."}); err != nil {
				t.Fatal(err)
			}
			return "a followup to its worker"
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.resumable(t, task)
			f.nudge(t, task)
			if err := task.SetStatus(AddressingFeedback, "crew feedback"); err != nil {
				t.Fatal(err)
			}
			f.nudge(t, task)
			f.newCommit(t)
			f.nudge(t, task)
			f.askTheLead(t, task)
			if got := f.settle(t, task); got != "" {
				t.Fatalf("settle before the worker moved on said %q, want the question left open", got)
			}
			want := "The worker moved on: " + tc.moveOn(f, task) + "."
			if got := f.settle(t, task); got != want {
				t.Errorf("settle after %s said %q, want %q", name, got, want)
			}
		})
	}
}

// A question about a missing worktree names no commit, so only a change of
// status or a followup settles it.
func TestSettleAfterAMissingWorktree(t *testing.T) {
	for name, tc := range map[string]struct {
		moveOn func(f testCrew, task Task)
		want   string
	}{
		"a change of status": {func(_ testCrew, task Task) {
			if err := task.SetStatus(Working, "crew set"); err != nil {
				t.Fatal(err)
			}
		}, "status working"},
		"a followup": {func(f testCrew, task Task) {
			if _, err := f.followup(task, "crew followup", followupWith{note: "Carry on."}); err != nil {
				t.Fatal(err)
			}
		}, "a followup to its worker"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.resumable(t, task)
			g := gitRepo{t, f.repo}
			g.git("worktree", "remove", "--force", f.worktree())
			f.askTheLead(t, task)
			// A commit to the branch from elsewhere moves its head.
			commit := g.git("commit-tree", testBranch+"^{tree}", "-p", testBranch, "-m", "from elsewhere")
			g.git("update-ref", "refs/heads/"+testBranch, commit)
			if got := f.settle(t, task); got != "" {
				t.Fatalf("settle after a new commit said %q, want the question left open", got)
			}
			tc.moveOn(f, task)
			if got, want := f.settle(t, task), "The worker moved on: "+tc.want+"."; got != want {
				t.Errorf("settle after %s said %q, want %q", name, got, want)
			}
		})
	}
}

// A line logged with crew log that reads like one crew nudge, crew settle or
// crew followup writes changes neither nudge's decision nor settle's: nudge
// still resumes a worker it hasn't nudged, and settle still waits for the
// worker to move on, and still sees it when it has.
func TestLoggedLinesLikeCrewsOwnChangeNoNudgeDecision(t *testing.T) {
	head := func(f testCrew) string { return shortSHA(gitRepo{t, f.repo}.git("rev-parse", testBranch)) }
	for name, line := range map[string]func(f testCrew) string{
		"a nudge":                  func(f testCrew) string { return nudgedAt + head(f) },
		"a stall again":            func(testCrew) string { return nudgeStalledAgain + "0000000" + nudgeForLead },
		"a missing worktree":       func(testCrew) string { return nudgeWorktreeMissing + nudgeForLead },
		"a followup to its worker": func(testCrew) string { return "followup (resume): worker w1 — note: go on" },
	} {
		t.Run(name, func(t *testing.T) {
			logs := func(f testCrew, task Task) {
				if err := cmdLog(f.Crew, []string{task.ID(), line(f)}); err != nil {
					t.Fatal(err)
				}
			}
			f := newTestCrew(t, "git")
			task := f.task(t)
			f.resumable(t, task)
			logs(f, task)
			if got := f.nudge(t, task); got != "resumed" {
				t.Fatalf("the first nudge after the line did %q, want it to resume the worker", got)
			}
			f.askTheLead(t, task)
			logs(f, task)
			if got := f.settle(t, task); got != "" {
				t.Errorf("settle after the line alone said %q, want the question left open", got)
			}
			if err := task.SetStatus(Working, "crew set"); err != nil {
				t.Fatal(err)
			}
			logs(f, task)
			if got, want := f.settle(t, task), "The worker moved on: status working."; got != want {
				t.Errorf("settle after a change of status, then the line, said %q, want %q", got, want)
			}
		})
	}
}

// unmigrated has the task's project upgraded to this crew with its ledger at
// format 7, as before crew migrate: logged is its Log as crew wrote it then,
// a line for each nudge and followup.
func (f testCrew) unmigrated(t *testing.T, task Task, logged ...string) {
	t.Helper()
	if err := task.AppendToSection("## Log", strings.Join(logged, "\n")+"\n"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.Crew, "7\n", "projects", "p", "ledger-format")
}

// A worker crew nudged before the upgrade isn't resumed a second time at the
// same head: until crew migrate, nudge refuses, and once it has run, the task's
// driver has it, and nudge leaves it alone.
func TestNudgeDoesntResumeAgainAcrossTheMigration(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.resumable(t, task)
	head := shortSHA(gitRepo{t, f.repo}.git("rev-parse", testBranch))
	f.unmigrated(t, task,
		"- 2026-11-01 09:00 — followup (resume): worker w1, as its turn ended mid-task",
		"- 2026-11-01 09:00 — "+nudgedAt+head)
	f.stalls(t, task)
	if err := cmdNudge(f.Crew, []string{task.ID()}); err == nil {
		t.Error("nudge before crew migrate succeeded, want it to refuse")
	}
	if launches := len(f.fakes.claude.Launches); launches != 0 {
		t.Errorf("nudge before crew migrate started %d worker(s), want none", launches)
	}
	if err := cmdMigrate(f.Crew, nil); err != nil {
		t.Fatal(err)
	}
	if err := cmdNudge(f.Crew, []string{task.ID()}); err == nil {
		t.Error("nudge after crew migrate had something to do, want it to leave the task to its driver")
	}
	if launches := len(f.fakes.claude.Launches); launches != 0 {
		t.Errorf("nudge after crew migrate started %d worker(s), want none", launches)
	}
}

// A nudge question crew asked before the upgrade isn't settled before the
// worker moves on, and is settled once it has: until crew migrate, settle
// refuses, and once it has run, settle reads the question's nudge from its
// Log line.
func TestSettleAcrossTheMigration(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	head := shortSHA(gitRepo{t, f.repo}.git("rev-parse", testBranch))
	if _, err := task.ask("crew nudge", Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Its worker's turn ended mid-task again after a nudge."}); err != nil {
		t.Fatal(err)
	}
	if err := task.SetStatus(NeedsInput, "crew tick"); err != nil {
		t.Fatal(err)
	}
	// The followup and status change before the question aren't the worker
	// moving on from it.
	f.unmigrated(t, task,
		"- 2026-11-01 09:00 — status → working",
		"- 2026-11-01 09:00 — followup (resume): worker w1, as its turn ended mid-task",
		"- 2026-11-01 09:00 — "+nudgedAt+head,
		"- 2026-11-01 10:00 — "+nudgeStalledAgain+head+nudgeForLead)
	if err := cmdSettle(f.Crew, []string{task.ID()}); err == nil {
		t.Error("settle before crew migrate succeeded, want it to refuse")
	}
	if err := cmdMigrate(f.Crew, nil); err != nil {
		t.Fatal(err)
	}
	if got := f.settle(t, task); got != "" {
		t.Errorf("settle after crew migrate, at the head the question names, said %q, want the question left open", got)
	}
	moved := f.newCommit(t)
	if got, want := f.settle(t, task), "The worker moved on: new commit "+moved+"."; got != want {
		t.Errorf("settle after crew migrate and a new commit said %q, want %q", got, want)
	}
}

// A note to a handed-over task that tick marked needs-input sends its worker
// back to work: the pr-open it had before isn't the worker's turn. (crew
// settle puts it back in pr-open.)
func TestBackToWorkerFromAHandedOverTaskIsWorking(t *testing.T) {
	task := learnTask(t, "---\nid: 1\nstatus: working\n---\n## Log\n")
	for _, s := range []Status{PROpen, NeedsInput} {
		if err := task.SetStatus(s, "crew tick"); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := backToWorker(task); err != nil || got != Working {
		t.Errorf("backToWorker = %s, %v; want working", got, err)
	}
}

// handedOverForRetarget is prTask's task handed over, its PR body written by
// the hand-over, then left with its PR on prBase, a branch other than the one
// it belongs on, as crew sync last read it. It gives back the PR's body.
func handedOverForRetarget(t *testing.T, prBase string) (testCrew, Task, string) {
	t.Helper()
	f, task, sha := prTask(t)
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	if err := cmdPRBody(f.Crew, []string{testTask, bodyFile(t, "Adds paging.\n\n## Risk\nMedium: read the paging.\n")}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over: %v", err)
	}
	f.unlock()
	body := f.fakes.gh.PRs[0].Body
	f.fakes.gh.PRs[0].Base = prBase
	for k, v := range map[string]string{"pr_base": prBase, "base_sha": gitRepo{t, f.repo}.git("rev-parse", "origin/main"), "pr_state": "open"} {
		if err := task.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	return f, task, body
}

// branchState is everything a retarget must leave as it was: the task's
// branch here and on origin, and what its worktree holds, uncommitted changes
// included.
func (f testCrew) branchState(t *testing.T) string {
	t.Helper()
	wt := gitRepo{t, f.worktree()}
	return strings.Join([]string{
		gitRepo{t, f.repo}.git("rev-parse", "refs/heads/"+testBranch),
		gitRepo{t, f.origin}.git("rev-parse", "refs/heads/"+testBranch),
		wt.git("status", "--porcelain"),
		wt.git("diff", "HEAD"),
	}, "\n")
}

// A retarget with nothing to rebase is crew's own: it points the PR at the
// task's base with no session, and leaves the branch, the worktree, the PR
// body and the task's worker as they were. Its worker may be busy in the
// worktree, so crew doesn't even put back a WORKTREE_COPY file missing there.
func TestRestackRetargetsAPRItself(t *testing.T) {
	for _, c := range []struct {
		name, prBase, base string
		setUp              func(t *testing.T, f testCrew, task Task)
	}{
		{name: "onto the default branch", prBase: "agent/old", base: "main"},
		{name: "onto another task's branch", prBase: "main", base: "agent/parent", setUp: func(t *testing.T, f testCrew, task Task) {
			// The parent's branch is where the task's own work starts.
			gitRepo{t, f.repo}.git("push", "-q", "origin", "origin/main:refs/heads/agent/parent")
			reportTask(t, f.Crew, "p", "002-parent", false, "project: p", "status: pr-open", "base: main", "branch: agent/parent")
			if err := task.Set("base", "agent/parent"); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "with uncommitted changes in the worktree", prBase: "agent/old", base: "main", setUp: func(t *testing.T, f testCrew, task Task) {
			for name, text := range map[string]string{"half-done.go": "package a // half done\n", "staged.go": "package a\n"} {
				if err := os.WriteFile(filepath.Join(f.worktree(), name), []byte(text), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			gitRepo{t, f.worktree()}.git("add", "staged.go")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, body := handedOverForRetarget(t, c.prBase)
			if c.setUp != nil {
				c.setUp(t, f, task)
			}
			f.setting(t, "WORKTREE_COPY=.env.local")
			if err := os.WriteFile(filepath.Join(f.repo, ".env.local"), []byte("SECRET=1\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			onlyOnPath(t, "git", "cp") // crew copies WORKTREE_COPY files with cp
			before := f.branchState(t)

			if err := restackByWorker(f.Crew, []string{testTask}); err != nil {
				t.Fatalf("restack: %v", err)
			}
			f.unlock()
			if n := len(f.fakes.claude.Launches); n != 0 {
				t.Errorf("the retarget started %d session(s), want none", n)
			}
			pr := f.fakes.gh.PRs[0]
			if pr.Base != c.base || pr.Body != body {
				t.Errorf("the PR targets %s with the body\n%s\nwant %s and the body the hand-over wrote:\n%s", pr.Base, pr.Body, c.base, body)
			}
			if task.Get("retarget_sent") != c.base || task.Get("pr_base") != c.base {
				t.Errorf("retarget_sent %q, pr_base %q; want both %s", task.Get("retarget_sent"), task.Get("pr_base"), c.base)
			}
			if task.Status() != PROpen || task.WorkerJob() != "w1" || task.Get("worker_session") != "w1-session" {
				t.Errorf("the task is %s with worker %s (session %s); want pr-open with w1 (w1-session)", task.Status(), task.WorkerJob(), task.Get("worker_session"))
			}
			if after := f.branchState(t); after != before {
				t.Errorf("the retarget changed the branch or worktree to\n%s\nfrom\n%s", after, before)
			}
			if exists(filepath.Join(f.worktree(), ".env.local")) {
				t.Error("the retarget copied .env.local into the worktree")
			}
		})
	}
}

// While crew restack retargets a PR, another crew command takes the ledger
// lock at once, and what it writes stays.
func TestNoCrewCommandWaitsOnARetarget(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	var landed func()
	f.whileRuns([]string{"gh", "pr", "edit", testPR, "--base"}, func() { landed = f.logMeanwhile(t, task) })
	if err := f.restack(); err != nil {
		t.Fatalf("restack: %v", err)
	}
	if landed == nil {
		t.Fatal("restack never retargeted the PR")
	}
	landed()
	if task.Get("pr_base") != "main" {
		t.Errorf("pr_base %q after the retarget, want main", task.Get("pr_base"))
	}
}

// Once GitHub has retargeted the PR, crew restack records what it did from the
// ledger as it is then: a task moved to another base meanwhile has its PR's
// target recorded and a retarget to its new base still due, and a task that
// left pr-open, or has another PR, gets nothing recorded of it.
func TestARetargetRecordsWhatGitHubDidFromTheLedgerAsItIsThen(t *testing.T) {
	for _, c := range []struct {
		name         string
		meanwhile    func(t *testing.T, f testCrew, task Task)
		prBase, sent string // the task's pr_base and retarget_sent after
		due          string // the retarget crew says is due after
	}{
		{"moved to another base", func(t *testing.T, f testCrew, task Task) {
			gitRepo{t, f.repo}.git("push", "-q", "origin", "origin/main:refs/heads/agent/other")
			if err := task.Set("base", "agent/other"); err != nil {
				t.Error(err)
			}
		}, "main", "main", "PR targets main, not agent/other"},
		{"set back to its worker", func(t *testing.T, f testCrew, task Task) {
			if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
				t.Error(err)
			}
		}, "agent/old", "", "PR targets agent/old, not main"},
		{"given another PR", func(t *testing.T, f testCrew, task Task) {
			if err := task.Set("pr", "https://github.com/o/r/pull/99"); err != nil {
				t.Error(err)
			}
		}, "agent/old", "", "PR targets agent/old, not main"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, task, _ := handedOverForRetarget(t, "agent/old")
			f.whileRuns([]string{"gh", "pr", "edit", testPR, "--base"}, func() {
				other := f.another()
				defer other.unlock()
				if err := other.lock(); err != nil {
					t.Error(err)
					return
				}
				c.meanwhile(t, f, task)
			})
			if err := f.restack(); err != nil {
				t.Fatalf("restack: %v", err)
			}
			if got := f.fakes.gh.PRs[0].Base; got != "main" {
				t.Fatalf("the PR targets %s, want main", got)
			}
			if pb, sent := task.Get("pr_base"), task.Get("retarget_sent"); pb != c.prBase || sent != c.sent {
				t.Errorf("pr_base %q, retarget_sent %q; want %q and %q", pb, sent, c.prBase, c.sent)
			}
			if due := f.branches("p").retargetReason(task, f.repo); due != c.due {
				t.Errorf("crew says %q is due, want %q", due, c.due)
			}
		})
	}
}

// A retarget is recorded in whatever status the task has, as long as it's the
// same once GitHub has answered: which statuses a retarget may start in is the
// caller's to say.
func TestARetargetIsRecordedInAnyStatusThatStaysTheSame(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
		t.Fatal(err)
	}
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.lock(); err != nil {
		t.Fatal(err)
	}
	defer f.unlock()

	recorded, refused, err := f.retargetAndRecord(p, task, "PR targets agent/old, not main", "main")
	if !recorded || refused != nil || err != nil {
		t.Fatalf("retargetAndRecord = %v, %v, %v; want it recorded", recorded, refused, err)
	}
	if pb, sent := task.Get("pr_base"), task.Get("retarget_sent"); pb != "main" || sent != "main" {
		t.Errorf("pr_base %q, retarget_sent %q; want main for both", pb, sent)
	}
}

// A retarget leaves what the task recorded for its PR, so the next hand-over,
// against the PR's new base, writes the same body.
func TestAHandOverAfterARetargetWritesTheSameBody(t *testing.T) {
	f, task, body := handedOverForRetarget(t, "agent/old")
	if err := restackByWorker(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("restack: %v", err)
	}
	f.unlock()
	f.fakes.gh.PRs[0].Body = ""
	// A review round takes the task out of pr-open.
	if err := task.SetStatus(AddressingFeedback, "test"); err != nil {
		t.Fatal(err)
	}
	if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("hand-over after the retarget: %v", err)
	}
	f.unlock()
	if got := f.fakes.gh.PRs[0].Body; got != body {
		t.Errorf("the next hand-over wrote the PR body\n%s\nwant\n%s", got, body)
	}
}

// After a retarget crew made, the worker's next round resumes the worker's own
// session, as it would had there been no retarget.
func TestARoundAfterARetargetResumesTheWorker(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	f.resumable(t, task)
	if err := restackByWorker(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("restack: %v", err)
	}
	f.unlock()
	if err := task.Set("review_rounds", "1"); err != nil {
		t.Fatal(err)
	}
	f.workers("done", false)
	if _, _, err := f.followupInProcess(t, task, followupWith{}); err != nil {
		t.Fatalf("followup: %v", err)
	}
	if got := f.lastLaunch(t); !slices.Equal(got[:3], []string{"--resume", "w1-session", "--bg"}) {
		t.Errorf("claude ran with %q, want a resume of w1-session", got)
	}
}

// A retarget GitHub refuses records nothing, so it's still due, and goes
// through once GitHub takes it.
func TestRestackRecordsNoRetargetGitHubRefused(t *testing.T) {
	f, task, body := handedOverForRetarget(t, "agent/old")
	before := contents(t, task.Doc)
	f.fakes.gh.NoEdits = true

	err := restackByWorker(f.Crew, []string{testTask})
	f.unlock()
	want := "couldn't retarget 001-task's PR to main: GraphQL: Resource not accessible by integration (updatePullRequest)"
	if err == nil || err.Error() != want {
		t.Errorf("restack when gh pr edit fails = %v, want %q", err, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("the refused retarget changed the task file to\n%s\nfrom\n%s", after, before)
	}
	if got := f.branches("p").retargetReason(task, f.repo); got != "PR targets agent/old, not main" {
		t.Errorf("after the refusal, retargetReason = %q; want the retarget still due", got)
	}

	f.fakes.gh.NoEdits = false
	if err := restackByWorker(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("restack once GitHub takes it: %v", err)
	}
	f.unlock()
	if pr := f.fakes.gh.PRs[0]; pr.Base != "main" || pr.Body != body || len(f.fakes.claude.Launches) != 0 {
		t.Errorf("the PR targets %s with the body\n%s\nand %d session(s) started; want main, the body as written, and none", pr.Base, pr.Body, len(f.fakes.claude.Launches))
	}
}

// A retarget crew made isn't made again while it stands, unless --again: GitHub
// having the PR elsewhere since is someone's choice.
func TestRestackRetargetsOnceUnlessAgain(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	if err := restackByWorker(f.Crew, []string{testTask}); err != nil {
		t.Fatalf("restack: %v", err)
	}
	f.unlock()
	f.fakes.gh.PRs[0].Base = "agent/old"
	if err := task.Set("pr_base", "agent/old"); err != nil {
		t.Fatal(err)
	}
	err := restackByWorker(f.Crew, []string{testTask})
	if want := "crew has already retargeted 001-task's PR to main, or asked its worker to, yet it targets agent/old; retarget it again with --again"; err == nil || err.Error() != want {
		t.Errorf("a second restack = %v, want %q", err, want)
	}
	if err := restackByWorker(f.Crew, []string{testTask, "--again"}); err != nil {
		t.Fatalf("restack --again: %v", err)
	}
	f.unlock()
	if base := f.fakes.gh.PRs[0].Base; base != "main" {
		t.Errorf("after --again the PR targets %s, want main", base)
	}
}

// Two crew restacks, a tick's and one run by hand say, can both find a
// retarget due before either takes the lock. The second waits for the lock
// while the first makes it, then finds it made and leaves the PR alone.
func TestRetargetMadeMeanwhileIsLeftAlone(t *testing.T) {
	f, task, _ := handedOverForRetarget(t, "agent/old")
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	reason := f.branches("p").retargetReason(task, p.Repo())
	first, err := flock(f.path(".crew.lock"), 0, time.Sleep)
	if err != nil {
		t.Fatal(err)
	}
	// The first restack retargets the PR while the second waits for the lock,
	// then lets go of it.
	waited := false
	f.fakes.onSleep = func(time.Duration) {
		if waited {
			return
		}
		waited = true
		f.fakes.change(func() { f.fakes.gh.PRs[0].Base = "main" })
		for k, v := range map[string]string{"retarget_sent": "main", "pr_base": "main"} {
			if err := task.Set(k, v); err != nil {
				t.Error(err)
			}
		}
		first.Close()
	}
	f.fakes.gh.NoEdits = true // a second edit fails the test
	if err := f.retarget(p, task, reason, false); err != nil {
		t.Errorf("the second retarget = %v, want it to leave the PR alone", err)
	}
	if !waited {
		t.Error("the second retarget didn't wait for the lock")
	}
	f.unlock()
}

// A followup tells a worker whose branch here and origin's are different
// commits which way to bring them together. It offers a push over origin's
// only when the branch here holds every change origin's made since the two
// last shared one, judged by trees. A rebase onto a change next to the
// branch's lines still holds its work. So does a rebase of a commit and a
// later commit that rewrote its line. A merge of the base, a merge's own
// change or a revert on origin each count as a change to bring in, even when
// a rebase here took the change the revert undid.
func TestFollowupSaysHowToBringTheBranchAndOriginsTogether(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	g := gitRepo{t, f.worktree()}
	start := g.commit("start", "shared", "1\n2\n3\n4\n5\n6\n7\n")
	own := g.commit("own work", "shared", "1\n2\n3\n4\nfive\n6\n7\n")
	more := g.commit("more own work", "more", "more\n")
	g.git("checkout", "-q", "--detach", own)
	reverted := g.commit("revert own work on GitHub", "shared", "1\n2\n3\n4\n5\n6\n7\n")
	g.git("checkout", "-q", "--detach", start)
	nearby := g.commit("main changes a line near the branch's", "shared", "1\n2\nthree\n4\n5\n6\n7\n")
	g.git("update-ref", "refs/remotes/origin/main", nearby)
	g.git("cherry-pick", own)
	rebased := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "--detach", own)
	rewritten := g.commit("rewrite own work", "shared", "1\n2\n3\n4\nFIVE\n6\n7\n")
	g.git("checkout", "-q", "--detach", nearby)
	g.git("cherry-pick", own, rewritten)
	rebasedBoth := g.git("rev-parse", "HEAD")
	g.git("checkout", "-q", "--detach", own)
	g.git("merge", "-q", "--no-edit", nearby)
	updated := g.git("rev-parse", "HEAD")
	merged := g.amend("merge", "a change of the merge's own\n")
	g.git("checkout", "-q", testBranch)

	const (
		lacks = iota
		ahead
		holdsAll
	)
	for _, c := range []struct {
		name, here, there string
		says              int
	}{
		{"a suggestion applied on GitHub", own, more, lacks},
		{"a revert applied on GitHub", own, reverted, lacks},
		{"a revert applied on GitHub, and a rebase here of the change it undid", rebased, reverted, lacks},
		{"the base merged in on GitHub", own, updated, lacks},
		{"a merge only origin has, with a change of its own", own, merged, lacks},
		{"a commit only here", more, own, ahead},
		{"a rebase not yet pushed, onto a change next to the branch's", rebased, own, holdsAll},
		{"a rebase not yet pushed, of a commit and one that rewrites its line", rebasedBoth, rewritten, holdsAll},
	} {
		t.Run(c.name, func(t *testing.T) {
			g.git("reset", "-q", "--hard", c.here)
			g.git("update-ref", "refs/remotes/origin/"+testBranch, c.there)
			f.workers("done", false)
			if _, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"}); err != nil {
				t.Fatalf("followup refused: %v", err)
			}
			h, o := cut(c.here, 12), cut(c.there, 12)
			want := "Your branch " + testBranch + " and origin's disagree: it's at " + h + " here and at " + o + " on origin, as last fetched."
			switch c.says {
			case lacks:
				want += " Origin's holds changes yours doesn't: compare its commits (`git log --oneline " + h + ".." + o + "`) with yours, bring those changes in before you push, and push nothing whose lease would drop them."
			case ahead:
				want += " Yours builds on origin's, so once it's ready, push it with `git push`."
			case holdsAll:
				want += " Yours holds every change origin's does (a rebase not yet pushed, say), so once it's ready, push it over origin's with `crew force-push " + testTask + " " + c.there + "`."
			}
			prompt := f.lastPrompt(t)
			if !strings.HasSuffix(prompt, "carry on "+want) {
				t.Errorf("followup's prompt is\n%s\nwant it to end with the note and\n%s", prompt, want)
			}
			if c.says != holdsAll && strings.Contains(prompt, "crew force-push") {
				t.Errorf("followup's prompt offers a push over origin's:\n%s", prompt)
			}
		})
	}
}

// A followup says nothing of origin's branch when the branch here is the same
// commit.
func TestFollowupSaysNothingOfABranchThatAgreesWithOrigins(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	own := gitRepo{t, f.worktree()}.commit("own work", "own", "own\n")
	gitRepo{t, f.repo}.git("update-ref", "refs/remotes/origin/"+testBranch, own)
	f.workers("done", false)
	if _, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"}); err != nil {
		t.Fatalf("followup refused: %v", err)
	}
	if prompt := f.lastPrompt(t); strings.Contains(prompt, "disagree") {
		t.Errorf("followup's prompt is\n%s\nwant nothing of the branches disagreeing", prompt)
	}
}
