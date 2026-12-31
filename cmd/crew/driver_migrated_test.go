package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Tasks that crew migrate put on a step, from the first tick once the project is
// resumed.

// migrated makes the task one that crew ran before the worker state machine, as old
// says, and has crew migrate put it on its step while the project is paused.
func (f testCrew) migrated(t *testing.T, task Task, old oldTask) {
	t.Helper()
	f.set(t, task, "base_sha", f.tipOf(t, "main"))
	for _, field := range old.fields {
		k, v, _ := strings.Cut(field, ": ")
		f.set(t, task, k, v)
	}
	if err := task.InsertBefore("## Log", roundsHeading+"\n"); err != nil {
		t.Fatal(err)
	}
	old.record(t, task)
	beforeSteps(t, f.Crew)
	f.inProcess = true
	pause(t, f, "p")
	if err := cmdMigrate(f.Crew, nil); err != nil {
		t.Fatal(err)
	}
	f.unlock()
	if err := cmdResume(f.Crew, []string{"--project", "p"}); err != nil {
		t.Fatal(err)
	}
	f.unlock()
}

// firstCall has crew tick start the task's driver, and runs it up to its first call,
// which a usage limit ends.
func (f testCrew) firstCall(t *testing.T, task Task) agent.Spec {
	t.Helper()
	f.startsADriver(t, task)
	a := watched(t, agenttest.EndsWith(limitOver))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	if len(a.started) != 1 {
		t.Fatalf("crew started %d calls, want one; the task is at %s, and drive.log holds\n%s", len(a.started), lastStep(t, task), f.driveLog(t))
	}
	return a.started[0]
}

// startsNothing checks that neither crew tick nor a driver has anything to do for the
// task.
func (f testCrew) startsNothing(t *testing.T, task Task) {
	t.Helper()
	if drivers := f.startsDrivers(t); len(drivers) != 0 {
		t.Errorf("the tick started the drivers %q, want none", drivers)
	}
	a := watched(t)
	a.starting = func(s agent.Spec) error {
		t.Fatalf("crew started a call, told\n%s", s.Prompt)
		return nil
	}
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
}

// lastAtWork gives the session on the task's record a transcript, whose last request, a big
// one, was that long ago.
func lastAtWork(t *testing.T, task Task, ago time.Duration) {
	t.Helper()
	path := filepath.Join("projects", "-home-me-work", task.Get("worker_session")+".jsonl")
	writeTranscript(t, os.Getenv("CLAUDE_CONFIG_DIR"), path, reply(time.Now().Add(-ago), 143_201, ""))
}

// reply is a transcript entry of an assistant reply written at at, whose
// request sent tokens of context: a few as input and cache write, the rest
// read from cache. Its message ID is the time.
func reply(at time.Time, tokens int, more string) string {
	return fmt.Sprintf(`{"type":"assistant","timestamp":%q,%s"message":{"id":"msg_%d","model":"claude-opus-5-5","usage":{"input_tokens":2,"cache_creation_input_tokens":1000,"cache_read_input_tokens":%d,"output_tokens":500}}}`,
		at.Format(time.RFC3339Nano), more, at.Unix(), tokens-1002) + "\n"
}

