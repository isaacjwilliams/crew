package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// busyLead is a goal lead mid-turn, as claude agents lists it.
func busyLead(job string) fakeJob {
	return fakeJob{ID: job, State: "working", Status: "busy", SessionID: job + "-session", Open: true}
}

// idleLead is a goal lead whose turn has ended, with its process still open.
func idleLead(job string) fakeJob {
	return fakeJob{ID: job, State: "idle", SessionID: job + "-session", Open: true}
}

// closedLead is an idle goal lead whose process has closed too.
func closedLead(job string) fakeJob {
	return fakeJob{ID: job, State: "idle", SessionID: job + "-session"}
}

// goalLed makes goal id of the project p, whose goal lead runs as lead. A
// zero lead is a goal with none.
func (f testCrew) goalLed(t *testing.T, id string, status GoalStatus, lead fakeJob) Goal {
	t.Helper()
	writeFile(t, f.Crew, "{}\n", "lead", ".claude", "settings.json")
	writeFile(t, f.Crew, fmt.Sprintf("---\nid: %s\nproject: p\nstatus: %s\nlead_job: %s\nlead_session: %s\n---\n# g\n\n## Goal\n> Do it.\n\n## Log\n", id, status, lead.ID, lead.SessionID),
		"projects", "p", "goals", id+".md")
	if lead.ID != "" {
		f.fakes.claude.Jobs = append(f.fakes.claude.Jobs, lead)
	}
	return Goal{Doc{Path: f.path("projects", "p", "goals", id+".md")}}
}

// goalTask makes testCrew's task one of goal 001-g, which is running, and
// whose goal lead g1 is closed: crew goal followup can send it what's waiting.
func (f testCrew) goalTask(t *testing.T) (Goal, Task) {
	t.Helper()
	g := f.goalLed(t, "001-g", GoalRunning, closedLead("g1"))
	return g, f.task(t, "goal: 001-g")
}

// resumableGoalLead makes goal 001-g with a closed goal lead, g1, and records it as
// started by the launcher goal followup builds now, so a relaunch with that launcher
// resumes it. It returns both.
func (f testCrew) resumableGoalLead(t *testing.T) (Goal, launcher) {
	t.Helper()
	ownHome(t)
	g := f.goalLed(t, "001-g", GoalRunning, closedLead("g1"))
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	start, err := f.launchGoalLead(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Set("lead_fingerprint", start.fingerprint); err != nil {
		t.Fatal(err)
	}
	return g, start
}

// leadsCheckout makes the checkout g's goal lead works in, as goal start does, and
// records it. It's a worktree of the repo, so git would let crew remove it.
func (f testCrew) leadsCheckout(t *testing.T, g Goal) string {
	t.Helper()
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	checkout := goalCheckout(p, g)
	if err := p.detachedCheckout(checkout); err != nil {
		t.Fatal(err)
	}
	if err := g.Set("checkout", checkout); err != nil {
		t.Fatal(err)
	}
	return checkout
}

// opened opens a question on the task, as crew ask, crew feedback or crew ci-fix
// would, and returns its ID.
func opened(t *testing.T, task Task, q Question) string {
	t.Helper()
	rs, err := task.ask("test", q)
	if err != nil {
		t.Fatal(err)
	}
	return rs[0].ID
}

// sentToGoalLead is the IDs of the questions the task's records say were sent
// to the goal lead, one for each record, oldest first.
func sentToGoalLead(t *testing.T, task Task) []string {
	t.Helper()
	records, err := task.Records()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, r := range records {
		if r.Routed() != nil {
			ids = append(ids, r.Routed().Question)
		}
	}
	return ids
}

// A goal lead is sent its workers' questions, a split proposal and a nudge
// question among them, each once, and it's recorded as sent: a question whose
// item was ticked by hand is still open, so it goes too. A collaborator's
// comment and red CI wait on the user, so they aren't sent. Sending settles
// none of them.
func TestGoalFollowupRecordsTheQuestionsItSent(t *testing.T) {
	ownHome(t)
	f := newTestCrew(t, "git")
	g, task := f.goalTask(t)
	worker := func(text string) Question {
		return Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: text}
	}
	header := opened(t, task, worker("Which header style? A or B."))
	split := opened(t, task, Question{Kind: QuestionSplit, Asker: "worker", For: "goal-lead", Text: "Split the branch in two?"})
	nudge := opened(t, task, Question{Kind: QuestionNudge, Asker: "crew", For: "lead", Text: "Its worker's turn ended mid-task: stuck or done?"})
	commented := opened(t, task, worker("Which API? <!-- the old one\n-->"))
	ticked := opened(t, task, worker("Ticked by hand?"))
	opened(t, task, Question{Kind: QuestionCollaborator, Asker: "@bob", For: "user", Text: "@bob commented on PR #12\n> Can it page?"})
	opened(t, task, Question{Kind: QuestionRedCI, Asker: "crew", For: "user", Head: "ccc3333",
		Text: "CI is still red on ccc3333 after 2 CI rounds the branch caused (MAX_CI_FIXES=2): test. Look at it yourself, or tell the worker to try again."})
	writeFile(t, f.Crew, strings.Replace(contents(t, task.Doc), "- [ ] Ticked by hand?", "- [x] Ticked by hand?", 1), "projects", "p", "tasks", testTask+".md")

	if err := f.goalFollowup(g); err != nil {
		t.Fatal(err)
	}
	if got, want := sentToGoalLead(t, task), []string{header, split, nudge, commented, ticked}; !slices.Equal(got, want) {
		t.Errorf("recorded as sent %v; want the worker's, the split proposal, the nudge, the comment-opened item and the one ticked by hand, %v", got, want)
	}

	f.fakes.claude.Jobs = []fakeJob{{ID: "g1", State: "idle", SessionID: "g1-session"}}
	port := opened(t, task, worker("Which port?"))
	if err := f.goalFollowup(g); err != nil {
		t.Fatal(err)
	}
	if got, want := sentToGoalLead(t, task), []string{header, split, nudge, commented, ticked, port}; !slices.Equal(got, want) {
		t.Errorf("after a new question, recorded as sent %v; want each question once, the new one last, %v", got, want)
	}
	questions, err := task.Questions()
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range questions {
		if !q.Open() {
			t.Errorf("question %s (%s) was settled; sending it should leave it open", q.ID, q.Question().Kind)
		}
	}
}

