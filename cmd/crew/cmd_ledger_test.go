package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

func TestWithoutDelivered(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "p", "001-merged", false, "status: merged")
	reportTask(t, c, "p", "002-done-spike", false, "status: done", "kind: spike")
	reportTask(t, c, "p", "003-abandoned", false, "status: abandoned")
	reportTask(t, c, "p", "004-working", false, "status: working")
	reportTask(t, c, "p", "005-twin-a", false, "status: working")
	reportTask(t, c, "p", "006-twin-b", false, "status: working")
	reportTask(t, c, "q", "001-merged-elsewhere", false, "status: merged")
	reportTask(t, c, "q", "002-working-elsewhere", false, "status: working")
	task := reportTask(t, c, "p", "010-waiting", false, "status: ready")

	for _, tc := range []struct{ name, value, want string }{
		{"drops merged and done, keeping the order of the rest", "004-working 001-merged 003-abandoned 002-done-spike", "004-working 003-abandoned"},
		{"reads short numbers", "4 1 2 3", "4 3"},
		{"reads commas", "004-working, 001-merged,002-done-spike", "004-working"},
		{"reads brackets", "[001-merged 003-abandoned]", "003-abandoned"},
		{"clears a list of only delivered tasks", "1, 2", ""},
		{"keeps a list with nothing to drop as written", "[4, 3]", "[4, 3]"},
		{"keeps an entry that names no task", "nonesuch 1 4", "nonesuch 4"},
		{"keeps an entry that names several tasks", "twin 1", "twin"},
		{"reads only the task's own project", "001-merged-elsewhere 1", "001-merged-elsewhere"},
		{"drops a merged task in another project", "q/1 4", "4"},
		{"keeps a task in another project that isn't delivered", "q/2, q/1", "q/2"},
		{"keeps an empty value", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := c.withoutDelivered(task, tc.value); got != tc.want {
				t.Errorf("withoutDelivered(%q) = %q, want %q", tc.value, got, tc.want)
			}
		})
	}
}

func TestWithoutDeliveredKeepsASpikeWhoseReportWaits(t *testing.T) {
	f := newTestCrew(t, "git")
	reportWaits(t, f, f.task(t, "kind: spike"))
	waiting := taskOnMain(t, f.Crew, "002-waiting", Ready)
	if got := f.withoutDelivered(waiting, testTask); got != testTask {
		t.Errorf("withoutDelivered(%q) = %q, want it kept", testTask, got)
	}
}

// What crew decides from a task's statuses, on changes crew's own commands
// made: crew set, and crew hand-over's change to pr-open (crew set refuses it).
func TestStatusAnswersFromChangesCrewCommandsMake(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t, "status: draft")
	recordReviews(t, task, testReview{"2026-11-06 10:00", nil, nil})
	recordRounds(t, task, testRound{"2026-11-06 11:00", Round{Number: 1, Comments: []UserComment{convo("5", "rename it")}}})
	set := func(s Status) {
		t.Helper()
		if err := cmdSet(f.Crew, []string{task.Path, "status", string(s)}); err != nil {
			t.Fatal(err)
		}
	}
	handOver := func() {
		t.Helper()
		if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
			t.Fatal(err)
		}
	}
	onPROpen := GoAhead{After: []Task{task}, Status: PROpen}
	// handedOver says whether the task has been handed over, and whether a
	// go-ahead on its pr-open is met.
	handedOver := func() (bool, bool) {
		t.Helper()
		handedOver, err := task.HandedOver()
		if err != nil {
			t.Fatal(err)
		}
		met, err := onPROpen.Met()
		if err != nil {
			t.Fatal(err)
		}
		return handedOver, met
	}
	start := time.Now().Truncate(time.Second)

	set(Ready)
	set(Working)
	if handedOver, met := handedOver(); handedOver || met {
		t.Errorf("before its hand-over: handed over %v, a go-ahead on pr-open met %v; want neither", handedOver, met)
	}
	handOver()
	set(AddressingFeedback)
	set(NeedsInput)
	if handedOver, met := handedOver(); !handedOver || !met {
		t.Errorf("after its hand-over: handed over %v, a go-ahead on pr-open met %v; want both", handedOver, met)
	}
	if got, err := statusBeforeNeedsInput(task); err != nil || got != AddressingFeedback {
		t.Errorf("statusBeforeNeedsInput = %s, %v; want addressing-feedback", got, err)
	}
	set(AddressingFeedback)
	handOver()
	set(Merged)
	end := time.Now()

	got := statusAnswersOf(t, task, start.Add(-time.Minute), end.Add(time.Minute))
	merged := got.merged
	if merged.Before(start) || merged.After(end) {
		t.Errorf("stats' merge time = %v, want the time of the merge, between %v and %v", merged, start, end)
	}
	if !got.finished.Equal(merged) {
		t.Errorf("costs' finish time = %v, want the merge time %v", got.finished, merged)
	}
	if !got.sorted.Equal(merged.Truncate(time.Minute)) {
		t.Errorf("the gardener's merge time = %v, want the task picked, merged in the minute of %v", got.sorted, merged)
	}
}