// The first call of a migrated task is a fresh session at its step, though the session on
// its record could still be resumed. It's told of the work on its branch, of the
// rounds it works on, and of each answer no session was sent.
func TestAMigratedTasksFirstCallStartsFresh(t *testing.T) {
	const pr, noPR = "pr: " + testPR, "pr: "
	const warm, cold = time.Minute, 9 * time.Hour
	toldA, toldB := answerTold("A?", "Yes to A?"), answerTold("B?", "Yes to B?")
	for name, c := range map[string]struct {
		oldTask
		idle   time.Duration // since its old session's last request
		step   worker.Caller
		rounds []int    // those it's told to start from; with none, it starts from the task
		told   []string // after the step's own prompt
	}{
		"working, its session warm": {oldTask{[]string{"status: working", noPR}, []oldCommand{dispatched}}, warm,
			worker.Implementing{}, nil, nil},
		"working, its session cold": {oldTask{[]string{"status: working", noPR}, []oldCommand{dispatched}}, cold,
			worker.Implementing{}, nil, nil},
		"a spike": {oldTask{[]string{"status: working", "kind: spike", noPR}, []oldCommand{dispatched}}, warm,
			worker.Trying{}, nil, nil},
		"every question answered": {
			oldTask{[]string{"status: needs-input", noPR}, []oldCommand{dispatched, asksUser("A?"), asksUser("B?"), waits, userAnswers("B?"), userAnswers("A?")}}, warm,
			worker.Implementing{}, nil, []string{toldA, toldB}},
		"a question answered, its PR open": {
			oldTask{[]string{"status: needs-input", pr}, []oldCommand{dispatched, asksUser("A?"), waits, userAnswers("A?")}}, warm,
			worker.Implementing{}, nil, []string{toldA}},
		"a round unsent": {
			oldTask{[]string{"status: pr-open", pr, "last_round_sent: 1"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, handedOff, commentsRound(2)}}, warm,
			worker.Answering{}, []int{2}, nil},
		"rounds sent in two followups": {
			oldTask{[]string{"status: addressing-feedback", pr, "last_round_sent: 2"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, commentsRound(2), followed}}, warm,
			worker.Answering{}, []int{1, 2}, nil},
		"a round's question answered": {
			oldTask{[]string{"status: needs-input", pr, "last_round_sent: 1"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, asksUser("A?"), waits, userAnswers("A?")}}, warm,
			worker.Answering{}, []int{1}, []string{toldA}},
		"a note's question answered": {
			oldTask{[]string{"status: needs-input", pr}, []oldCommand{dispatched, handedOff, resumedWorking, asksUser("A?"), waits, userAnswers("A?")}}, warm,
			worker.Answering{}, nil, []string{reasonTold(migratedAnswering), toldA}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := unreviewedTask(t, "2")
			lastAtWork(t, task, c.idle)
			f.migrated(t, task, c.oldTask)

			call := f.firstCall(t, task)
			if call.Resume || call.Session == task.Get("worker_session") {
				t.Errorf("the call resumes session %s, want a new one", call.Session)
			}
			if at := lastStep(t, task); at != c.step.Name() {
				t.Errorf("the call is at %s, want %s", at, c.step.Name())
			}
			pickingUp := pickUpTaskTold(task)
			if len(c.rounds) > 0 {
				var rounds []ReviewRound
				for _, n := range c.rounds {
					rounds = append(rounds, ReviewRound{Round: Round{Number: n}})
				}
				pickingUp = pickUpRoundsTold(task, rounds)
			}
			if want := pickingUp + "\n\n" + told(c.step, c.told...); call.Prompt != want {
				t.Errorf("the call is told\n%s\nwant\n%s", call.Prompt, want)
			}
		})
	}
}

// The background session a migrated task worked in never runs beside its driver: the
// driver closes one that's idle. Beside one in the middle of a turn it starts nothing, and
// moves the branch neither here nor on origin, whichever of them is ahead.
func TestAMigratedTasksOldSessionNeverRunsBesideItsDriver(t *testing.T) {
	old := oldTask{[]string{"status: working"}, []oldCommand{dispatched}}
	t.Run("idle", func(t *testing.T) {
		f, task, _ := unreviewedTask(t, "2")
		f.migrated(t, task, old)
		f.workers("idle", true)
		f.firstCall(t, task)
		if f.fakes.claude.job("w1").Open {
			t.Error("the old session's process is still open")
		}
	})
	for name, commit := range map[string]func(t *testing.T, f testCrew, wt gitRepo){
		"mid-turn, origin's branch ahead": func(t *testing.T, f testCrew, wt gitRepo) {
			f.pushFromElsewhere(t, testBranch, "theirs.txt", "theirs")
		},
		"mid-turn, the branch here ahead": func(t *testing.T, f testCrew, wt gitRepo) { wt.commit("unpushed", "a.txt", "a") },
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := unreviewedTask(t, "2")
			f.migrated(t, task, old)
			f.workers("working", true)
			commit(t, f, wt)
			here, origins := wt.git("rev-parse", "HEAD"), f.originsBranch(t)
			err := f.driveWith(task, watched(t))
			if want := "job w1 is still running, so crew sent it nothing: a fresh session started now would work beside it. Stop it in claude agents, then try again"; err == nil || err.Error() != want {
				t.Errorf("the driver said %v, want %q", err, want)
			}
			f.sessionsLeftAlone(t)
			if h, o := wt.git("rev-parse", "HEAD"), f.originsBranch(t); h != here || o != origins {
				t.Errorf("the branch is at %s here and %s on origin, want %s and %s", h, o, here, origins)
			}
		})
	}
}