// An origin that never answers holds up what a goal lead is sent only for as long as crew
// takes to find that out: crew tick sends it before it reaches the next project.
func TestGoalFollowupGoesOnWhenOriginNeverAnswers(t *testing.T) {
	ownHome(t)
	f := newTestCrew(t, "git")
	g, task := f.goalTask(t)
	asked := opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which port?"})
	gitRepo{t, f.repo}.git("remote", "set-url", "origin", "http://"+silentServer(t)+"/r.git")
	shorten(t, &gitLsRemoteLimit, 300*time.Millisecond)
	shorten(t, &gitFetchLimit, 20*time.Second)

	began := time.Now()
	if err := f.goalFollowup(g); err != nil {
		t.Fatal(err)
	}
	finishedNear(t, time.Since(began), gitLsRemoteLimit)
	if got := sentToGoalLead(t, task); !slices.Equal(got, []string{asked}) {
		t.Errorf("recorded as sent %v, want %v", got, []string{asked})
	}
}

// A question the goal lead handed on waits on the user, so it isn't sent to the
// goal lead, even when it was never sent there before: only the open ones that
// wait on the goal lead go.
func TestGoalFollowupLeavesAHandedOnQuestionToTheUser(t *testing.T) {
	ownHome(t)
	f := newTestCrew(t, "git")
	g, task := f.goalTask(t)
	header := opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which header style?"})
	add(t, task, Record{Payload: &HandedOn{Question: header, Why: "it's the user's call"}})
	port := opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which port?"})

	if err := f.goalFollowup(g); err != nil {
		t.Fatal(err)
	}
	if got, want := sentToGoalLead(t, task), []string{port}; !slices.Equal(got, want) {
		t.Errorf("recorded as sent %v; want only the question that waits on the goal lead, %v", got, want)
	}
}

// An item typed under Open questions by hand has no record, so it's no question
// for the goal lead.
func TestUnroutedQuestionsLeaveOutItemsTypedByHand(t *testing.T) {
	task := learnTask(t, "---\nstatus: needs-input\ngoal: 001-g\n---\n## Open questions\n- [ ] Which way? A or B.\n\n## Log\n")
	if ids, err := unroutedQuestions(task); len(ids) > 0 || err != nil {
		t.Errorf("unroutedQuestions = %v, %v; want none", ids, err)
	}
}