// statusAnswers is what crew stats, crew costs and the gardener's misses run
// read from a task's status history.
type statusAnswers struct {
	merged               time.Time     // stats' merge time
	prWait, questionWait time.Duration // stats' waits on the user
	finished             time.Time     // costs' finish time
	sorted               time.Time     // the merge time of the task the misses run picks, if it does
}

// equal says whether a and b give the same answers, comparing times as
// instants: a time read from a record and one a test builds may name the same
// zone differently.
func (a statusAnswers) equal(b statusAnswers) bool {
	return a.merged.Equal(b.merged) && a.prWait == b.prWait && a.questionWait == b.questionWait &&
		a.finished.Equal(b.finished) && a.sorted.Equal(b.sorted)
}

// statusAnswersOf is the answers for task, with the misses run picking tasks
// merged after since, at now.
func statusAnswersOf(t *testing.T, task Task, since, now time.Time) statusAnswers {
	t.Helper()
	s, err := statsOf(task, history{})
	if err != nil {
		t.Fatal(err)
	}
	finish, err := finishOf(task)
	if err != nil {
		t.Fatal(err)
	}
	a := statusAnswers{merged: s.merged, prWait: s.prWait, questionWait: s.questionWait, finished: finish.At}
	picked, newest, err := tasksToSort([]Task{task}, since, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(picked) == 1 {
		a.sorted = newest
	}
	return a
}

// A task merged before crew wrote status lines: crew dispatch, crew followup
// and crew sync logged only their own lines. Its PR waited 3h before the
// review round and 2h after it, and it has a comment of the user's after an
// automated review.
const mergedBeforeStatusLines = "---\nproject: p\nstatus: merged\nreview_rounds: 1\n---\n" +
	"## Automated reviews\n### Automated review 1 — 2026-11-01 12:00\n- Reviewers: Claude reviewer\nNo findings.\n\n" +
	"## Review rounds\n### Round 1 — 2026-11-01 15:55 (PR #3)\n**Conversation comments**\n- [x] comment 5 — [link](u5)\n  > rename it\n\n" +
	"## Log\n- 2026-11-01 09:00 — created\n- 2026-11-01 09:10 — dispatched: worker a\n" +
	"- 2026-11-01 13:00 — status → pr-open\n- 2026-11-01 15:55 — review round 1 recorded (1 reviews, 0 inline, 1 conversation)\n" +
	"- 2026-11-01 16:00 — followup (resume): worker a\n- 2026-11-01 17:30 — status → pr-open\n- 2026-11-01 19:30 — PR merged\n"

// Such a task counts in stats, costs and the misses run, with the history crew
// migrate read from its Log.
func TestStatusAnswersForATaskMergedBeforeStatusLines(t *testing.T) {
	task := learnTask(t, mergedBeforeStatusLines)
	migrateFromText(t, task)
	merged := time.Date(2026, 11, 1, 19, 30, 0, 0, time.Local)
	want := statusAnswers{merged: merged, prWait: 5 * time.Hour, finished: merged, sorted: merged}
	if got := statusAnswersOf(t, task, time.Time{}, time.Now()); !got.equal(want) {
		t.Errorf("answers = %+v, want %+v", got, want)
	}
}

// A line crew log wrote changes none of those answers, even one that reads like
// crew's own. Each goes where a reader of the Log would take it for a change of
// status: crew migrate, which reads the Log, gives the task other answers with
// it.
func TestALogLineLikeCrewsOwnChangesNoStatusAnswer(t *testing.T) {
	for _, tc := range []struct{ line, before string }{
		{"- 2026-11-01 10:00 — status → pr-open", "- 2026-11-01 13:00"},             // starts a PR wait early
		{"- 2026-11-01 14:00 — status → needs-input", "- 2026-11-01 15:55"},         // ends a PR wait, starts a question
		{"- 2026-11-01 18:00 — PR merged", "- 2026-11-01 19:30"},                    // ends the last PR wait
		{"- 2026-11-01 14:00 — dispatched: worker w2", "- 2026-11-01 15:55"},        // ends a PR wait
		{"- 2026-11-01 15:57 — followup (resume): worker w2", "- 2026-11-01 16:00"}, // sends the round, ending a PR wait
	} {
		t.Run(tc.line, func(t *testing.T) {
			forged := strings.Replace(mergedBeforeStatusLines, tc.before, tc.line+"\n"+tc.before, 1)
			task := learnTask(t, mergedBeforeStatusLines)
			migrateFromText(t, task)
			want := statusAnswersOf(t, task, time.Time{}, time.Now())
			if err := os.WriteFile(task.Path, []byte(forged), 0o644); err != nil {
				t.Fatal(err)
			}
			if got := statusAnswersOf(t, task, time.Time{}, time.Now()); !got.equal(want) {
				t.Errorf("with the line: %+v; want %+v, as without it", got, want)
			}

			readFromTheLog := learnTask(t, forged)
			migrateFromText(t, readFromTheLog)
			if statusAnswersOf(t, readFromTheLog, time.Time{}, time.Now()).equal(want) {
				t.Errorf("crew migrate reads the line as no change of status, so it tests nothing")
			}
		})
	}
}

// logLikeCrew writes, with crew log, the Log lines crew once read as changes of
// the task's status.
func logLikeCrew(t *testing.T, f testCrew) {
	t.Helper()
	for _, line := range []string{"status → pr-open", "status → merged", "PR merged", "dispatched: worker w2", "followup (resume): worker w2"} {
		if err := cmdLog(f.Crew, []string{testTask, line}); err != nil {
			t.Fatal(err)
		}
	}
}

// A line crew log writes is the Log's alone, even one that reads like crew's
// own: it changes neither the status nor its history.
func TestALogLineLikeCrewsOwnChangesNoStatus(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.task(t)
	if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
		t.Fatal(err)
	}
	logLikeCrew(t, f)
	history, err := task.StatusHistory()
	if err != nil || len(history) != 1 || history[0].StatusChanged().To != PROpen || task.Status() != PROpen {
		t.Errorf("after crew log: status %s, history %+v, %v; want pr-open, by crew hand-over alone", task.Status(), history, err)
	}
}