// A task that asked before it changed anything has nothing to pick up.
func TestAMigratedTaskWithNoWorkStartsFromItsBrief(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.migrated(t, task, oldTask{[]string{"status: needs-input"}, []oldCommand{dispatched, asksUser("A?"), waits, userAnswers("A?")}})
	if got, want := f.firstCall(t, task).Prompt, told(worker.Implementing{}, answerTold("A?", "Yes to A?")); got != want {
		t.Errorf("the call is told\n%s\nwant\n%s", got, want)
	}
}

// A task whose PR was open before its first hand-over goes on to that hand-over, and to the
// step crew's checks send it to.
func TestAMigratedTaskIsHandedOverAsItsChecksSay(t *testing.T) {
	old := oldTask{[]string{"status: working"}, []oldCommand{dispatched}}
	t.Run("nothing missing", func(t *testing.T) {
		f, task, wt := unreviewedTask(t, "2")
		ranReviews(t, task, wt, 1)
		f.migrated(t, task, old)
		f.startsADriver(t, task)
		f.drivesToTheUser(t, task, takingTurns(t))
	})
	t.Run("no evidence", func(t *testing.T) {
		f, task, _ := prTask(t)
		f.migrated(t, task, old)
		f.firstCall(t, task)
		if at := lastStep(t, task); at != "gathering-evidence" {
			t.Errorf("the first call is at %s, want gathering-evidence", at)
		}
	})
	t.Run("no review", func(t *testing.T) {
		f, task, wt := unreviewedTask(t, "2")
		f.migrated(t, task, old)
		f.startsADriver(t, task)
		f.drivesToTheUser(t, task, takingTurns(t, reports()), "reviewing")
		wantReviews(t, task, wt, "1: work")
	})
}

// Each round a migrated task has left is addressed once, and then the task is handed over,
// with nothing more to start.
func TestAMigratedTasksRoundsAreAddressedOnce(t *testing.T) {
	const pr = "pr: " + testPR
	cleanBase := func(t *testing.T, f testCrew) {
		f.pushFromElsewhere(t, "main", "base.go", "package a // the base's\n")
	}
	for name, c := range map[string]struct {
		oldTask
		origin func(t *testing.T, f testCrew) // what origin has changed, if anything
		turns  func(f testCrew, task Task, wt gitRepo) []func() string
		calls  []string
		steps  []string // from the first that crew migrate didn't put it on
	}{
		"rounds sent in two followups": {
			oldTask{[]string{"status: addressing-feedback", pr, "last_round_sent: 2"}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, commentsRound(2), followed}}, nil,
			func(testCrew, Task, gitRepo) []func() string { return []func() string{replying("1", "2")} },
			[]string{"answering"}, []string{"answering 2", "handing-over", "with-user"}},
		"a round sent, and one that wasn't": {
			oldTask{[]string{"status: addressing-feedback", pr, "last_round_sent: 1"}, []oldCommand{dispatched, handedOff, redRound(1), roundsSent, commentsRound(2)}}, nil,
			func(testCrew, Task, gitRepo) []func() string {
				return []func() string{explains(flakyOn("abc1234")), replying("2")}
			},
			[]string{"fixing-ci", "answering"}, []string{"fixing-ci 1", "handing-over", "with-user", "answering 2", "handing-over", "with-user"}},
		"a clean conflict": {
			oldTask{[]string{"status: addressing-feedback", pr, "last_round_sent: 1"}, []oldCommand{dispatched, handedOff, baseRound(1), roundsSent}}, cleanBase,
			func(testCrew, Task, gitRepo) []func() string { return nil },
			nil, []string{"merging-base 1", "handing-over", "with-user"}},
		"a conflict it asked about": {
			oldTask{[]string{"status: needs-input", pr, "last_round_sent: 1"}, []oldCommand{dispatched, handedOff, baseRound(1), roundsSent, asksUser("A?"), waits, userAnswers("A?")}}, conflictingBase,
			func(f testCrew, task Task, wt gitRepo) []func() string {
				return []func() string{f.settles(t, task), func() string { return returning(verdict(false)) }, gathersHere(wt)}
			},
			[]string{"resolving", "judging-resolution", "gathering-evidence"}, []string{"judging-resolution", "gathering-evidence", "handing-over", "with-user"}},
		"a question in a requested review": {
			oldTask{[]string{"status: needs-input", pr, "last_round_sent: 1"}, []oldCommand{dispatched, handedOff, reviewRound(1), roundsSent, asksUser("A?"), waits, userAnswers("A?")}}, nil,
			func(testCrew, Task, gitRepo) []func() string { return []func() string{replying(), reports()} },
			[]string{"answering", "reviewing"}, []string{"handing-over", "with-user", "reviewing 1", "handing-over", "with-user"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := unreviewedTask(t, "2")
			ranReviews(t, task, wt, 1)
			if c.origin != nil {
				c.origin(t, f)
				wt.git("fetch", "-q", "origin")
			}
			f.migrated(t, task, c.oldTask)
			before := len(steppedInOrder(recordsAfter(t, task, 0)))
			f.startsADriver(t, task)
			f.drivesToTheUser(t, task, takingTurns(t, c.turns(f, task, wt)...), c.calls...)
			wantStepsAfter(t, task, before, c.steps...)
			f.startsNothing(t, task)
		})
	}
}

