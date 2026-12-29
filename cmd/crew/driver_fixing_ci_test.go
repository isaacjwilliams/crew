package main

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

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

// finishes has GitHub finish the runs that are still going, in their order, with
// each of conclusions.
func (f testCrew) finishes(conclusions ...string) {
	f.fakes.change(func() {
		for i := range f.fakes.gh.Runs {
			if r := &f.fakes.gh.Runs[i]; r.going() && len(conclusions) > 0 {
				r.Status, r.Conclusion = "completed", conclusions[0]
				conclusions = conclusions[1:]
			}
		}
	})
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

// The call is told of each red commit's own runs. When crew lists only some of the
// branch's, it doesn't say that a commit has none.
func TestRedCITold(t *testing.T) {
	f, task, wt, older := redTask(t)
	newer := shortSHA(wt.commit("Sort by name", "c.go", "package a\n"))
	add(t, task, Record{Payload: &Round{Number: 2, PR: "12", RedCI: RedCI{Head: newer, Checks: []string{"lint"}}}})
	add(t, task, Record{Payload: &Stepped{Step: "fixing-ci", Move: "CIRed", Round: 2}})
	reds, notListed := f.fakes.gh.Runs, "None of the branch's newest 1000 GitHub Actions runs is on it."
	for unrelated, c := range map[int]struct{ older, newer string }{
		150:  {"Its GitHub Actions runs: 7 (suites, attempt 1: failure).", "GitHub Actions has no runs on it."},
		1000: {notListed, notListed},
	} {
		f.fakes.gh.Runs = append(slices.Repeat([]ciRun{{Head: strings.Repeat("0", 40)}}, unrelated), reds...)
		want := "CI is red on:\n- " + older + ": test. " + c.older + "\n- " + newer + ": lint. " + c.newer
		if got, err := (driver{Crew: f.Crew, task: task}).redCITold(recordsAfter(t, task, 0)); err != nil || got != want {
			t.Errorf("behind %d newer runs, redCITold gave %q and %v, want %q", unrelated, got, err, want)
		}
	}
}

// explainedMoves are the moves of a task whose red CI the branch didn't cause.
var explainedMoves = []string{"CIRed", "Explained", moveHandedOver}

// Red GitHub Actions runs the branch didn't cause are rerun once, unless somebody
// has already. crew comments once they've all finished, with no second call, and
// the round doesn't count.
func TestRedCITheBranchDidntCauseIsRerunOnce(t *testing.T) {
	lint := ciRun{ID: 8, Workflow: "lint", Attempt: 1, Status: "completed", Conclusion: "failure"}
	rerun := lint
	rerun.Attempt = 2
	for name, c := range map[string]struct {
		beside    []ciRun // the commit's runs besides 7, of suites
		baseFails bool    // what the call says, and done
		done      string
		reruns    []int
		ends      []string // how the reruns end
		says      string
	}{
		"it passes":                 {reruns: []int{7}, ends: []string{"success"}, says: "A rerun of suites passed."},
		"other CI is red too":       {done: "Someone needs to rerun build.", reruns: []int{7}, ends: []string{"success"}, says: "A rerun of suites passed. Someone needs to rerun build."},
		"the base fails too":        {baseFails: true, reruns: []int{7}, ends: []string{"success"}, says: "A rerun of suites passed."},
		"two runs are red":          {beside: []ciRun{lint}, reruns: []int{7, 8}, ends: []string{"failure", "success"}, says: "A rerun of suites failed again, so it's waiting on a person. A rerun of lint passed."},
		"somebody reran one of two": {beside: []ciRun{rerun}, reruns: []int{7}, ends: []string{"success"}, says: "A rerun of lint failed again, so it's waiting on a person. A rerun of suites passed."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt, red := redTask(t)
			for _, r := range c.beside {
				r.Head = wt.git("rev-parse", "HEAD")
				f.fakes.gh.Runs = append(f.fakes.gh.Runs, r)
			}
			says := flakyOn(red)
			says.BaseFails, says.Done = c.baseFails, c.done
			opening := notTheBranch
			if c.baseFails {
				opening = fmt.Sprintf(baseFails, "main")
			}
			a := takingTurns(t, explains(says))
			for i := range c.ends {
				f.driveTurns(t, task, a)
				if said := f.ciComments(t); len(said) != 0 || lastStep(t, task) != "fixing-ci" {
					t.Errorf("crew said %q and is at %s, want it to wait at fixing-ci", said, lastStep(t, task))
				}
				f.finishes(c.ends[i])
			}
			f.driveTurns(t, task, a)
			if got := f.fakes.gh.Reruns; len(a.started) != 1 || !slices.Equal(got, c.reruns) {
				t.Errorf("crew made %d calls and reran %v, want one and %v", len(a.started), got, c.reruns)
			}
			f.wantSettled(t, task, explainedMoves, []string{aCIComment(red, flaky, opening+" "+c.says)}, 0)
		})
	}
}