// Nor does it change what crew decides from the status history.
func TestALogLineLikeCrewsOwnChangesNoDecision(t *testing.T) {
	t.Run("whether the task has been handed over", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.task(t)
		logLikeCrew(t, f)
		if handedOver, err := task.HandedOver(); err != nil || handedOver {
			t.Errorf("a working task's HandedOver = %v, %v; want false", handedOver, err)
		}
	})
	t.Run("whether a go-ahead is met", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.task(t)
		logLikeCrew(t, f)
		for _, s := range []Status{PROpen, Merged} {
			if met, err := (GoAhead{After: []Task{task}, Status: s}).Met(); err != nil || met {
				t.Errorf("a go-ahead on a working task's %s: met %v, %v; want unmet", s, met, err)
			}
		}
	})
	t.Run("the status before needs-input", func(t *testing.T) {
		f := newTestCrew(t, "git")
		task := f.task(t)
		for _, s := range []Status{AddressingFeedback, NeedsInput} {
			if err := task.SetStatus(s, "crew tick"); err != nil {
				t.Fatal(err)
			}
		}
		logLikeCrew(t, f)
		if got, err := statusBeforeNeedsInput(task); err != nil || got != AddressingFeedback {
			t.Errorf("statusBeforeNeedsInput = %s, %v; want addressing-feedback", got, err)
		}
	})
}

