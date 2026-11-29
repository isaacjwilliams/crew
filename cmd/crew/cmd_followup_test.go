package main

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// followupCrew is a home that runs the crew, with a git repo of its own, and
// project p cloned at repo: its origin is a bare repo holding main and the
// task's branch, agent/task, and its worktrees go under work. Fakes stand in
// for claude, gh and wt, and PATH holds git alone, so a command crew runs
// without the fakes fails the test.
type followupCrew struct {
	*Crew
	repo, work string
	fakes      *fakes
}

// The task followupCrew.task writes, and its branch.
const (
	followupTask   = "001-task"
	followupBranch = "agent/task"
)

func newFollowupCrew(t *testing.T, tool string) followupCrew {
	t.Helper()
	onlyGitOnPath(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	for _, k := range []string{"GIT_AUTHOR_NAME", "GIT_COMMITTER_NAME"} {
		t.Setenv(k, "t")
	}
	for _, k := range []string{"GIT_AUTHOR_EMAIL", "GIT_COMMITTER_EMAIL"} {
		t.Setenv(k, "t@t")
	}

	fakes := newFakes(t)
	c := &Crew{Home: t.TempDir(), Host: "here", tools: tools{fake: fakes}}
	defaults, err := os.ReadFile("../../config/defaults.env")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, c, string(defaults), "config", "defaults.env")
	writeFile(t, c, "{}\n", "config", "worker-settings.json")
	writeFile(t, c, "here\n", "host")
	if c.Settings, err = sharedSettings(c.Home); err != nil {
		t.Fatal(err)
	}

	origin, repo := t.TempDir(), filepath.Join(t.TempDir(), "repo")
	runIn(t, origin, "git", "init", "-q", "--bare", "-b", "main")
	runIn(t, origin, "git", "clone", "-q", origin, repo)
	g := gitRepo{t, repo}
	g.git("commit", "-q", "--allow-empty", "-m", "init")
	g.git("push", "-q", "origin", "HEAD:main", "HEAD:"+followupBranch)
	g.git("fetch", "-q", "origin")

	f := followupCrew{Crew: c, repo: repo, work: t.TempDir(), fakes: fakes}
	writeFile(t, c, "REPO="+repo+"\nWORK_ROOT="+f.work+"\nDEFAULT_BRANCH=main\nWORKTREE_TOOL="+tool+"\n", "projects", "p", "project.env")
	runIn(t, c.Home, "git", "init", "-q")
	runIn(t, c.Home, "git", "add", "-A")
	runIn(t, c.Home, "git", "commit", "-qm", "home")
	return f
}

// onlyGitOnPath leaves git the only command on PATH, so crew finds no claude,
// gh or wt but the fakes.
func onlyGitOnPath(t *testing.T) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

// worktree is where this machine keeps the task's worktree.
func (f followupCrew) worktree() string { return filepath.Join(f.work, "p", followupTask) }

// task writes the task, a working one with a worker, job w1, whose worktree is
// on this machine, then changes or adds the front matter lines given.
func (f followupCrew) task(t *testing.T, fields ...string) Task {
	t.Helper()
	if _, err := os.Stat(f.worktree()); err != nil {
		runIn(t, f.repo, "git", "worktree", "add", "-q", f.worktree(), followupBranch)
	}
	base := []string{"project: p", "status: working", "base: main", "branch: " + followupBranch, "worktree: " + f.worktree(),
		"worker_name: crew-p-" + followupTask, "worker_job: w1", "worker_session: w1-session"}
	task := reportTask(t, f.Crew, "p", followupTask, false, base...)
	for _, field := range fields {
		k, v, _ := strings.Cut(field, ": ")
		if err := task.Set(k, v); err != nil {
			t.Fatal(err)
		}
	}
	return task
}

// workers has claude agents list w1 alone, in state, with its process open or
// not.
func (f followupCrew) workers(state string, open bool) {
	w := fakeJob{ID: "w1", State: state, SessionID: "w1-session", Open: open}
	if open {
		w.Status = "busy"
	}
	f.fakes.claude.Jobs = []fakeJob{w}
}