// When the branch moves on while crew's rerun runs, the red commit's comment still
// says how the rerun went, however many runs the newer commits have. A run that
// goes red there later isn't rerun.
func TestARerunIsToldThoughTheBranchMovedOn(t *testing.T) {
	f, task, wt, red := redTask(t)
	a := takingTurns(t, explains(flakyOn(red)))
	f.driveTurns(t, task, a)
	wt.git("commit", "--quiet", "--allow-empty", "-m", "Say more")
	newer := ciRun{Workflow: "lint", Head: wt.git("rev-parse", "HEAD"), Attempt: 1, Status: "completed", Conclusion: "success"}
	f.fakes.change(func() {
		late := ciRun{ID: 8, Workflow: "e2e", Head: f.fakes.gh.Runs[0].Head, Attempt: 1, Status: "completed", Conclusion: "failure"}
		f.fakes.gh.Runs = append(slices.Repeat([]ciRun{newer}, maxRunsListed), append(f.fakes.gh.Runs, late)...)
	})
	f.driveTurns(t, task, a)
	if said := f.ciComments(t); len(said) != 0 {
		t.Errorf("crew said %q while the rerun was going", said)
	}
	f.finishes("success")
	f.driveTurns(t, task, a)
	if got := f.fakes.gh.Reruns; !slices.Equal(got, []int{7}) {
		t.Errorf("crew reran %v, want only 7", got)
	}
	f.wantSettled(t, task, explainedMoves,
		[]string{aCIComment(red, flaky, notTheBranch+" A rerun of suites passed. "+newerCommits)}, 0)
}

// Wherever crew's one request ends up, crew never makes a second. A run GitHub
// shows no rerun of is left to a person.
func TestCrewAsksForARerunOnce(t *testing.T) {
	was := rerunShows
	t.Cleanup(func() { rerunShows = was })
	rerunShows = 0
	dies := func(run string) func(*testing.T, testCrew, Task) {
		return func(_ *testing.T, f testCrew, _ Task) {
			f.whileRuns([]string{"gh", "run", "rerun", run}, runtime.Goexit)
		}
	}
	fails := func(how string, behind bool) func(*testing.T, testCrew, Task) {
		return func(_ *testing.T, f testCrew, _ Task) {
			f.fakes.gh.RerunFails = how
			if behind {
				f.fakes.gh.Behind = slices.Clone(f.fakes.gh.Runs)
			}
		}
	}
	const both, passed = "Someone needs to rerun suites, lint.", "A rerun of suites, lint passed."
	for name, c := range map[string]struct {
		meets  func(*testing.T, testCrew, Task)
		reruns []int
		says   string
	}{
		"GitHub refuses it":                {fails("refused", false), nil, both},
		"the answer is lost":               {fails("lost", false), []int{7, 8}, passed},
		"the answer is lost, never listed": {fails("lost", true), []int{7, 8}, both},
		"GitHub never lists it":            {fails("", true), []int{7, 8}, both},
		// The driver's third write to the records, after the move and the call.
		"crew stops before the record":  {func(t *testing.T, _ testCrew, task Task) { failWrite(t, task.RecordsPath(), 3) }, []int{7, 8}, passed},
		"crew stops before the request": {dies("7"), []int{8}, "Someone needs to rerun suites. A rerun of lint passed."},
		"crew stops after the request":  {dies("8"), []int{7}, "Someone needs to rerun lint. A rerun of suites passed."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt, red := redTask(t)
			f.fakes.gh.Runs = append(f.fakes.gh.Runs, ciRun{ID: 8, Workflow: "lint", Head: wt.git("rev-parse", "HEAD"), Attempt: 1, Status: "completed", Conclusion: "failure"})
			a := takingTurns(t, explains(flakyOn(red)))
			c.meets(t, f, task)
			f.driveUntilDead(task, a)
			f.fakes.change(func() { f.fakes.onRun = nil })
			for range 5 { // enough for both runs to be asked for, found unlisted and given up on
				f.finishes("success", "success")
				if len(f.ciComments(t)) == 0 {
					f.driveTurns(t, task, a)
				}
			}
			if got := f.fakes.gh.Reruns; len(a.started) != 1 || !slices.Equal(got, c.reruns) {
				t.Errorf("crew made %d calls and GitHub reran %v, want one and %v", len(a.started), got, c.reruns)
			}
			f.wantSettled(t, task, explainedMoves, []string{aCIComment(red, flaky, notTheBranch+" "+c.says)}, 0)
		})
	}
}