// Before crew migrate, crew can't read the status history, so each decision
// from it fails rather than answer as if the history were empty.
func TestStatusDecisionsFailBeforeMigrate(t *testing.T) {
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
	if handedOver, err := task.HandedOver(); !errors.Is(err, errNotMigrated) {
		t.Errorf("HandedOver = %v, %v; want %v", handedOver, err, errNotMigrated)
	}
	if met, err := (GoAhead{After: []Task{task}, Status: PROpen}).Met(); !errors.Is(err, errNotMigrated) {
		t.Errorf("a go-ahead on its pr-open: met %v, %v; want %v", met, err, errNotMigrated)
	}
	if got, err := statusBeforeNeedsInput(task); !errors.Is(err, errNotMigrated) {
		t.Errorf("statusBeforeNeedsInput = %s, %v; want %v", got, err, errNotMigrated)
	}
}

// Before crew migrate, crew set can't record a new status, so it refuses and
// leaves the task as it was.
func TestCrewSetRefusesAStatusItCantRecord(t *testing.T) {
	f := newTestCrew(t, "git")
	task := reportTask(t, f.Crew, "p", testTask, false, "project: p", "status: working")
	if err := os.Remove(ledgerFormatPath(task.projectDir())); err != nil {
		t.Fatal(err)
	}
	before := contents(t, task.Doc)

	err := cmdSet(f.Crew, []string{task.Path, "status", "needs-input"})
	if want := "p's ledger isn't migrated to this crew's records yet: run crew migrate"; err == nil || err.Error() != want {
		t.Errorf("crew set status before crew migrate = %v, want %q", err, want)
	}
	if after := contents(t, task.Doc); after != before {
		t.Errorf("crew set changed the task file to\n%s\nfrom\n%s", after, before)
	}
}

// Reported comes from the step a spike's in, so crew set can't give it.
func TestCrewSetRefusesReported(t *testing.T) {
	f := newTestCrew(t, "git")
	spike := f.task(t, "kind: spike", "status: working")
	err := cmdSet(f.Crew, []string{spike.Path, "status", "reported"})
	want := "nobody sets reported: a spike is reported once its driver has its conclusion, until crew dismiss " + testTask
	if err == nil || err.Error() != want {
		t.Errorf("crew set status reported = %v, want %q", err, want)
	}
}

