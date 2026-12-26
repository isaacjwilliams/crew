package main

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// redTask is withUserTask's, where CI has gone red on the head since: crew ci-fix
// has recorded the round, and GitHub Actions run 7 failed. red is that head's
// short SHA.
func redTask(t *testing.T) (f testCrew, task Task, wt gitRepo, red string) {
	t.Helper()
	f, task, wt = withUserTask(t)
	f.fakes.gh.Login = "crewbot"
	if err := task.AppendToSection("## Review rounds", ""); err != nil {
		t.Fatal(err)
	}
	f.goesRed(t, task, 7)
	return f, task, wt, shortSHA(wt.git("rev-parse", "HEAD"))
}

// goesRed has CI fail on the branch's head in the GitHub Actions run with the ID
// run, and crew ci-fix report it.
func (f testCrew) goesRed(t *testing.T, task Task, run int) {
	t.Helper()
	head, err := branchHead(task)
	if err != nil {
		t.Fatal(err)
	}
	f.set(t, task, "status", string(PROpen))
	f.fakes.change(func() {
		f.fakes.gh.PRs[0].Head, f.fakes.gh.PRs[0].Failed = head, []string{"test"}
		f.fakes.gh.Runs = append(f.fakes.gh.Runs, ciRun{ID: run, Workflow: "suites", Head: head, Attempt: 1, Status: "completed", Conclusion: "failure"})
	})
	defer f.unlock()
	if err := cmdCIFix(f.Crew, []string{testTask}); err != nil {
		t.Fatal(err)
	}
}

// explains is a turn that returns what it says of the red CI on each commit.
func explains(commits ...worker.RedCommit) func() string {
	return func() string { return returning(worker.CIExplained{Commits: commits}) }
}

const flaky = "A test timed out waiting for a port."

// flakyOn is the red CI on head that the branch didn't cause.
func flakyOn(head string) worker.RedCommit { return worker.RedCommit{Commit: head, Why: flaky} }

// unsortedOn is the red CI on head that the branch caused, and fix fixed.
func unsortedOn(head, fix string) worker.RedCommit {
	return worker.RedCommit{Commit: head, BranchCaused: true, Why: "The list was unsorted.", Done: "Fixed in " + fix + ": it's sorted."}
}

// ciComments are what crew said on the PR of red CI, without the lines crew
// adds to every comment.
func (f testCrew) ciComments(t *testing.T) (comments []string) {
	t.Helper()
	for _, c := range f.fakes.gh.Comments {
		_, text, found := strings.Cut(c.Body, "## CI was red\n\n")
		if !found {
			t.Errorf("crew commented\n%s\nwant only why CI was red", c.Body)
		}
		text, _, _ = strings.Cut(text, "\n\n<!-- crew ci-summary:")
		comments = append(comments, text)
	}
	return comments
}

// aCIComment is ciComment's text, as ciComments gives it.
func aCIComment(head, why, done string) string {
	return "**What failed:** test on " + head + ".\n\n**Why:** " + why + "\n\n**What was done:** " + done
}

// wantSettled checks that the task was handed over after moves, that crew said
// comments on its PR, and how many rounds of red CI count toward MAX_CI_FIXES.
func (f testCrew) wantSettled(t *testing.T, task Task, moves, comments []string, counted int) {
	t.Helper()
	if got := movesOf(t, task); !slices.Equal(got, moves) {
		t.Errorf("the task made the moves %q, want %q; drive.log holds\n%s", got, moves, f.driveLog(t))
	}
	if got := f.ciComments(t); !slices.Equal(got, comments) {
		t.Errorf("crew commented %q, want %q", got, comments)
	}
	if n := ciFixes(recordsAfter(t, task, 0)); n != counted {
		t.Errorf("%d rounds count toward MAX_CI_FIXES, want %d", n, counted)
	}
}