// A migrated task has no reviews left of a pass from before. So the fix of a check that
// failed is handed over unreviewed, where one in a pass that has a review left is
// reviewed. A review the user asks for starts a pass with every review AUTO_REVIEWS
// allows.
func TestAMigratedTaskHasNoReviewsLeft(t *testing.T) {
	fixesACheck := func(t *testing.T, task Task, wt gitRepo) []func() string {
		recordRounds(t, task, testRound{"2026-12-27 16:00", Round{Number: 1, Comments: []UserComment{convo("5", "Rename it.")}}})
		return []func() string{renames(wt), gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
	}
	fixed := []string{"answering", "gathering-evidence", "fixing-evidence", "gathering-evidence"}

	t.Run("in a pass", func(t *testing.T) {
		f, task, wt := handedOverTask(t, "2", 1)
		f.drivesToTheUser(t, task, takingTurns(t, append(fixesACheck(t, task, wt), reports())...), append(fixed, "reviewing")...)
	})
	t.Run("migrated", func(t *testing.T) {
		f, task, wt := unreviewedTask(t, "2")
		ranReviews(t, task, wt, 1)
		f.migrated(t, task, oldTask{[]string{"status: pr-open", "pr: " + testPR}, []oldCommand{dispatched, handedOff}})
		a := takingTurns(t, append(fixesACheck(t, task, wt),
			reports(mustFix), settles(wt, mustFix, "Fix 1"), reports(mustFix), settlesTheLast(wt, mustFix, "Fix 2"), gathersHere(wt))...)
		f.drivesToTheUser(t, task, a, fixed...)
		wantReviews(t, task, wt, "1: work")

		asked(t, task, 2, "crew review")
		f.drivesToTheUser(t, task, a, "reviewing", "addressing-review", "reviewing", "addressing-review", "gathering-evidence")
		wantReviews(t, task, wt, "1: work", "2: Sort it", "3: Fix 1")
	})
}

// The hand-over of a migrated task that was never reviewed has it reviewed first.
func TestAMigratedTaskWithNoReviewIsReviewedAtItsHandOver(t *testing.T) {
	f, task, wt := unreviewedTask(t, "2")
	f.migrated(t, task, oldTask{[]string{"status: pr-open", "pr: " + testPR}, []oldCommand{dispatched, handedOff}})
	recordRounds(t, task, testRound{"2026-12-27 16:00", Round{Number: 1, Comments: []UserComment{convo("5", "Why?")}}})
	f.drivesToTheUser(t, task, takingTurns(t, replying("5"), reports()), "answering", "reviewing")
	wantLastMoves(t, task, "RefusedNoReview", "Clean", moveHandedOver)
	wantReviews(t, task, wt, "1: work")
}

// A migrated task that waits on a question makes no call until each it asked has its answer,
// and its next call is told them all.
func TestAMigratedTasksCallWaitsForEachAnswer(t *testing.T) {
	const pr, sent = "pr: " + testPR, "last_round_sent: 1"
	for name, c := range map[string]struct {
		oldTask
		step worker.Caller
	}{
		"before its first hand-over": {
			oldTask{[]string{"status: needs-input", "pr: "}, []oldCommand{dispatched, asksUser("A?"), asksUser("B?"), waits}}, worker.Implementing{}},
		"in a round": {
			oldTask{[]string{"status: needs-input", pr, sent}, []oldCommand{dispatched, handedOff, commentsRound(1), roundsSent, asksUser("A?"), asksUser("B?"), waits}}, worker.Answering{}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := unreviewedTask(t, "2")
			f.migrated(t, task, c.oldTask)
			f.startsNothing(t, task)
			answerQuestion(t, task, "B?", "The second.")
			f.startsNothing(t, task)
			answerQuestion(t, task, "A?", "The first.")

			call := f.firstCall(t, task)
			if want := told(c.step, answerTold("A?", "The first."), answerTold("B?", "The second.")); !strings.HasSuffix(call.Prompt, want) {
				t.Errorf("the call is told\n%s\nwant it to end\n%s", call.Prompt, want)
			}
		})
	}
}