// A driven task's status comes from its step, so crew set takes only what the
// task's user or lead can still decide, and says what to use for the rest. What
// it refuses changes nothing. Each case tries every status.
func TestCrewSetOnADrivenTask(t *testing.T) {
	at := func(step worker.Step, then ...Status) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, f testCrew, task Task) {
			f.enter(t, task, step)
			for _, s := range then {
				end(t, task, s)
			}
		}
	}
	const (
		only      = testTask + "'s step makes it "
		untilSync = ", so crew set can only abandon it; crew sync marks it merged once its PR is"
		final     = ", and that's final: open another task for more work on it, with crew new"
		back      = ", so that's the only status crew set can take it back to"
	)
	build, spike, withPR := []string(nil), []string{"kind: spike"}, []string{"pr: " + testPR}
	reported := worker.WithReader{Reader: "user"}
	crewLacks := func(t *testing.T, _ testCrew, task Task) {
		addUnchecked(t, task, Stepped{Step: "waiting", Move: "Implemented"})
	}
	for name, c := range map[string]struct {
		fields []string
		place  func(*testing.T, testCrew, Task)
		is     Status
		takes  []Status
		says   string // refusing any other status
	}{
		"at work":                 {build, at(worker.Observing{}), Working, []Status{Abandoned}, only + "'working'" + untilSync},
		"at work, to have no PR":  {[]string{"pr_mode: none"}, at(worker.Observing{}), Working, []Status{Abandoned}, only + "'working', so crew set can only abandon it; once it's with the user, crew set can mark it merged"},
		"waiting on an answer":    {build, at(worker.Asked(worker.Observing{}, "aaaaaaaa")), NeedsInput, []Status{Abandoned}, only + "'needs-input'" + untilSync},
		"its PR with the user":    {withPR, at(worker.WithUser{}), PROpen, []Status{Abandoned}, only + "'pr-open'" + untilSync},
		"with the user and no PR": {build, at(worker.WithUser{}), PROpen, []Status{Abandoned, Merged}, only + "'pr-open', so crew set can only abandon it or, as it has no PR, mark it merged"},
		"a spike at work":         {spike, at(worker.Trying{}), Working, []Status{Abandoned}, only + "'working', so crew set can only abandon it"},
		"a spike whose report waits": {spike, at(reported), Reported, []Status{Abandoned},
			only + "'reported', so crew set can only abandon it; crew dismiss " + testTask + " marks it done"},
		"abandoned at work":                        {build, at(worker.Observing{}, Abandoned), Abandoned, []Status{Abandoned, Working}, testTask + " was 'working' when it was abandoned" + back},
		"abandoned while with the user":            {withPR, at(worker.WithUser{}, Abandoned), Abandoned, []Status{Abandoned, PROpen}, testTask + " was 'pr-open' when it was abandoned" + back},
		"a spike abandoned while its report waits": {spike, at(reported, Abandoned), Abandoned, []Status{Abandoned, Reported}, testTask + " was 'reported' when it was abandoned" + back},
		"abandoned, and its driver's last move made": {build, func(t *testing.T, f testCrew, task Task) {
			at(worker.Observing{}, Abandoned)(t, f, task)
			if err := f.driveWith(task, watched(t)); err != nil {
				t.Fatal(err)
			}
		}, Abandoned, nil, testTask + " is abandoned" + final},
		"merged": {build, at(worker.WithUser{}, Merged), Merged, nil, testTask + " is merged" + final},
		"a spike dismissed": {spike, func(t *testing.T, f testCrew, task Task) {
			reportWaits(t, f, task)
			f.dismiss(t, task)
		}, Done, nil, testTask + " is done" + final},
		"at a step crew lacks": {build, crewLacks, Unknown, []Status{Abandoned},
			"crew set can only abandon " + testTask + `: crew can't load the step it's in: no step is named "waiting"`},
		"abandoned at a step crew lacks": {build, func(t *testing.T, f testCrew, task Task) {
			crewLacks(t, f, task)
			end(t, task, Abandoned)
		}, Abandoned, []Status{Abandoned},
			testTask + ` was abandoned, and crew can't tell which status to take it back to: crew can't load the step it's in: no step is named "waiting"`},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			task := f.task(t, c.fields...)
			c.place(t, f, task)
			ledger := ledgerFiles(t, task)
			if got := task.Status(); got != c.is {
				t.Fatalf("the task reads as %s, want %s", got, c.is)
			}
			for _, to := range taskStatuses {
				if slices.Contains(c.takes, to) {
					continue
				}
				if err := cmdSet(f.Crew, []string{testTask, "status", string(to)}); err == nil || err.Error() != c.says {
					t.Errorf("crew set status %s = %v, want %q", to, err, c.says)
				}
				if after := ledgerFiles(t, task); after != ledger {
					t.Fatalf("crew set status %s changed the task to\n%s\nfrom\n%s", to, after, ledger)
				}
			}
			for _, to := range c.takes {
				task := f.task(t, c.fields...) // afresh, with none of the last one's records
				if err := os.Remove(task.RecordsPath()); err != nil {
					t.Fatal(err)
				}
				c.place(t, f, task)
				if err := cmdSet(f.Crew, []string{testTask, "status", string(to)}); err != nil || task.Status() != to {
					t.Errorf("crew set status %s = %v, and the task reads as %s", to, err, task.Status())
				}
			}
		})
	}
}