// fixesRedCI are the turns that settle red CI the branch caused, with a fix, and
// then gather the evidence again on it. fix is the fix's SHA once it's made.
func fixesRedCI(wt gitRepo, red string) (turns []func() string, fix *string) {
	fix = new(string)
	return []func() string{func() string {
		*fix = wt.commit("Sort by name", "c.go", "package a\n")
		return explains(unsortedOn(red, shortSHA(*fix)))()
	}, func() string { return gathers(checked(*fix))() }}, fix
}

// fixedMoves are the moves of a task whose red CI those turns settle.
var fixedMoves = []string{"CIRed", "Explained", "RefusedEvidence", "AllHeldNoPR", moveHandedOver}

// Red CI the branch caused takes one call to fix. The PR says what fixed it, the
// evidence is gathered again on the fix, and the task is handed over with no
// review. The round counts toward MAX_CI_FIXES.
func TestRedCITheBranchCausedIsFixed(t *testing.T) {
	f, task, wt, red := redTask(t)
	turns, fix := fixesRedCI(wt, red)
	started := f.driveTurns(t, task, takingTurns(t, turns...))

	if len(started) != 2 {
		t.Fatalf("crew made %d calls, want the fix's and the evidence's", len(started))
	}
	if told := "- " + red + ": test. Its GitHub Actions runs: 7 (suites, attempt 1: failure)."; !strings.Contains(started[0].Prompt, told) {
		t.Errorf("the call was told\n%s\nwant it to name the red CI: %q", started[0].Prompt, told)
	}
	f.wantSettled(t, task, fixedMoves, []string{aCIComment(red, "The list was unsorted.", "Fixed in "+shortSHA(*fix)+": it's sorted.")}, 1)
	if at := f.originsBranch(t); at != *fix {
		t.Errorf("origin has the branch at %s, want the fix, %s", at, *fix)
	}
}

// The call is told of a red commit's runs however many newer ones the branch has.
func TestTheCallIsToldOfRunsBehindManyNewerOnes(t *testing.T) {
	f, task, wt, red := redTask(t)
	newer := make([]ciRun, 150)
	for i := range newer {
		newer[i] = ciRun{ID: 100 + i, Workflow: "suites", Head: strings.Repeat("0", 40), Attempt: 1, Status: "completed", Conclusion: "success"}
	}
	f.fakes.gh.Runs = append(newer, f.fakes.gh.Runs...)
	turns, _ := fixesRedCI(wt, red)
	started := f.driveTurns(t, task, takingTurns(t, turns...))
	if told := "Its GitHub Actions runs: 7 (suites, attempt 1: failure)."; !strings.Contains(started[0].Prompt, told) {
		t.Errorf("the call was told\n%s\nwant %q", started[0].Prompt, told)
	}
}