// claudeSays has every claude launch print out alone and exit with code.
func (f followupCrew) claudeSays(out string, code int) {
	f.fakes.claude.LaunchSays, f.fakes.claude.LaunchExit = out, code
}

// lastLaunch is the arguments of claude's last launch.
func (f followupCrew) lastLaunch(t *testing.T) []string {
	t.Helper()
	ls := f.fakes.claude.Launches
	if len(ls) == 0 {
		t.Fatal("claude launched nothing")
	}
	return ls[len(ls)-1]
}

// lastPrompt is the prompt of claude's last launch.
func (f followupCrew) lastPrompt(t *testing.T) string {
	t.Helper()
	l := f.lastLaunch(t)
	return l[len(l)-1]
}

// resumable records the task's worker as one followup would resume: started by
// the launcher followup builds now.
func (f followupCrew) resumable(t *testing.T, task Task) {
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
func (f followupCrew) followupInProcess(t *testing.T, task Task, with followupWith) (followupSent, []string, error) {
	t.Helper()
	said := watchTerminal(t)
	sent, warnings, err := runInProcess(f.Crew, func(op *Crew) (followupSent, error) { return op.followup(task, with) })
	if out := said(); out != "" {
		t.Errorf("followup wrote to the terminal:\n%s", out)
	}
	lock, lockErr := flock(f.path(".crew.lock"), 0)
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
	f := newFollowupCrew(t, "git")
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
	f := newFollowupCrew(t, "git")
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
	f := newFollowupCrew(t, "git")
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
	f := newFollowupCrew(t, "git")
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
	f := newFollowupCrew(t, "git")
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
		{"yes", "Reply to each comment in those rounds with `crew reply`."},
		{"no", "Don't reply to the comments on the PR: this project has REPLY_TO_THREADS off."},
	} {
		t.Run("REPLY_TO_THREADS="+tc.replies, func(t *testing.T) {
			f := newFollowupCrew(t, "git")
			writeFile(t, f.Crew, "REPO="+f.repo+"\nWORK_ROOT="+f.work+"\nDEFAULT_BRANCH=main\nWORKTREE_TOOL=git\nREPLY_TO_THREADS="+tc.replies+"\n", "projects", "p", "project.env")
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
			f := newFollowupCrew(t, "git")
			f.workers("done", false)
			task := f.task(t, "status: pr-open")
			for _, s := range []Status{askedIn, NeedsInput} {
				if err := task.SetStatus(s); err != nil {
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
	f := newFollowupCrew(t, "git")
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

// A launched session that never writes its prompt is slow, not failed: after
// 30 seconds followup records it and carries on. One that never even shows in
// claude agents is recorded as its job alone, with a warning.
func TestFollowupWaitsThirtySecondsForALaunch(t *testing.T) {
	for _, tc := range []struct {
		name     string
		never    func(*fakeClaude)
		session  string
		warnings []string
	}{
		{name: "for its prompt", never: func(c *fakeClaude) { c.NeverPrompted = true }, session: "00000001-fake"},
		{name: "for its session", never: func(c *fakeClaude) { c.NeverListed = true }, warnings: []string{
			"job 00000001 hasn't reported its session after 30s, so crew can't confirm it started or record its session; check 'claude agents', then record its session as worker_session in "}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFollowupCrew(t, "git")
			f.workers("done", false)
			task := f.task(t)
			tc.never(&f.fakes.claude)
			sent, warnings, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
			if err != nil {
				t.Fatalf("followup refused: %v", err)
			}
			if f.fakes.slept != 30*time.Second {
				t.Errorf("followup waited %v for the launch, want 30s", f.fakes.slept)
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
		setup  func(f followupCrew)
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
			want: "worker w1 is busy (working). crew tick sends round 2 once it's free"},
		{name: "a finished task", fields: []string{"status: merged"}, state: "done",
			want: "001-task is merged; not resuming its worker"},
		{name: "a finished task whose worker is busy", fields: []string{"status: merged"}, state: "working", open: true,
			want: "001-task is merged; not resuming its worker"},
		{name: "a finished task in a paused project", fields: []string{"status: merged"}, state: "done",
			setup: func(f followupCrew) { writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused") },
			want:  "001-task is merged; not resuming its worker"},
		{name: "a paused project", setup: func(f followupCrew) { writeFile(t, f.Crew, "by: crew pause\n", "projects", "p", "paused") }, state: "done",
			want: "p is paused; 'crew resume --project p' lets its work go on"},
		{name: "a machine that doesn't run the crew", setup: func(f followupCrew) { writeFile(t, f.Crew, "laptop\n", "host") }, state: "done",
			want: "crew runs on laptop; this machine can only read (crew host up --take moves it here)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFollowupCrew(t, "git")
			f.workers(tc.state, tc.open)
			task := f.task(t, tc.fields...)
			if tc.setup != nil {
				tc.setup(f)
			}
			_, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
			refused(t, err)
			if err.Error() != tc.want {
				t.Errorf("followup said %q, want %q", err, tc.want)
			}
			if ask := f.noteRefusal(task); ask == nil || ask.Error() != err.Error() {
				t.Errorf("asked first, followup said %v, want %q", ask, err)
			}
		})
	}
}

func TestFollowupWhenClaudeStartsNoSession(t *testing.T) {
	f := newFollowupCrew(t, "git")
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
	f := newFollowupCrew(t, "git")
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
	f := newFollowupCrew(t, "git")
	f.claudeSays("backgrounded · not/a/job · stub", 0)
	task := f.task(t)
	_, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
	var unrecorded unrecordedSession
	if !errors.As(err, &unrecorded) || unrecorded.output != "backgrounded · not/a/job · stub" {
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
			f := newFollowupCrew(t, tool)
			f.workers("done", false)
			task := f.task(t, "worktree: /elsewhere/"+followupTask)
			runIn(t, f.repo, "git", "worktree", "remove", f.worktree())
			runIn(t, f.repo, "git", "branch", "-D", followupBranch)
			sent, _, err := f.followupInProcess(t, task, followupWith{note: "carry on"})
			if err != nil {
				t.Fatalf("followup refused: %v", err)
			}
			if want := "recreated worktree from origin/" + followupBranch; sent.worktree != want {
				t.Errorf("followup says the worktree came back %q, want %q", sent.worktree, want)
			}
			if task.Worktree() != f.worktree() || !isDir(f.worktree()) {
				t.Errorf("the worktree is %q (made: %v), want %s", task.Worktree(), isDir(f.worktree()), f.worktree())
			}
			if log := task.Section("## Log"); !strings.Contains(log, "recreated worktree from origin/"+followupBranch) {
				t.Errorf("the Log doesn't say how the worktree came back:\n%s", log)
			}
		})
	}
}

// A task whose worktree isn't here and can't be made: git finds its branch
// checked out elsewhere, and wt has hooks that need approval.
func TestFollowupWhenTheWorktreeCantBeMade(t *testing.T) {
	for tool, want := range map[string]string{
		"git":       "git couldn't create the worktree: fatal: '" + followupBranch + "' is already used by worktree at",
		"worktrunk": "✗ Cannot prompt for approval in non-interactive environment",
	} {
		t.Run(tool, func(t *testing.T) {
			f := newFollowupCrew(t, tool)
			f.workers("done", false)
			task := f.task(t, "worktree: /elsewhere/"+followupTask)
			runIn(t, f.repo, "git", "worktree", "remove", f.worktree())
			if tool == "git" {
				runIn(t, f.repo, "git", "worktree", "add", "-q", filepath.Join(t.TempDir(), "other"), followupBranch)
			} else {
				runIn(t, f.repo, "git", "branch", "-D", followupBranch)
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
	onlyGitOnPath(t)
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
	return (&Crew{Home: t.TempDir(), tools: tools{fake: fakes}}).agents()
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
	task := Task{docWith(t, "---\nid: 001-a\nstatus: working\n---\n# a\n\n## Open questions\n\n## Log\n")}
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
	task := Task{docWith(t, "---\nid: 001-a\nstatus: working\n---\n# a\n\n## Open questions\n\n## Log\n")}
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