// Before crew migrate, crew can't read a task's questions, so it sends the goal
// lead none of them, and says why. Once migrated, a question asked in the
// window is sent, once.
func TestGoalFollowupSendsQuestionsOnceMigrated(t *testing.T) {
	ownHome(t)
	f := newTestCrew(t, "git")
	g, task := f.goalTask(t)
	header := opened(t, task, Question{Kind: QuestionWorker, Asker: "worker", For: "goal-lead", Text: "Which header style?"})
	format := ledgerFormatPath(task.projectDir())
	written, err := os.ReadFile(format)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(format); err != nil {
		t.Fatal(err)
	}

	said := watchTerminal(t)
	err = f.goalFollowup(g)
	out := said()
	var quiet *exitError
	if !errors.As(err, &quiet) || quiet.code != 3 || len(f.fakes.claude.Launches) != 0 {
		t.Fatalf("followup before migrate gave %v after %d launch(es); want nothing sent", err, len(f.fakes.claude.Launches))
	}
	if !strings.Contains(out, "its questions are sent once crew can read them") || !strings.Contains(out, "crew migrate") {
		t.Errorf("followup before migrate said:\n%s\nwant why the questions wait, naming crew migrate", out)
	}

	if err := os.WriteFile(format, written, 0o644); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.fakes.claude.Jobs = []fakeJob{{ID: "g1", State: "idle", SessionID: "g1-session"}}
		said = watchTerminal(t)
		err = f.goalFollowup(g)
		said()
		if err != nil && !errors.As(err, &quiet) {
			t.Fatal(err)
		}
	}
	if len(f.fakes.claude.Launches) != 1 || !slices.Equal(sentToGoalLead(t, task), []string{header}) {
		t.Errorf("once migrated, followup twice launched %d time(s) and recorded %v as sent; want the question sent once, %s", len(f.fakes.claude.Launches), sentToGoalLead(t, task), header)
	}
}

// A goal's done spike is sent to its goal lead once, whether a lead dismissed
// it before then or after: dismissing it only takes it off crew status.
func TestGoalFollowupSendsADoneSpikeOnceDismissedOrNot(t *testing.T) {
	for _, dismissedFirst := range []bool{false, true} {
		ownHome(t)
		f := newTestCrew(t, "git")
		g, task := f.goalTask(t)
		task.Set("kind", "spike")
		task.Set("status", "done")
		add(t, task, Record{Payload: &Concluded{"yes, by cursor"}})
		followup := func() {
			t.Helper()
			f.fakes.claude.Jobs = []fakeJob{{ID: "g1", State: "idle", SessionID: "g1-session"}}
			said := watchTerminal(t)
			err := f.goalFollowup(g)
			said()
			if quiet := (*exitError)(nil); err != nil && !errors.As(err, &quiet) {
				t.Fatal(err)
			}
		}
		if dismissedFirst {
			add(t, task, Record{Payload: &Dismissed{}})
			followup()
		} else {
			followup()
			add(t, task, Record{Payload: &Dismissed{}})
		}
		followup()
		if n := len(f.fakes.claude.Launches); n != 1 || !strings.Contains(strings.Join(f.fakes.claude.Launches[0], " "), testTask+" reported: yes, by cursor") {
			t.Errorf("dismissed first %v: followup twice launched %d time(s), %q; want the spike's report sent once", dismissedFirst, n, f.fakes.claude.Launches)
		}
	}
}

func TestAGoalFinishesOnceItsSpikeIsDelivered(t *testing.T) {
	eachSpike(t, func(t *testing.T, f testCrew, g Goal, _ Task, delivered bool) {
		if finished := f.goalFinished(g); finished != delivered {
			t.Errorf("its goal is finished: %v, want %v", finished, delivered)
		}
	})
}