// Red CI the branch didn't cause takes one call and is handed over at once. The
// round doesn't count, and the PR says whom the red CI waits on, if anyone.
func TestRedCITheBranchDidntCauseIsExplained(t *testing.T) {
	rerun := func(status, conclusion string) func(*fakeGH, gitRepo) {
		return func(gh *fakeGH, _ gitRepo) {
			gh.Runs[0].Attempt, gh.Runs[0].Status, gh.Runs[0].Conclusion = 2, status, conclusion
		}
	}
	otherCI := func(gh *fakeGH, _ gitRepo) { gh.Runs = nil }
	nobody := func(*fakeGH, gitRepo) {}
	for name, c := range map[string]struct {
		ready func(*fakeGH, gitRepo)
		says  worker.RedCommit // without its commit and why
		done  string
	}{
		"nobody reran it": {nobody, worker.RedCommit{}, "Nothing in this PR caused it. Someone needs to rerun suites."},
		"two of its workflow's runs are red": {func(gh *fakeGH, _ gitRepo) { gh.Runs = append(gh.Runs, gh.Runs[0]) },
			worker.RedCommit{}, "Nothing in this PR caused it. Someone needs to rerun suites."},
		"the base branch is red too":         {nobody, worker.RedCommit{BaseFails: true}, "Nothing in this PR caused it: main fails the same way, so it needs a fix there."},
		"someone's rerun passed":             {rerun("completed", "success"), worker.RedCommit{}, "Nothing in this PR caused it. A rerun of the failed jobs passed."},
		"someone's rerun failed":             {rerun("completed", "failure"), worker.RedCommit{}, "Nothing in this PR caused it. The rerun failed again, so it's waiting on a person."},
		"someone's rerun is going":           {rerun("in_progress", ""), worker.RedCommit{}, "Nothing in this PR caused it. The failed jobs are running again."},
		"someone's rerun was cancelled":      {rerun("completed", "cancelled"), worker.RedCommit{}, "Nothing in this PR caused it. The rerun didn't finish, so it's waiting on a person."},
		"someone's rerun waits for approval": {rerun("waiting", ""), worker.RedCommit{}, "Nothing in this PR caused it. The rerun didn't finish, so it's waiting on a person."},
		"the call's rerun of other CI passed": {otherCI, worker.RedCommit{Done: "A rerun of test passed."},
			"Nothing in this PR caused it. A rerun of test passed."},
		"other CI, which nobody reran": {otherCI, worker.RedCommit{}, "Nothing in this PR caused it. Someone needs to rerun test."},
		"both kinds of CI are red": {nobody, worker.RedCommit{Done: "lint failed again when it was rerun, so it's waiting on a person."},
			"Nothing in this PR caused it. Someone needs to rerun suites. lint failed again when it was rerun, so it's waiting on a person."},
		"the branch has newer commits": {func(_ *fakeGH, wt gitRepo) { wt.git("commit", "--quiet", "--allow-empty", "-m", "Say more") },
			worker.RedCommit{}, "Nothing in this PR caused it. The branch has newer commits since, and CI runs on those."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt, red := redTask(t)
			f.fakes.change(func() { c.ready(&f.fakes.gh, wt) })
			c.says.Commit, c.says.Why = red, flaky
			if started := f.driveTurns(t, task, takingTurns(t, explains(c.says))); len(started) != 1 {
				t.Errorf("crew made %d calls, want one", len(started))
			}
			f.wantSettled(t, task, []string{"CIRed", "Explained", moveHandedOver}, []string{aCIComment(red, flaky, c.done)}, 0)
		})
	}
}

// While GitHub is out of reach no call starts, since crew can't tell it which
// runs are red. Once a call has returned, its return is kept, and crew comments
// and records the cause later, with no second call.
func TestRedCIWaitsForGitHub(t *testing.T) {
	f, task, _, red := redTask(t)
	down := func(down bool) { f.fakes.change(func() { f.fakes.gh.Down = down }) }
	a := takingTurns(t, func() string {
		down(true)
		return explains(flakyOn(red))()
	})
	waits := func(calls int) {
		t.Helper()
		f.driveTurns(t, task, a)
		if len(a.started) != calls || lastStep(t, task) != "fixing-ci" || !strings.Contains(f.driveLog(t), "error connecting to api.github.com") {
			t.Errorf("crew made %d calls and is at %s, want %d and to wait at fixing-ci; drive.log holds\n%s", len(a.started), lastStep(t, task), calls, f.driveLog(t))
		}
	}
	down(true)
	waits(0)
	if slices.ContainsFunc(recordsAfter(t, task, 0), func(r Record) bool { return r.Called() != nil }) {
		t.Error("crew recorded a call it didn't start")
	}
	down(false)
	waits(1)
	waits(1)
	down(false)
	f.driveTurns(t, task, a)
	if len(a.started) != 1 {
		t.Errorf("crew made %d calls, want one", len(a.started))
	}
	f.wantSettled(t, task, []string{"CIRed", "Explained", moveHandedOver}, []string{aCIComment(red, flaky, "Nothing in this PR caused it. Someone needs to rerun suites.")}, 0)
}