// GitHub has rerunShows to list a rerun from when a later driver finds it doesn't.
// The request's own record says nothing of that: recording it may have taken long.
func TestHowLongGitHubHasToListARerun(t *testing.T) {
	for name, c := range map[string]struct {
		unlisted bool // what the last record says
		ago      time.Duration
		told     bool
	}{
		"asked long ago, and not looked for since": {false, 2 * rerunShows, false},
		"found unlisted a moment ago":              {true, rerunShows - time.Minute, false},
		"found unlisted long enough ago":           {true, rerunShows, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt, red := redTask(t)
			add(t, task, Record{At: time.Now().Add(-c.ago), Payload: &CIRerun{Run: 7, Head: wt.git("rev-parse", "HEAD"), Unlisted: c.unlisted}})
			f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))
			if said := f.ciComments(t); (len(said) == 1) != c.told || len(f.fakes.gh.Reruns) != 0 {
				t.Errorf("crew said %q and reran %v, want a comment: %v, and no rerun", said, f.fakes.gh.Reruns, c.told)
			}
		})
	}
}

// What the PR is told of red CI the branch didn't cause: the base branch comes
// first, then the runs, or newer commits, and what the call adds of CI that runs
// elsewhere. A red run on a commit the branch has moved on from isn't rerun.
func TestDoneAboutCITheBranchDidntCause(t *testing.T) {
	const notCaused = "Nothing in this PR caused it"
	red := []ciRun{{ID: 7, Workflow: "suites", Attempt: 1, Status: "completed", Conclusion: "failure"}}
	rerun := []ciRun{{ID: 7, Workflow: "suites", Attempt: 2, Status: "completed", Conclusion: "failure"}}
	rerunning := []ciRun{{ID: 7, Workflow: "suites", Attempt: 2, Status: "in_progress"}}
	const failedAgain = "A rerun of suites failed again, so it's waiting on a person."
	for name, c := range map[string]struct {
		runs    []ciRun // on the red commit
		says    worker.RedCommit
		movedOn bool
		want    string
	}{
		"the base branch is red too":       {rerun, worker.RedCommit{BaseFails: true}, false, notCaused + ": main fails the same way, so it may need a fix there. " + failedAgain},
		"the branch has newer commits":     {red, worker.RedCommit{}, true, notCaused + ". The branch has newer commits since, and CI runs on those."},
		"somebody reruns an older commit":  {rerunning, worker.RedCommit{}, true, notCaused + ". The branch has newer commits since, and CI runs on those."},
		"the call reran other CI":          {nil, worker.RedCommit{Done: "A rerun of test passed."}, false, notCaused + ". A rerun of test passed."},
		"nobody reran other CI":            {nil, worker.RedCommit{}, false, notCaused + ". Someone needs to rerun test."},
		"GitHub Actions and other CI fail": {rerun, worker.RedCommit{Done: "A rerun of lint passed."}, false, notCaused + ". " + failedAgain + " A rerun of lint passed."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := withUserTask(t)
			head := wt.git("rev-parse", "HEAD")
			for _, r := range c.runs {
				r.Head = head
				f.fakes.gh.Runs = append(f.fakes.gh.Runs, r)
			}
			if c.movedOn {
				wt.git("commit", "--quiet", "--allow-empty", "-m", "Say more")
			}
			d, ci := driver{Crew: f.Crew, task: task}, RedCI{Head: shortSHA(head), Checks: []string{"test"}}
			c.says.Commit = ci.Head
			outcomes, err := d.rerunRedCI(recordsAfter(t, task, 0), []worker.RedCommit{c.says})
			if err != nil {
				t.Fatal(err)
			}
			if got := d.doneAbout(ci, c.says, outcomes[ci.Head]); got != c.want || len(f.fakes.gh.Reruns) != 0 {
				t.Errorf("doneAbout gave %q and reran %v, want %q and no rerun", got, f.fakes.gh.Reruns, c.want)
			}
		})
	}
}