// A migrated task that's only with the user stays there, whatever becomes of a question
// about its PR. A new round is taken up without waiting for the answer.
func TestAMigratedTaskWithTheUserWaitsOnlyForARound(t *testing.T) {
	asks := []oldCommand{dispatched, handedOff, askedAs("Why?", QuestionCollaborator), waits}
	pr := "pr: " + testPR
	withTheUser := func(t *testing.T, old oldTask) (testCrew, Task) {
		f, task, wt := unreviewedTask(t, "2")
		ranReviews(t, task, wt, 1)
		f.migrated(t, task, old)
		f.startsNothing(t, task)
		return f, task
	}
	takesUp := func(t *testing.T, f testCrew, task Task) {
		recordRounds(t, task, testRound{"2026-12-27 16:00", Round{Number: 1, Comments: []UserComment{convo("5", "Rename it.")}}})
		f.firstCall(t, task)
		if at := lastStep(t, task); at != "answering" {
			t.Errorf("the first call is at %s, want answering", at)
		}
	}
	t.Run("nothing asked", func(t *testing.T) {
		f, task := withTheUser(t, oldTask{[]string{"status: pr-open", pr}, []oldCommand{dispatched, handedOff}})
		takesUp(t, f, task)
	})
	t.Run("a question open", func(t *testing.T) {
		f, task := withTheUser(t, oldTask{[]string{"status: needs-input", pr}, asks})
		if got, want := waitingOf(task), (waitingOnUser{Questions: 1, PRs: 1}); got != want {
			t.Errorf("crew status has %+v waiting on the user, want %+v", got, want)
		}
		takesUp(t, f, task)
	})
	t.Run("its question answered since", func(t *testing.T) {
		f, task := withTheUser(t, oldTask{[]string{"status: needs-input", pr}, asks})
		answerQuestion(t, task, "Why?", "It reads better.")
		f.startsNothing(t, task)
	})
	t.Run("its question answered before", func(t *testing.T) {
		withTheUser(t, oldTask{[]string{"status: needs-input", pr}, append(slices.Clone(asks), userAnswers("Why?"))})
	})
}

// crew dismiss ends a migrated spike whose report waited on its reader.
func TestAMigratedSpikeIsDismissed(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	f.migrated(t, task, oldTask{[]string{"status: done", "kind: spike"}, []oldCommand{dispatched}})
	f.startsNothing(t, task)
	if err := cmdDismiss(f.Crew, []string{testTask}); err != nil {
		t.Fatal(err)
	}
	if at, status := lastStep(t, task), task.Status(); at != "delivered" || status != Done {
		t.Errorf("the spike is at %s, %s, want it delivered and done", at, status)
	}
}