// A PR whose conversation is locked never takes the comment, so crew gives up on
// it and hands the task over.
func TestRedCIOnALockedPRIsHandedOver(t *testing.T) {
	f, task, _, red := redTask(t)
	f.fakes.gh.Refuses = func(string) string { return "gh: Unable to create comment because issue is locked. (HTTP 403)" }
	f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))
	f.wantSettled(t, task, []string{"CIRed", "Explained", moveHandedOver}, nil, 0)
	if want := "crew gave up on saying on the PR why CI was red on " + red + ": the PR's conversation is locked"; !strings.Contains(f.driveLog(t), want) {
		t.Errorf("drive.log holds\n%s\nwant %q", f.driveLog(t), want)
	}
}

// Someone may record another cause with crew ci-summary while crew is commenting.
// The last word on record is still the one crew's comment gives.
func TestTheCauseOnRecordIsTheOneCrewCommented(t *testing.T) {
	f, task, _, red := redTask(t)
	add(t, task, Record{Payload: &CICause{Head: red, BranchCaused: false}})
	f.whileRuns([]string{"gh", "api"}, func() { add(t, task, Record{Payload: &CICause{Head: red, BranchCaused: true}}) })
	f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))
	// The one there before, crew ci-summary's as crew comments, and crew's own.
	if words, want := ciWordsByHead(recordsAfter(t, task, 0))[red], (CIWords{false, true, false}); !slices.Equal(words, want) {
		t.Errorf("the causes on record are %v, want %v", words, want)
	}
}

// One call settles every round of red CI so far, each red commit by its own cause,
// even when it asks a question first. The comments that came before, with and
// after them are then answered once, in a hand-over of their own. The conflicts and
// review requests are left for their own steps.
func TestRedCITakesUpEveryRoundOfItsKindOnce(t *testing.T) {
	f, task, wt, older := redTask(t)
	conflict := BaseConflict{Base: "main", At: "abc1234"}
	commented(t, task, 2, convo("5", "Why?"))
	newer := shortSHA(wt.commit("Sort by name", "c.go", "package a\n"))
	f.recordAllButTheBody(t, task, wt.git("rev-parse", "HEAD"))
	recordRounds(t, task, testRound{"2026-12-20 16:30", Round{Number: 3, RedCI: RedCI{Head: newer, Checks: []string{"test"}},
		Conflict: conflict, ReviewRequests: []string{"crew review"}, Comments: []UserComment{convo("6", "Rename it.")}}})
	commented(t, task, 4, convo("7", "And this?"))

	a := takingTurns(t, func() string { return asks }, explains(unsortedOn(older, newer), flakyOn(newer)), replying("5", "6", "7"))
	f.driveTurns(t, task, a)
	answerOpen(t, task, "The newer one is flaky.")
	f.driveTurns(t, task, a)
	f.driveTurns(t, task, a) // finds nothing more to take up

	if len(a.started) != 3 {
		t.Fatalf("crew made %d calls, want the one that asked, the one that settled it and the replies'", len(a.started))
	}
	for _, head := range []string{older, newer} {
		if !strings.Contains(a.started[0].Prompt, "- "+head+": test.") {
			t.Errorf("the call wasn't told of the red CI on %s", head)
		}
	}
	f.wantSettled(t, task, []string{"CIRed", "Asked", moveAnswered, "Explained", moveHandedOver, "Comments", "Answered", moveHandedOver}, []string{
		aCIComment(older, "The list was unsorted.", "Fixed in "+newer+": it's sorted."),
		aCIComment(newer, flaky, "Nothing in this PR caused it. Someone needs to rerun test."),
	}, 1)
	wantAnswered(t, task, []string{"5", "6", "7"})
	wantSteps(t, task, "fixing-ci 3", "blocked", "fixing-ci", "handing-over", "with-user", "answering 4", "handing-over", "with-user")
	records := recordsAfter(t, task, 0)
	if got := lastPending(records, worker.MergingBase{}); got != 3 {
		t.Errorf("the round pending for its conflict is %d, want 3", got)
	}
	if got := takenUpThrough(steppedInOrder(records), worker.Reviewing{}); got != 0 {
		t.Errorf("a move took up review requests up to round %d, want none to", got)
	}
}