// The PR is told how every red or rerun workflow stands, so none hides another.
func TestRerunsTold(t *testing.T) {
	run := func(workflow string, attempt int, status, conclusion string) ciRun {
		return ciRun{ID: 7, Workflow: workflow, Attempt: attempt, Status: status, Conclusion: conclusion}
	}
	red, passed := run("suites", 1, "completed", "failure"), run("docs", 1, "completed", "success")
	for name, c := range map[string]struct {
		runs []ciRun
		want string
	}{
		"no runs":                     {nil, ""},
		"a first attempt that passed": {[]ciRun{passed}, ""},
		"GitHub shows no rerun":       {[]ciRun{red, passed}, "Someone needs to rerun suites."},
		"one workflow is red twice":   {[]ciRun{red, red}, "Someone needs to rerun suites."},
		"one of its two runs is red":  {[]ciRun{run("suites", 2, "completed", "success"), red}, "Someone needs to rerun suites."},
		"a rerun passed":              {[]ciRun{run("suites", 2, "completed", "success")}, "A rerun of suites passed."},
		"a rerun failed":              {[]ciRun{run("suites", 2, "completed", "failure")}, "A rerun of suites failed again, so it's waiting on a person."},
		"a rerun was cancelled":       {[]ciRun{run("suites", 2, "completed", "cancelled")}, "A rerun of suites didn't finish, so it's waiting on a person."},
		"a rerun waits for approval":  {[]ciRun{run("suites", 2, "waiting", "")}, "A rerun of suites didn't finish, so it's waiting on a person."},
		"GitHub doesn't name them":    {[]ciRun{{ID: 8, Attempt: 1, Conclusion: "failure"}, {ID: 9, Attempt: 1, Conclusion: "failure"}}, "Someone needs to rerun workflow run 8, workflow run 9."},
		"each stands in its own way": {[]ciRun{
			run("lint", 2, "completed", "success"), run("deploy", 2, "waiting", ""),
			run("e2e", 2, "completed", "failure"), red, run("build", 1, "completed", "failure"),
		}, "Someone needs to rerun suites, build. A rerun of e2e failed again, so it's waiting on a person. " +
			"A rerun of deploy didn't finish, so it's waiting on a person. A rerun of lint passed."},
	} {
		t.Run(name, func(t *testing.T) {
			if got := rerunsTold(c.runs); got != c.want {
				t.Errorf("rerunsTold gave %q, want %q", got, c.want)
			}
		})
	}
}

// While GitHub is out of reach no call starts, since crew can't tell it which
// runs are red. Once a call has returned, its return is kept, and crew asks for the
// rerun, comments and records the cause later, with no second call.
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
	if slices.ContainsFunc(recordsAfter(t, task, 0), func(r Record) bool { return r.CIRerun() != nil }) {
		t.Error("crew recorded a request it couldn't make")
	}
	down(false)
	waits(1) // for the rerun
	down(true)
	f.finishes("success")
	waits(1)
	down(false)
	f.driveTurns(t, task, a)
	if got := f.fakes.gh.Reruns; len(a.started) != 1 || !slices.Equal(got, []int{7}) {
		t.Errorf("crew made %d calls and reran %v, want one, and 7 once", len(a.started), got)
	}
	f.wantSettled(t, task, explainedMoves, []string{aCIComment(red, flaky, "Nothing in this PR caused it. A rerun of suites passed.")}, 0)
}