// When claude agents can't list the sessions, crew can't tell whether the goal
// lead is busy, so goal followup sends it nothing and records nothing.
func TestGoalFollowupRefusesWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		t.Run(b.name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			g, _ := f.goalTask(t)
			if err := g.Set("unsent_notes", "1"); err != nil {
				t.Fatal(err)
			}
			b.breaks(f.fakes)
			before := contents(t, g.Doc)

			err := f.goalFollowup(g)
			if want := "not sending goal 001-g's lead anything, since crew can't tell whether it's busy: " + b.says; err == nil || err.Error() != want {
				t.Errorf("goal followup said %v, want %q", err, want)
			}
			f.sessionsLeftAlone(t)
			if after := contents(t, g.Doc); after != before {
				t.Errorf("goal followup changed the goal file to\n%s\nfrom\n%s", after, before)
			}
		})
	}
}

// When claude agents can't list the sessions, crew can't tell whether the goal
// lead is still running, so goal done and goal abandon leave the goal, its
// lead and its checkout as they are.
func TestGoalLeftAsItIsWhileClaudeCantListTheSessions(t *testing.T) {
	for _, b := range brokenListings {
		for name, retire := range map[string]func(*Crew, Goal) error{"done": (*Crew).goalDone, "abandon": (*Crew).goalAbandon} {
			t.Run(b.name+", "+name, func(t *testing.T) {
				f := newTestCrew(t, "git")
				g, _ := f.goalTask(t)
				f.task(t, "goal: 001-g", "status: merged")
				checkout := f.leadsCheckout(t, g)
				b.breaks(f.fakes)
				before := contents(t, g.Doc)

				err := retire(f.Crew, g)
				if want := "left goal 001-g as it is, since crew can't tell whether goal lead g1 is still running: " + b.says; err == nil || err.Error() != want {
					t.Errorf("goal %s said %v, want %q", name, err, want)
				}
				f.sessionsLeftAlone(t)
				if !isDir(checkout) {
					t.Errorf("goal %s removed the goal lead's checkout", name)
				}
				if after := contents(t, g.Doc); after != before {
					t.Errorf("goal %s changed the goal file to\n%s\nfrom\n%s", name, after, before)
				}
			})
		}
	}
}

// A goal lead whose process won't close may still be at work in the checkout, so
// goal done and goal abandon leave the goal and its checkout as they are.
func TestGoalLeftAsItIsWhileItsLeadWontStop(t *testing.T) {
	for name, retire := range map[string]func(*Crew, Goal) error{"done": (*Crew).goalDone, "abandon": (*Crew).goalAbandon} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			stuck := idleLead("g1")
			stuck.Stuck = true
			g := f.goalLed(t, "001-g", GoalRunning, stuck)
			f.task(t, "goal: 001-g", "status: merged")
			checkout := f.leadsCheckout(t, g)
			before := contents(t, g.Doc)

			err := retire(f.Crew, g)
			if want := "goal lead g1 is still running; stop it in claude agents, then try again"; err == nil || err.Error() != want {
				t.Errorf("goal %s said %v, want %q", name, err, want)
			}
			if f.fakes.claude.job("g1") == nil || !isDir(checkout) {
				t.Errorf("goal %s removed the goal lead's job or checkout", name)
			}
			if after := contents(t, g.Doc); after != before {
				t.Errorf("goal %s changed the goal file to\n%s\nfrom\n%s", name, after, before)
			}
		})
	}
}

// goal done and goal abandon end what the goal lead left running in its checkout, which
// outlives its process.
func TestAFinishedGoalLeavesNothingRunningInItsCheckout(t *testing.T) {
	t.Parallel()
	for name, retire := range map[string]func(*Crew, Goal) error{"done": (*Crew).goalDone, "abandon": (*Crew).goalAbandon} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			g := f.goalLed(t, "001-g", GoalRunning, idleLead("g1"))
			f.task(t, "goal: 001-g", "status: merged")
			checkout := t.TempDir()
			if err := g.Set("checkout", checkout); err != nil {
				t.Fatal(err)
			}
			exited := startIn(t, checkout, "exec "+sleepPath+" 60")

			if err := retire(f.Crew, g); err != nil {
				t.Fatal(err)
			}
			select {
			case <-exited:
			case <-time.After(10 * time.Second):
				t.Error("the process it left in its checkout still runs")
			}
		})
	}
}