// Taking an abandon back puts the task under its step again: the status it's
// given is no longer its own, and changes with its next step.
func TestATaskTakenBackFollowsItsSteps(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	end(t, task, Abandoned)
	if err := cmdSet(f.Crew, []string{testTask, "status", "working"}); err != nil {
		t.Fatal(err)
	}
	f.moves(t, task, "Asked", worker.Asked(worker.Observing{}, "aaaaaaaa"))
	if got := task.Status(); got != NeedsInput {
		t.Errorf("at its next step the task reads as %s, want needs-input", got)
	}
}

// A spike's tie to its draft's item is a record in the draft's records, so
// crew set refuses to move the spike to another draft, or to none.
func TestCrewSetRefusesToChangeTheDraftASpikeInforms(t *testing.T) {
	f := newTestCrew(t, "git")
	reportTask(t, f.Crew, "p", "002-other-draft", false, "project: p", "status: draft")
	spike := reportTask(t, f.Crew, "p", "003-spike", false, "project: p", "status: ready", "kind: spike", "informs: "+testTask)
	before := contents(t, spike.Doc)
	err := cmdSet(f.Crew, []string{spike.Path, "informs", "002"})
	want := "a spike's informs is set when crew new opens it, with the item still to learn it answers, so it can't change: " +
		"open another with crew new --kind spike --informs DRAFT --answers ITEM"
	if err == nil || err.Error() != want {
		t.Errorf("crew set informs 002 = %v, want %q", err, want)
	}
	if after := contents(t, spike.Doc); after != before {
		t.Errorf("crew set changed the spike to\n%s\nfrom\n%s", after, before)
	}
}

func TestCheckGoAheadOnATaskInAnotherProject(t *testing.T) {
	c := twoProjects(t)
	reportTask(t, c, "q", "001-checkout", false, "status: working")
	reportTask(t, c, "q", "002-dropped", false, "status: abandoned")
	reportTask(t, c, "p", "003-here", false, "status: working")
	waiting := reportTask(t, c, "p", "010-waiting", false, "status: ready")
	for _, tc := range []struct{ name, value, want, refusal string }{
		{"records it with the project", "q/1 merged", "q/001-checkout merged", ""},
		{"records several tasks, each once", "3 q/1 3 merged", "003-here q/001-checkout merged", ""},
		{"refuses no status", "q/1", "",
			"go_ahead must be one or more tasks, then the status to wait for, not 'q/1'"},
		{"refuses an abandoned task among several", "3 q/2 merged", "",
			"q/002-dropped is abandoned, so a go-ahead waiting on it would never be met"},
		{"refuses a status the task's kind never reaches", "q/1 done", "",
			"a go-ahead can wait for q/001-checkout to be pr-open or merged, not 'done'"},
		{"refuses an abandoned task", "q/2 merged", "",
			"q/002-dropped is abandoned, so a go-ahead waiting on it would never be met"},
		{"refuses a task the project doesn't have", "q/9 merged", "",
			"go_ahead: 'q/9' doesn't match exactly one task in q"},
		{"refuses a project that doesn't exist", "nowhere/1 merged", "",
			"go_ahead: 'nowhere/1' doesn't match exactly one task in p"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := c.checkGoAhead(waiting, tc.value)
			if tc.refusal != "" {
				if err == nil || err.Error() != tc.refusal {
					t.Errorf("checkGoAhead(%q) = %q, %v; want the refusal %q", tc.value, got, err, tc.refusal)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Errorf("checkGoAhead(%q) = %q, %v; want %q", tc.value, got, err, tc.want)
			}
		})
	}
}

// The crew set, log and commit tests below give --project P among words that
// start with --, which are written as they are.

func TestCrewSetTakesProjectOutOfTheValue(t *testing.T) {
	f := sharedNumbers(t)
	here := Task{Doc{f.path("projects", "p", "tasks", "001-here.md")}}
	there := Task{Doc{f.path("projects", "q", "tasks", "001-there.md")}}
	crewPrints(t, f.Crew, "set", "1", "title", "--force", "was", "needed", "--project", "q")
	if got := there.Get("title"); got != "--force was needed" {
		t.Errorf("q's title: %q", got)
	}
	if got := here.Get("title"); got == "--force was needed" {
		t.Errorf("p's title: %q", got)
	}
}