// A PR whose conversation is locked never takes the comment, so crew gives up on
// it and hands the task over.
func TestRedCIOnALockedPRIsHandedOver(t *testing.T) {
	f, task, _, red := redTask(t)
	f.fakes.gh.Runs[0].Attempt = 2 // somebody has rerun it
	f.fakes.gh.Refuses = func(string) string { return "gh: Unable to create comment because issue is locked. (HTTP 403)" }
	f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))
	f.wantSettled(t, task, explainedMoves, nil, 0)
	if want := "crew gave up on saying on the PR why CI was red on " + red + ": the PR's conversation is locked"; !strings.Contains(f.driveLog(t), want) {
		t.Errorf("drive.log holds\n%s\nwant %q", f.driveLog(t), want)
	}
}

// Someone may record another cause with crew ci-summary while crew is commenting.
// The last word on record is still the one crew's comment gives.
func TestTheCauseOnRecordIsTheOneCrewCommented(t *testing.T) {
	f, task, _, red := redTask(t)
	f.fakes.gh.Runs[0].Attempt = 2 // somebody has rerun it
	add(t, task, Record{Payload: &CICause{Head: red, BranchCaused: false}})
	f.whileRuns([]string{"gh", "api", "--silent"}, func() { add(t, task, Record{Payload: &CICause{Head: red, BranchCaused: true}}) })
	f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))
	// The one there before, crew ci-summary's as crew comments, and crew's own.
	if words, want := ciWordsByHead(recordsAfter(t, task, 0))[red], (CIWords{false, true, false}); !slices.Equal(words, want) {
		t.Errorf("the causes on record are %v, want %v", words, want)
	}
}

// A comment on why a commit's CI was red that's on the PR already, as one posted
// before the cutover is, is edited for that commit and left alone for any other.
func TestACICommentAlreadyOnThePRIsEdited(t *testing.T) {
	// The tag is spelled out, since comments on open PRs hold it.
	tag := func(head string) string { return "<!-- crew ci-summary: " + head + " -->" }
	f, task, _, red := redTask(t)
	f.fakes.gh.Runs[0].Attempt = 2 // somebody has rerun it
	body := func(head, text string) string { return commentBody(text, tag(head)) }
	other := body("0000000", "## CI was red\n\nAn older commit's.\n")
	f.fakes.gh.Comments = []fakeComment{
		{ID: 1, Login: "crewbot", Body: other},
		{ID: 2, Login: "crewbot", Body: body(red, "## CI was red\n\nPosted by hand.\n")},
	}
	f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))

	said := aCIComment(red, flaky, "Nothing in this PR caused it. A rerun of suites failed again, so it's waiting on a person.")
	want := []fakeComment{{ID: 1, Login: "crewbot", Body: other}, {ID: 2, Login: "crewbot", Body: body(red, "## CI was red\n\n"+said+"\n")}}
	if got := f.fakes.gh.Comments; !slices.Equal(got, want) {
		t.Errorf("the PR's comments are %+v, want %+v", got, want)
	}
}

// One call settles every round of red CI so far, each red commit by its own cause,
// even when it asks a question first. The comments that came before, with and
// after them are then answered once, in a hand-over of their own. The conflict was
// settled before either, in its own. The review asked for comes last.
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
	f.wantSettled(t, task, []string{"Conflict", "Clean", moveHandedOver, "CIRed", "Asked", moveAnswered, "Explained", moveHandedOver, "Comments", "Answered", moveHandedOver, moveReviewAsked}, []string{
		aCIComment(older, "The list was unsorted.", "Fixed in "+newer+": it's sorted."),
		aCIComment(newer, flaky, "Nothing in this PR caused it. Someone needs to rerun test."),
	}, 1)
	wantAnswered(t, task, []string{"5", "6", "7"})
	wantSteps(t, task, "merging-base 3", "handing-over", "with-user", "fixing-ci 3", "blocked", "fixing-ci", "handing-over", "with-user", "answering 4", "handing-over", "with-user", "reviewing 3")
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
	said = append(said, sentences(notTheBranch, newerCommits), notTheBranch+" "+fmt.Sprintf(needsRerun, "<check>, <check>"))
	for _, rerun := range []string{rerunPassed, rerunFailed, rerunUnfinished} {
		said = append(said, notTheBranch+" "+fmt.Sprintf(rerun, "<check>"))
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