// When no goal lead starts, the goal stays a draft that goal start can take again.
// It also stays a draft when claude started one that crew can't record.
func TestGoalStaysADraftWhenItsLeadDoesntStart(t *testing.T) {
	for name, c := range map[string]struct {
		output string // what claude prints
		exit   int
		says   string
	}{
		"claude refuses": {"Error: out of credits", 1, "could not start the goal lead; claude said:\nError: out of credits"},
		"crew can't record it": {"backgrounded · not/a/job · fake", 0,
			"claude started a session but crew can't read its job ID from this output; find it in 'claude agents' and record it with 'crew set':\nbackgrounded · not/a/job · fake"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			g := f.goalLed(t, "001-g", GoalDraft, fakeJob{})
			f.claudeSays(c.output, c.exit)

			if err := f.goalStart(g); err == nil || err.Error() != c.says {
				t.Errorf("goal start said %v, want %q", err, c.says)
			}
			if g.Status() != GoalDraft || g.LeadJob() != "" {
				t.Errorf("the goal is %s, with goal lead %q, want a draft with none", g.Status(), g.LeadJob())
			}
		})
	}
}

// What a goal lead was to be sent waits for the next followup when no session
// starts, and the goal keeps the goal lead it records.
func TestGoalFollowupKeepsItsInputWhenNoSessionStarts(t *testing.T) {
	f := newTestCrew(t, "git")
	g, _ := f.resumableGoalLead(t)
	for key, value := range map[string]string{"unsent_notes": "1", "interrupted": "2026-12-30T10:00:00Z"} {
		if err := g.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	f.claudeSays("Error: out of credits", 1)

	if err, want := f.goalFollowup(g), "could not start a session; claude said:\nError: out of credits"; err == nil || err.Error() != want {
		t.Errorf("goal followup said %v, want %q", err, want)
	}
	for key, want := range map[string]string{"unsent_notes": "1", "interrupted": "2026-12-30T10:00:00Z", "lead_job": "g1", "lead_session": "g1-session"} {
		if got := g.Get(key); got != want {
			t.Errorf("goal followup left %s as %q, want %q", key, got, want)
		}
	}
}

// A pause that comes while crew makes the goal lead's checkout holds: no session starts,
// and what waits for the goal lead stays.
func TestNoGoalLeadStartsWhenPausedWhileItsCheckoutIsMade(t *testing.T) {
	for name, c := range map[string]struct {
		status GoalStatus
		lead   fakeJob
		run    func(*Crew, Goal) error
	}{
		"start":    {GoalDraft, fakeJob{}, (*Crew).goalStart},
		"followup": {GoalRunning, closedLead("g1"), (*Crew).goalFollowup},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			g := f.goalLed(t, "001-g", c.status, c.lead)
			if err := g.Set("unsent_notes", "1"); err != nil {
				t.Fatal(err)
			}
			gitHook(t, f.repo, "post-checkout", "echo 'by: crew pause' >'"+f.path("projects", "p", "paused")+"'")
			before := contents(t, g.Doc)

			if err, want := c.run(f.Crew, g), "p is paused; 'crew resume --project p' lets its work go on"; err == nil || err.Error() != want {
				t.Errorf("goal %s said %v, want %q", name, err, want)
			}
			f.sessionsLeftAlone(t)
			if after := contents(t, g.Doc); after != before {
				t.Errorf("goal %s changed the goal file to\n%s\nfrom\n%s", name, after, before)
			}
		})
	}
}

func TestGoalNoteTakesProjectOutOfTheNote(t *testing.T) {
	f := sharedNumbers(t)
	here := f.path("projects", "p", "goals", "001-here.md")
	there := f.path("projects", "q", "goals", "001-there.md")
	crewPrints(t, f.Crew, "goal", "note", "1", "--force", "was", "needed", "--project", "q")
	if got := lastLineOf(t, there, "## Decisions"); !strings.HasSuffix(got, "from the user: --force was needed") {
		t.Errorf("q's note: %q", got)
	}
	if got := lastLineOf(t, here, "## Decisions"); strings.Contains(got, "was needed") {
		t.Errorf("p's note: %q", got)
	}
}

// lastLineOf is the last line of the section of a ledger file that starts at
// heading.
func lastLineOf(t *testing.T, path, heading string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	_, section, _ := strings.Cut(string(b), heading+"\n")
	section, _, _ = strings.Cut(section, "\n## ")
	lines := strings.Split(strings.TrimSpace(section), "\n")
	return lines[len(lines)-1]
}