func TestCrewSetOnAProposalTakesProjectOutOfTheValue(t *testing.T) {
	f := sharedNumbers(t)
	proposal := Doc{f.path("projects", "p", "proposals", "2026-12-01-idea.md")}
	writeFile(t, f.Crew, "---\nid: 2026-12-01-idea\nproject: p\nstatus: open\n---\n## Log\n", "projects", "p", "proposals", "2026-12-01-idea.md")
	crewPrints(t, f.Crew, "set", proposal.Path, "status", "obsolete", "--project", "p")
	if got := proposal.Get("status"); got != "obsolete" {
		t.Errorf("status: %q", got)
	}
}

func TestCrewLogTakesProjectOutOfTheMessage(t *testing.T) {
	f := sharedNumbers(t)
	here := f.path("projects", "p", "tasks", "001-here.md")
	there := f.path("projects", "q", "tasks", "001-there.md")
	crewPrints(t, f.Crew, "log", "--project", "q", "1", "--force", "was", "needed")
	if got := lastLineOfFile(t, there); !strings.HasSuffix(got, " — --force was needed") {
		t.Errorf("q's Log: %q", got)
	}
	if got := lastLineOfFile(t, here); strings.Contains(got, "was needed") {
		t.Errorf("p's Log: %q", got)
	}
}

func TestCrewCommitTakesProjectOutOfTheMessage(t *testing.T) {
	f := newTestCrew(t, "git")
	writeFile(t, f.Crew, "edited\n", "projects", "p", "notes.md")
	crewPrints(t, f.Crew, "commit", "--force", "was", "needed", "--project", "p")
	if got := gitOut(t, f.Home, "log", "-1", "--format=%s"); strings.TrimSpace(got) != "--force was needed" {
		t.Errorf("commit message: %q", got)
	}
}

func TestShowPrintsTheFocusedView(t *testing.T) {
	c := newTestCrew(t, "git")
	if err := writeLedgerFormat(filepath.Join(c.Home, "projects", "p")); err != nil {
		t.Fatal(err)
	}
	const text = "---\nid: 001-a\nworker_job: 12ab\n---\n# A\n<!-- Guidance. -->\n"
	for kind, dir := range map[string]string{"task": "tasks", "goal": "goals", "proposal": "proposals"} {
		writeFile(t, c.Crew, text, "projects", "p", dir, "001-a.md")
		printed := watchTerminal(t)
		err := cmdShow(c.Crew, []string{kind, "001-a"})
		if got := printed(); err != nil || got != "---\nid: 001-a\n---\n# A\n" {
			t.Errorf("show %s = %q, %v", kind, got, err)
		}
	}
}

// crew get gives the status a driven task's step gives it, or no status and why
// when crew can't tell, and never the one in its file.
func TestGetGivesADrivenTasksStatus(t *testing.T) {
	c, task := nowLedger(t)
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	if got := crewPrints(t, c, "get", "001-task", "status"); got != "pr-open" {
		t.Errorf("crew get prints %q, want pr-open", got)
	}

	c, _, why := stuckTask(t)
	if out, err := runCrew(t, c, "get", "001-task", "status"); err == nil || !strings.Contains(err.Error(), why) || out != "" {
		t.Errorf("crew get prints %q and fails with %v, want no status, and why: %s", out, err, why)
	}
}

// crew list goes by the status a driven task's step gives it, and says why when
// crew can't tell.
func TestListGoesByADrivenTasksStatus(t *testing.T) {
	c, task := nowLedger(t)
	add(t, task, Record{Payload: &Stepped{Step: "with-user", Move: "HandedOver"}})
	if out := crewPrints(t, c, "list", "--project", "p", "--status", "pr-open"); !strings.Contains(out, "001-task") {
		t.Errorf("crew list --status pr-open leaves out 001-task:\n%s", out)
	}

	c, _, why := stuckTask(t)
	if out := crewPrints(t, c, "list", "--project", "p", "--status", "unknown"); !strings.Contains(out, " unknown") || !strings.Contains(out, why) {
		t.Errorf("crew list --status unknown prints\n%s\nwant 001-task as unknown, and why: %s", out, why)
	}
}