// Wherever a driver stops on its way through a round of red CI, the next one
// carries on: no finished call runs again, the PR gets one comment, and the
// round's cause is recorded, and counts, once.
func TestRedCICarriesOnAfterAStop(t *testing.T) {
	comments := "repos/{owner}/{repo}/issues/12/comments"
	runs := func(args ...string) func(*testing.T, testCrew, Task) {
		return func(_ *testing.T, f testCrew, _ Task) { f.whileRuns(args, runtime.Goexit) }
	}
	// The driver's writes to the records, in order: the move to the step, the call,
	// the cause, and the move on from the step.
	writes := func(nth int) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, _ testCrew, task Task) { failWrite(t, task.RecordsPath(), nth) }
	}
	for name, stopAs := range map[string]func(*testing.T, testCrew, Task){
		"the move to the step is recorded":     writes(1),
		"the runs are read":                    runs("gh", "run", "list"),
		"the PR's comments are read":           runs("gh", "api", comments),
		"the comment is posted":                runs("gh", "api", "--silent", comments),
		"GitHub has the comment":               func(_ *testing.T, f testCrew, _ Task) { f.fakes.gh.Posted = runtime.Goexit },
		"the round's cause is recorded":        writes(3),
		"the move to the hand-over's recorded": writes(4),
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt, red := redTask(t)
			turns, fix := fixesRedCI(wt, red)
			a := takingTurns(t, turns...)
			stopAs(t, f, task)
			err, stopped := fmt.Errorf("it died"), make(chan struct{})
			go func() {
				defer close(stopped)
				err = f.drive(task, a, stepPrompt)
			}()
			if <-stopped; err == nil {
				t.Fatal("the driver didn't stop")
			}
			f.fakes.change(func() { f.fakes.onRun, f.fakes.gh.Posted = nil, nil })
			f.driveTurns(t, task, a)

			causes := 0
			for _, r := range recordsAfter(t, task, 0) {
				if r.CICause() != nil {
					causes++
				}
			}
			if len(a.started) != 2 || causes != 1 {
				t.Errorf("crew made %d calls and recorded %d causes, want the fix's call, the evidence's and one cause", len(a.started), causes)
			}
			f.wantSettled(t, task, fixedMoves, []string{aCIComment(red, "The list was unsorted.", "Fixed in "+shortSHA(*fix)+": it's sorted.")}, 1)
		})
	}
}

// A call that was at work when its driver died is carried on by the step's next
// call, which is told of the red CI again and that one was cut short.
func TestACutShortCallOnRedCIIsCarriedOn(t *testing.T) {
	nothingLeftRunning(t)
	f, task, _, red := redTask(t)
	a := watched(t, agenttest.Exits())
	a.during = func() {
		a.call.CloseInput()
		<-a.exited
		runtime.Goexit()
	}
	f.driveUntilDead(task, a)
	a.left = true
	a.starting = func(agent.Spec) error {
		a.Then(agenttest.Returns(explains(flakyOn(red))()))
		return nil
	}
	f.driveTurns(t, task, a)
	if len(a.started) != 2 {
		t.Fatalf("crew made %d calls, want the one cut short and the next", len(a.started))
	}
	for _, told := range []string{"- " + red + ": test. Its GitHub Actions runs: 7 (suites, attempt 1: failure).", cutShortTold} {
		if !strings.Contains(a.started[1].Prompt, told) {
			t.Errorf("the next call was told\n%s\nwant %q in it", a.started[1].Prompt, told)
		}
	}
}

