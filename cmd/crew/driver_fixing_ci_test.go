package main

import (
	"errors"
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

// redTask is prTask's, handed over with evidence on its head, where CI has gone
// red since: crew ci-fix has recorded the round, and GitHub Actions run 7 failed.
// red is that head's short SHA.
func redTask(t *testing.T) (f testCrew, task Task, wt gitRepo, red string) {
	t.Helper()
	f, task, sha := prTask(t)
	f.fakes.gh.Login = "crewbot"
	if err := task.AppendToSection("## Review rounds", ""); err != nil {
		t.Fatal(err)
	}
	f.recordAll(t, task, sha)
	f.enter(t, task, worker.WithUser{})
	f.goesRed(t, task, 7)
	return f, task, gitRepo{t, f.worktree()}, shortSHA(sha)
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

// finishes has GitHub Actions finish each run that's still going.
func (f testCrew) finishes(conclusion string) {
	f.fakes.change(func() {
		for i := range f.fakes.gh.Runs {
			if r := &f.fakes.gh.Runs[i]; r.going() {
				r.Status, r.Conclusion = "completed", conclusion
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

// ciComment's text, as ciComments gives it.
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

// Red CI the branch caused takes one call to fix. The PR says what fixed it, the
// evidence is gathered again on the fix, and the task is handed over with no
// review. The round counts toward MAX_CI_FIXES.
func TestRedCITheBranchCausedIsFixed(t *testing.T) {
	f, task, wt, red := redTask(t)
	fix := ""
	a := takingTurns(t, func() string {
		fix = wt.commit("Sort by name", "b.go", "package a\n")
		return explains(unsortedOn(red, shortSHA(fix)))()
	}, func() string { return gathers(checked(fix))() })
	started := f.driveTurns(t, task, a)

	if len(started) != 2 {
		t.Fatalf("crew made %d calls, want the fix's and the evidence's", len(started))
	}
	if told := "- " + red + ": test. Red GitHub Actions runs: 7 (suites)."; !strings.Contains(started[0].Prompt, told) {
		t.Errorf("the call was told\n%s\nwant it to name the red CI: %q", started[0].Prompt, told)
	}
	moves := []string{"CIRed", "Explained", "RefusedEvidence", "AllHeldNoPR", moveHandedOver}
	comments := []string{aCIComment(red, "The list was unsorted.", "Fixed in "+shortSHA(fix)+": it's sorted.")}
	f.wantSettled(t, task, moves, comments, 1)
	if len(f.fakes.gh.Reruns) != 0 {
		t.Errorf("crew reran %v, want nothing rerun", f.fakes.gh.Reruns)
	}
}

// Red CI the branch didn't cause changes no code. crew reruns a failed GitHub
// Actions run once, waits for it with no call at work, and says on the PR how it
// went, with what the call adds. The task is handed over at once, and the round
// doesn't count.
func TestRedCITheBranchDidntCauseIsRerunOnce(t *testing.T) {
	for name, c := range map[string]struct {
		ready func(gh *fakeGH) // GitHub, before the call returns
		ends  string           // how the rerun ends; empty when there's none
		done  string           // what the call says
		says  string           // what the PR is told was done
	}{
		"and the rerun passes":            {nil, "success", "", "A rerun of the failed jobs passed."},
		"and the rerun fails":             {nil, "failure", "", "The rerun failed again, so it's waiting on a person."},
		"and the rerun is cancelled":      {nil, "cancelled", "", "The rerun didn't finish, so it's waiting on a person."},
		"and the rerun needs approval":    {func(gh *fakeGH) { r := &gh.Runs[0]; r.Attempt, r.Status, r.Conclusion = 2, "waiting", "" }, "", "", "The rerun didn't finish, so it's waiting on a person."},
		"and the base is red too":         {nil, "failure", "main fails the same way, so it needs a fix there.", "The rerun failed again, so it's waiting on a person. main fails the same way, so it needs a fix there."},
		"and it was rerun already":        {func(gh *fakeGH) { gh.Runs[0].Attempt = 2 }, "", "", "The rerun failed again, so it's waiting on a person."},
		"on other CI, which passed again": {func(gh *fakeGH) { gh.Runs = nil }, "", "A rerun of the failed build passed.", "A rerun of the failed build passed."},
		"on other CI, which nobody reran": {func(gh *fakeGH) { gh.Runs = nil }, "", "", "It needs someone to rerun it."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _, red := redTask(t)
			if c.ready != nil {
				f.fakes.change(func() { c.ready(&f.fakes.gh) })
			}
			a := takingTurns(t, explains(worker.RedCommit{Commit: red, Why: flaky, Done: c.done}))
			f.driveTurns(t, task, a)
			var reruns []int
			if c.ends != "" {
				reruns = []int{7}
				if said := f.ciComments(t); len(said) != 0 || lastStep(t, task) != "fixing-ci" {
					t.Errorf("crew said %q and is at %s, want it to wait for the rerun", said, lastStep(t, task))
				}
				f.finishes(c.ends)
				f.driveTurns(t, task, a)
			}
			if len(a.started) != 1 {
				t.Errorf("crew made %d calls, want one", len(a.started))
			}
			if got := f.fakes.gh.Reruns; !slices.Equal(got, reruns) {
				t.Errorf("crew reran the runs %v, want %v", got, reruns)
			}
			f.wantSettled(t, task, []string{"CIRed", "Explained", moveHandedOver},
				[]string{aCIComment(red, flaky, "Nothing in this PR caused it. "+c.says)}, 0)
		})
	}
}

// While GitHub is out of reach no call starts, since crew can't tell it which
// runs are red. Once a call has returned, its return is kept, and crew reruns and
// comments when GitHub is back, with no second call.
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
	f.driveTurns(t, task, a) // reruns
	down(true)
	f.finishes("success")
	waits(1)
	down(false)
	f.driveTurns(t, task, a)
	if len(a.started) != 1 || !slices.Equal(f.fakes.gh.Reruns, []int{7}) || len(f.ciComments(t)) != 1 {
		t.Errorf("crew made %d calls, reran %v and commented %q, want one of each", len(a.started), f.fakes.gh.Reruns, f.ciComments(t))
	}
	if at := lastStep(t, task); at != "with-user" {
		t.Errorf("the task is at %s, want it handed over", at)
	}
}

// A rerun GitHub refuses is asked for again by a later driver, in case GitHub was
// only failing.
func TestARerunGitHubRefusesIsAskedForAgain(t *testing.T) {
	listsRerunsWithin(t, 0)
	f, task, _, red := redTask(t)
	f.fakes.change(func() { f.fakes.gh.Refuse = 1 })
	a := takingTurns(t, explains(flakyOn(red)))
	f.driveTurns(t, task, a)
	if said := f.ciComments(t); len(said) != 0 || !strings.Contains(f.driveLog(t), "run 7 cannot be rerun; Must have admin rights to Repository.") {
		t.Errorf("crew said %q, want it to wait; drive.log holds\n%s\nwant what gh said", said, f.driveLog(t))
	}
	f.driveTurns(t, task, a)
	f.finishes("success")
	f.driveTurns(t, task, a)
	if !slices.Equal(f.fakes.gh.Reruns, []int{7}) {
		t.Errorf("GitHub reran %v, want run 7", f.fakes.gh.Reruns)
	}
	f.wantSettled(t, task, []string{"CIRed", "Explained", moveHandedOver},
		[]string{aCIComment(red, flaky, "Nothing in this PR caused it. A rerun of the failed jobs passed.")}, 0)
}

// While GitHub lists no rerun of a run, crew asks for one again only when it
// isn't known to have taken one, and has had rerunShows to list it. Past
// rerunTries, the PR is told it needs a person.
func TestWhenARerunIsAskedForAgain(t *testing.T) {
	for name, c := range map[string]struct {
		asks   int
		ago    time.Duration // how long ago each was
		taken  bool
		reruns []int
		says   string // empty while crew waits
	}{
		"GitHub may still list it":     {1, rerunShows - time.Minute, false, nil, ""},
		"GitHub would have by now":     {1, rerunShows, false, []int{7}, ""},
		"GitHub took it":               {1, 6 * rerunShows, true, nil, ""},
		"crew asked for the last time": {rerunTries, rerunShows, false, nil, "It needs someone to rerun it."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _, red := redTask(t)
			at := time.Now().Add(-c.ago)
			for range c.asks {
				add(t, task, Record{At: at, Payload: &RerunAsked{Run: 7}})
			}
			if c.taken {
				add(t, task, Record{At: at, Payload: &RerunAsked{Run: 7, Taken: true}})
			}
			f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))
			var says []string
			if c.says != "" {
				says = []string{aCIComment(red, flaky, "Nothing in this PR caused it. "+c.says)}
			}
			if got := f.ciComments(t); !slices.Equal(got, says) || !slices.Equal(f.fakes.gh.Reruns, c.reruns) {
				t.Errorf("crew said %q and reran %v, want %q and %v", got, f.fakes.gh.Reruns, says, c.reruns)
			}
		})
	}
}

// listsRerunsWithin has GitHub list a rerun it took within that long, in the test.
func listsRerunsWithin(t *testing.T, within time.Duration) {
	was := rerunShows
	t.Cleanup(func() { rerunShows = was })
	rerunShows = within
}

// GitHub may list a run as it was before the rerun it took, even once the rerun
// has failed. crew waits for the list to catch up, and doesn't rerun it again,
// whether or not it heard that GitHub took the first.
func TestARerunGitHubDoesntListYetIsWaitedFor(t *testing.T) {
	for name, lose := range map[string]func(t *testing.T, f testCrew, task Task){
		"GitHub's answer is on record": func(*testing.T, testCrew, Task) {},
		"its answer was lost":          func(_ *testing.T, f testCrew, _ Task) { f.fakes.change(func() { f.fakes.gh.Silent = true }) },
		"the answer's record was lost": func(t *testing.T, f testCrew, task Task) {
			f.whileRuns([]string{"gh", "run", "rerun"}, func() { failWrite(t, task.RecordsPath(), 1) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _, red := redTask(t)
			f.fakes.change(func() { f.fakes.gh.Behind = slices.Clone(f.fakes.gh.Runs) })
			lose(t, f, task)
			a := takingTurns(t, explains(flakyOn(red)))
			f.drive(task, a, stepPrompt) // fails when the record is lost
			f.finishes("failure")
			f.driveTurns(t, task, a)
			if said := f.ciComments(t); len(said) != 0 || !slices.Equal(f.fakes.gh.Reruns, []int{7}) {
				t.Errorf("crew said %q and reran %v, want it to wait for the one rerun", said, f.fakes.gh.Reruns)
			}
			f.fakes.change(func() { f.fakes.gh.Behind = nil })
			f.driveTurns(t, task, a)
			f.wantSettled(t, task, []string{"CIRed", "Explained", moveHandedOver},
				[]string{aCIComment(red, flaky, "Nothing in this PR caused it. The rerun failed again, so it's waiting on a person.")}, 0)
		})
	}
}

// CI runs on the branch's newer commits, so crew reruns nothing on one it has
// moved on from.
func TestNothingIsRerunOnAnOlderCommit(t *testing.T) {
	f, task, wt, red := redTask(t)
	wt.commit("More", "c.go", "package a\n")
	said, err := driver{Crew: f.Crew, task: task}.rerunRedCI(recordsAfter(t, task, 0), red)
	if said != newerCommits || err != nil || len(f.fakes.gh.Reruns) != 0 {
		t.Errorf("crew says %q, %v and reran %v, want %q and no rerun", said, err, f.fakes.gh.Reruns, newerCommits)
	}
}

// Someone may record another cause with crew ci-summary while crew is commenting.
// The last word on record is still the one crew's comment gives.
func TestTheCauseOnRecordIsTheOneCrewCommented(t *testing.T) {
	f, task, _, red := redTask(t)
	add(t, task, Record{Payload: &CICause{Head: red, BranchCaused: false}})
	f.fakes.change(func() { f.fakes.gh.Runs = nil })
	f.whileRuns([]string{"gh", "api"}, func() { add(t, task, Record{Payload: &CICause{Head: red, BranchCaused: true}}) })
	f.driveTurns(t, task, takingTurns(t, explains(flakyOn(red))))
	if words, want := ciWordsByHead(recordsAfter(t, task, 0))[red], (CIWords{false, true, false}); !slices.Equal(words, want) {
		t.Errorf("the causes on record are %v, want %v", words, want)
	}
}

// One call settles every round of red CI so far, each red commit by its own cause,
// and takes up nothing else that came before, between or beside them. One that
// asks a question first still takes them up once.
func TestRedCITakesUpEveryRoundOfItsKindOnce(t *testing.T) {
	f, task, wt, older := redTask(t)
	other := func() {
		if _, err := task.addRound("test", Round{PR: "12", ReviewRequests: []string{"crew review"},
			Conflict: BaseConflict{Base: "main", At: "abc1234"}, Comments: []UserComment{{Kind: leadNote, ID: "1", Text: "Shorter, please."}}}); err != nil {
			t.Fatal(err)
		}
	}
	other() // round 2
	newer := shortSHA(wt.commit("Sort by name", "c.go", "package a\n"))
	f.recordAllButTheBody(t, task, wt.git("rev-parse", "HEAD"))
	f.goesRed(t, task, 8)
	other() // round 4

	a := takingTurns(t, func() string { return asks }, explains(unsortedOn(older, newer), flakyOn(newer)))
	f.driveTurns(t, task, a)
	answerOpen(t, task, "The newer one is flaky.")
	f.driveTurns(t, task, a)
	f.finishes("success")
	f.driveTurns(t, task, a)
	f.driveTurns(t, task, a) // finds nothing more to take up

	if len(a.started) != 2 {
		t.Fatalf("crew made %d calls, want the one that asked and the one that settled it", len(a.started))
	}
	for _, head := range []string{older, newer} {
		if !strings.Contains(a.started[0].Prompt, "- "+head+": test.") {
			t.Errorf("the call wasn't told of the red CI on %s", head)
		}
	}
	f.wantSettled(t, task, []string{"CIRed", "Asked", moveAnswered, "Explained", moveHandedOver}, []string{
		aCIComment(older, "The list was unsorted.", "Fixed in "+newer+": it's sorted."),
		aCIComment(newer, flaky, "Nothing in this PR caused it. A rerun of the failed jobs passed."),
	}, 1)
	records := recordsAfter(t, task, 0)
	if _, upTo := takenUp(records, worker.FixingCI{}); upTo != 3 {
		t.Errorf("red CI is taken up to round %d, want 3", upTo)
	}
	for _, step := range []worker.Step{worker.MergingBase{}, worker.Answering{}, worker.Reviewing{}} {
		if _, upTo := takenUp(records, step); upTo != 0 {
			t.Errorf("what %s is for is taken up to round %d, want every round pending", step.Name(), upTo)
		}
	}
}

// A move takes up its own step's kind from the rounds up to the one it names. A
// task put with the user at a round has every kind taken up to there.
func TestTakenUp(t *testing.T) {
	into := func(step worker.Step, round int) Record {
		return Record{Payload: &Stepped{Step: step.Name(), Round: round}}
	}
	fixing, withUser := worker.FixingCI{}, worker.WithUser{}
	for name, c := range map[string]struct {
		records     []Record
		after, upTo int
	}{
		"no move":                           {nil, 0, 0},
		"one move":                          {[]Record{into(fixing, 2)}, 0, 2},
		"a second move":                     {[]Record{into(fixing, 2), into(withUser, 0), into(fixing, 5)}, 2, 5},
		"back from a question":              {[]Record{into(fixing, 2), into(worker.Blocked{}, 0), into(fixing, 0)}, 0, 2},
		"another kind's move":               {[]Record{into(fixing, 2), into(worker.Answering{}, 4)}, 0, 2},
		"put with the user at a round":      {[]Record{into(withUser, 3)}, 0, 3},
		"a move after it was put there":     {[]Record{into(withUser, 3), into(fixing, 4)}, 3, 4},
		"another kind's move, then its own": {[]Record{into(worker.Answering{}, 4), into(fixing, 3)}, 0, 3},
	} {
		t.Run(name, func(t *testing.T) {
			if after, upTo := takenUp(c.records, fixing); after != c.after || upTo != c.upTo {
				t.Errorf("takenUp gives %d, %d, want %d, %d", after, upTo, c.after, c.upTo)
			}
		})
	}
}

// Wherever a driver stops on its way through a round of red CI, the next one
// carries on: no finished call runs again, no run is rerun twice, the PR gets
// one comment, and the round's cause is recorded once.
func TestRedCICarriesOnAfterAStop(t *testing.T) {
	listsRerunsWithin(t, 0)
	dies := func(args ...string) func(*testing.T, testCrew, Task) {
		return func(_ *testing.T, f testCrew, _ Task) { f.whileRuns(args, runtime.Goexit) }
	}
	comment := "repos/{owner}/{repo}/issues/12/comments"
	fails := func(nth int) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, _ testCrew, task Task) { failWrite(t, task.RecordsPath(), nth) }
	}
	for name, c := range map[string]struct {
		rerun bool // the first driver has had the run rerun, and it has passed
		stop  func(*testing.T, testCrew, Task)
	}{
		"before the move to the step": {false, fails(1)},
		"before the call":             {false, dies("gh", "run", "list")},
		"before the rerun":            {false, dies("gh", "run", "rerun")},
		"before GitHub's answer is on record": {false, func(t *testing.T, f testCrew, task Task) {
			f.whileRuns([]string{"gh", "run", "rerun"}, func() { failWrite(t, task.RecordsPath(), 1) })
		}},
		"before the comment":                    {true, dies("gh", "api", comment)},
		"before the comment is posted":          {true, dies("gh", "api", "--silent", comment)},
		"before the round's cause is on record": {true, fails(1)},
		"before the move to the hand-over":      {true, fails(2)},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _, red := redTask(t)
			a := takingTurns(t, explains(flakyOn(red)))
			if c.rerun {
				f.driveTurns(t, task, a)
				f.finishes("success")
			}
			c.stop(t, f, task)
			err, stopped := errors.New("it died"), make(chan struct{})
			go func() {
				defer close(stopped)
				err = f.drive(task, a, stepPrompt)
			}()
			if <-stopped; err == nil {
				t.Fatal("the driver didn't stop")
			}
			f.fakes.change(func() { f.fakes.onRun = nil })
			f.driveTurns(t, task, a)
			f.finishes("success")
			f.driveTurns(t, task, a)

			causes := 0
			for _, r := range recordsAfter(t, task, 0) {
				if r.CICause() != nil {
					causes++
				}
			}
			if len(a.started) != 1 || !slices.Equal(f.fakes.gh.Reruns, []int{7}) || causes != 1 {
				t.Errorf("crew made %d calls, reran %v and recorded %d causes, want one of each", len(a.started), f.fakes.gh.Reruns, causes)
			}
			if said := f.ciComments(t); len(said) != 1 {
				t.Errorf("crew commented %q, want one comment", said)
			}
			if at := lastStep(t, task); at != "with-user" {
				t.Errorf("the task is at %s, want it handed over; drive.log holds\n%s", at, f.driveLog(t))
			}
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
	for _, told := range []string{"Red GitHub Actions runs: 7 (suites).", cutShortTold} {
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
	for _, said := range []string{rerunPassed, rerunFailed, rerunUnfinished, needsRerun, newerCommits} {
		if !strings.Contains(template, notTheBranch+said) {
			t.Errorf("the template doesn't have %q", notTheBranch+said)
		}
	}
	_, layout, _ := strings.Cut(string(file), "-->\n")
	got := ciComment(RedCI{Head: "<short sha>", Checks: []string{"<check>", "<check>"}},
		"<the cause, in a sentence or two: what the log showed>", "<from the list above>")
	if got != layout {
		t.Errorf("ciComment writes:\n%s\nthe template has:\n%s", got, layout)
	}
}