// A return has to say why CI was red on each red commit. Where the branch caused
// it, it has to say what fixed it, on a branch that has moved on from there.
func TestCheckCIExplained(t *testing.T) {
	f, task, wt, older := redTask(t)
	newer := shortSHA(wt.commit("Sort by name", "c.go", "package a\n"))
	add(t, task, Record{Payload: &Round{Number: 2, PR: "12", RedCI: RedCI{Head: newer, Checks: []string{"test"}}}})
	add(t, task, Record{Payload: &Stepped{Step: "fixing-ci", Move: "CIRed", Round: 2}})
	check := func(commits ...worker.RedCommit) string {
		err := checkCIExplained(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), worker.CIExplained{Commits: commits})
		if err == nil {
			return ""
		}
		return err.Error()
	}
	bothCaused := unsortedOn(older, newer)
	bothCaused.BaseFails = true
	each := "it has to explain the red CI on each of these commits once, and on no other (commits): " + older + ", " + newer
	uncommitted := "it says the branch caused the red CI on " + newer + " (branch_caused), but the branch is still there: commit the fix"
	for name, c := range map[string]struct {
		commits []worker.RedCommit
		want    string
	}{
		"neither is the branch's":        {[]worker.RedCommit{flakyOn(older), flakyOn(newer)}, ""},
		"the older is, and is fixed":     {[]worker.RedCommit{flakyOn(newer), unsortedOn(older, newer)}, ""},
		"the newer is, and isn't fixed":  {[]worker.RedCommit{flakyOn(older), unsortedOn(newer, "abc1234")}, uncommitted},
		"one is left out":                {[]worker.RedCommit{flakyOn(newer)}, each},
		"one is explained twice":         {[]worker.RedCommit{flakyOn(older), flakyOn(newer), flakyOn(newer)}, each},
		"the base caused the branch's":   {[]worker.RedCommit{bothCaused, flakyOn(newer)}, "it says both that the branch caused the red CI on " + older + " (branch_caused) and that the base branch fails the same way (base_fails): only one can be true"},
		"no cause, and nothing it fixed": {[]worker.RedCommit{{Commit: older, BranchCaused: true, Why: " ", Done: " "}, flakyOn(newer)}, "it doesn't say why CI was red on " + older + " (why)\nit says the branch caused the red CI on " + older + " (branch_caused), but not what fixed it (done)"},
	} {
		if got := check(c.commits...); got != c.want {
			t.Errorf("%s: crew says\n%q\nwant\n%q", name, got, c.want)
		}
	}
	fix := shortSHA(wt.commit("Sort them all", "c.go", "package a // sorted\n"))
	if got := check(flakyOn(older), unsortedOn(newer, fix)); got != "" {
		t.Errorf("crew refuses a fix that's committed: %q", got)
	}
}

// The CI comment crew posts is laid out and worded as templates/ci-comment.md,
// which an agent fills in for crew ci-summary, has it.
func TestCICommentFollowsItsTemplate(t *testing.T) {
	file, err := os.ReadFile("../../templates/ci-comment.md")
	if err != nil {
		t.Fatal(err)
	}
	template := strings.Join(strings.Fields(string(file)), " ")
	said := []string{fmt.Sprintf(baseFails, "<base>")}
	for _, stands := range []string{newerCommits, fmt.Sprintf(needsRerun, "<check>, <check>"), rerunPassed, rerunFailed, rerunGoing, rerunUnfinished} {
		said = append(said, notTheBranch+stands)
	}
	for _, s := range said {
		if !strings.Contains(template, `"`+s+`"`) {
			t.Errorf("the template doesn't have %q", s)
		}
	}
	_, layout, _ := strings.Cut(string(file), "-->\n")
	got := ciComment(RedCI{Head: "<short sha>", Checks: []string{"<check>", "<check>"}},
		"<the cause, in a sentence or two: what the log showed>", "<from the list above>")
	if got != layout {
		t.Errorf("ciComment writes:\n%s\nthe template has:\n%s", got, layout)
	}
}
