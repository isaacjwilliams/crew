package main

import (
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// openingTask is a task about to have its PR opened: at medium risk, with
// evidence for each criterion on its branch's one commit, which origin hasn't,
// and no PR of its own. It has no automated review, so it goes to its hand-over
// once its PR is open.
func openingTask(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, sha := evidenceCrew(t)
	nothingLeftRunning(t)
	f.set(t, task, "risk", "medium", "pr_mode", "draft")
	f.enter(t, task, worker.OpeningPR{})
	f.recordAllButTheBody(t, task, sha)
	return f, task
}

// theOnePR checks that GitHub has one PR, a draft from the task's branch into
// base, and that it's the task's.
func (f testCrew) theOnePR(t *testing.T, task Task, base string) fakePR {
	t.Helper()
	if len(f.fakes.gh.PRs) != 1 {
		t.Fatalf("GitHub has the PRs %+v, want one; drive.log holds\n%s", f.fakes.gh.PRs, f.driveLog(t))
	}
	pr := f.fakes.gh.PRs[0]
	if !pr.Draft || pr.Base != base || pr.Branch != testBranch {
		t.Errorf("the PR is %+v, want a draft from %s into %s", pr, testBranch, base)
	}
	if task.PR() != pr.URL {
		t.Errorf("the task's PR is %q, want %s", task.PR(), pr.URL)
	}
	return pr
}

// bodyRecorded is the PR body the task has on record.
func bodyRecorded(t *testing.T, task Task) *PRBody {
	t.Helper()
	r, ok := prBodyRecord(recordsAfter(t, task, 0))
	if !ok {
		t.Fatal("the task has no PR body on record")
	}
	return r.PRBody()
}

// crew opens the PR as a draft into the task's base, with the title and text its
// call returned, records it and its body, and hands it over: with the tier the
// task has, whatever the text says of one, and with each criterion's evidence.
func TestDriverOpensThePRItsCallWrites(t *testing.T) {
	for name, risk := range map[string]string{
		"a text naming no tier":      "It could page twice.",
		"a text naming another tier": "High risk: read the diff; security review ran.",
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingTask(t)
			sha := gitRepo{t, task.Worktree()}.git("rev-parse", "HEAD")
			a := watched(t, agenttest.Returns(returning(worker.PRText{Title: "Page the list", Objective: "The list pages.", Risk: risk, Revert: "Revert the merge.", Notes: "It keeps the old order."})))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMoves(t, task, moveNoReview, moveHandedOver)

			pr := f.theOnePR(t, task, "main")
			if pr.Title != "Page the list" || pr.Head != sha {
				t.Errorf("the PR is %q at %s, want \"Page the list\" at the commit the branch here is at, %s", pr.Title, pr.Head, sha)
			}
			want := "The list pages.\n\n## Risk\n\nMedium risk: read the diff.\n\n" + risk +
				"\n\n## How to revert\n\nRevert the merge.\n\n## Notes for reviewers\n\nIt keeps the old order."
			if b := bodyRecorded(t, task); strings.TrimSpace(b.Text) != want {
				t.Errorf("the body on record is\n%s\nwant\n%s", b.Text, want)
			}
			for _, holds := range []string{want, "1. It pages. (on " + cut(sha, 12) + ")", "2. It sorts. (on " + cut(sha, 12) + ")", "3. User check: it looks right. (on " + cut(sha, 12) + ")"} {
				if !strings.Contains(pr.Body, holds) {
					t.Errorf("the PR's body is\n%s\nwant it to hold\n%s", pr.Body, holds)
				}
			}
		})
	}
}

// Where the project's PRs follow the repo's own conventions, the PR has the
// title and the whole body the call returned, with crew's attribution line and
// nothing else of crew's: from when it opens, and after its hand-over.
func TestDriverOpensThePRInTheReposOwnShape(t *testing.T) {
	f, task := openingTask(t)
	f.setting(t, "PR_CONVENTIONS=repo")
	const body = "Fixes #12\n\n## Evidence\n\nRan the suite.\n"
	var opened string
	f.whileRuns([]string{"gh", "pr", "view"}, func() { opened = f.fakes.gh.PRs[0].Body })
	a := watched(t, agenttest.Returns(returning(worker.PRText{Title: "list: page it (#12)", Body: body})))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, moveNoReview, moveHandedOver)
	pr := f.theOnePR(t, task, "main")
	if pr.Title != "list: page it (#12)" {
		t.Errorf("the PR's title is %q", pr.Title)
	}
	if want := attributed(body); opened != want || pr.Body != want {
		t.Errorf("the PR opened with\n%s\nand was handed over with\n%s\nwant both\n%s", opened, pr.Body, want)
	}
	if b := bodyRecorded(t, task); b.Text != body || b.TierLine != "" {
		t.Errorf("the body on record is %+v, want the call's own, with no tier line of crew's", b)
	}
}

// A task with automated review goes to its first review once its PR is open.
func TestAnOpenedPRGoesToItsFirstReview(t *testing.T) {
	f, task := openingTask(t)
	f.set(t, task, "auto_review", "")
	stopsAtReviewing(t)
	if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err == nil || err.Error() != cantRunReviewing {
		t.Errorf("the driver = %v, want %s", err, cantRunReviewing)
	}
	wantMoves(t, task, moveOpened)
	f.theOnePR(t, task, "main")
}

// A stacked task's PR goes into its parent's branch. Once the parent has merged
// and its branch is gone, the PR goes into the branch the parent went to.
func TestDriverOpensAStackedPROnItsBase(t *testing.T) {
	for name, c := range map[string]struct {
		move func(t *testing.T, f testCrew)
		base string
	}{
		"the parent's branch":                     {func(*testing.T, testCrew) {}, parentBranch},
		"main, once the parent is merged into it": {parentSquashMerged, "main"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingStacked(t)
			c.move(t, f)
			if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err == nil || err.Error() != cantRunReviewing {
				t.Errorf("the driver = %v, want %s", err, cantRunReviewing)
			}
			f.theOnePR(t, task, c.base)
		})
	}
}

// openingStacked is handedOverOnAParent's task as it was before its PR: it's
// about to have one opened, and its automated review is as far as a driver goes.
func openingStacked(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, _ := handedOverOnAParent(t)
	nothingLeftRunning(t)
	stopsAtReviewing(t)
	f.fakes.gh.PRs = nil
	f.set(t, task, "pr", "", "pr_base", "", "pr_state", "", "status", "working", "auto_review", "")
	return f, f.enter(t, task, worker.OpeningPR{})
}

// Where a stacked task's PR belongs once its parent is abandoned, or once a base
// that's no task's is gone from origin, only the lead can say. The PR opens on the
// base it sets, from the text the call returned before the question.
func TestDriverAsksWhereAPRBelongs(t *testing.T) {
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew, task Task)
		asks  string
	}{
		"its parent is abandoned": {func(t *testing.T, f testCrew, _ Task) { end(t, f.parent(), Abandoned) },
			parentTask + ", the task this branch is stacked on, was abandoned, so crew can't open the task's PR on it. "},
		"origin has no such base": {func(t *testing.T, f testCrew, task Task) { f.set(t, task, "base", "release") },
			"crew can't open the task's PR: origin has no branch release, its base. "},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingStacked(t)
			c.ready(t, f, task)
			// Once the PR is open, a call may move the branch to its new base.
			a := watched(t, agenttest.Returns(prText), agenttest.EndsWith(limitOver))
			for range 3 {
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
			}
			wantOpeningQuestion(t, task, c.asks+"What should its base be? Set it with `crew set "+testTask+" base <branch>` before you answer.")
			if len(f.fakes.gh.PRs) != 0 {
				t.Errorf("crew opened %+v before the answer", f.fakes.gh.PRs)
			}

			f.set(t, task, "base", "main")
			answerOpen(t, task, "main")
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			f.theOnePR(t, task, "main")
			if calls := endsOf(t, task, worker.OpeningPR{}); len(calls) != 1 {
				t.Errorf("opening the PR took %d calls, want one", len(calls))
			}
		})
	}
}

// wantOpeningQuestion checks that the task waits on one question, for the lead,
// that says text.
func wantOpeningQuestion(t *testing.T, task Task, text string) {
	t.Helper()
	if q := openQuestion(t, task); q == nil || q.Kind != QuestionOpening || q.For != "lead" || q.Text != text {
		t.Fatalf("the task's question is %+v, want the lead asked %q", q, text)
	}
	if at := lastStep(t, task); at != "blocked" {
		t.Errorf("the task is at %s, want it to wait on the question", at)
	}
}

// oneMayBeOpen is what crew asks when it doesn't know whether it opened a PR.
const oneMayBeOpen = "crew asked GitHub to open this task's PR, and doesn't know whether it did: one may be open. Look for one from the branch " + testBranch +
	". If it's there, record it with `crew set " + testTask + " pr <url>` before you answer. If you answer with none recorded, crew opens one."

// While git or GitHub can't do what opening the PR needs, the call's return
// waits: no driver counts it as a failure, makes another call or asks anything,
// and the PR opens from that return once they can.
func TestAPRThatCantOpenYetWaits(t *testing.T) {
	for name, c := range map[string]struct {
		ready func(t *testing.T, f testCrew) (putRight func())
		says  string // in drive.log
	}{
		"GitHub out of reach": {func(t *testing.T, f testCrew) func() {
			f.fakes.gh.Down = true
			return func() { f.fakes.gh.Down = false }
		}, "error connecting to api.github.com"},
		"GitHub refuses the PR": {func(t *testing.T, f testCrew) func() {
			f.fakes.gh.CreateFails = "GraphQL: was submitted too quickly (createPullRequest)"
			return func() { f.fakes.gh.CreateFails = "" }
		}, "was submitted too quickly"},
		"origin refuses the push": {func(t *testing.T, f testCrew) func() { return f.refusePushes(t) }, "pushes are paused"},
		"the evidence repo out of reach": {func(t *testing.T, f testCrew) func() {
			remote, clone := f.evidenceRepo(t)
			clone.commit(testTask+": shot.png", "shot.png", "PNG")
			cutOff(clone)
			return func() { clone.git("remote", "set-url", "origin", remote) }
		}, "gone"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingTask(t)
			putRight := c.ready(t, f)
			a := watched(t, agenttest.Returns(prText))
			for range 10 {
				if err := f.driveWith(task, a); err != nil {
					t.Fatalf("a driver whose PR waits = %v, want no failure", err)
				}
			}
			wantMoves(t, task)
			if q := openQuestion(t, task); q != nil || len(f.fakes.gh.PRs) != 0 || task.PR() != "" {
				t.Errorf("the task asks %+v, GitHub has %+v and the task's PR is %q, want none of them", q, f.fakes.gh.PRs, task.PR())
			}
			if log := f.driveLog(t); !strings.Contains(log, "opening-pr waits on origin or GitHub: ") || !strings.Contains(log, c.says) {
				t.Errorf("drive.log holds\n%s\nwant opening-pr's wait, with %q in it", log, c.says)
			}

			putRight()
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			wantMoves(t, task, moveNoReview, moveHandedOver)
			f.theOnePR(t, task, "main")
			if len(a.started) != 1 {
				t.Errorf("the drivers started %d calls, want the one whose return waited", len(a.started))
			}
		})
	}
}

// returnsTitled is a call that returns a PR's text with title.
func returnsTitled(title string) func() string {
	return func() string {
		return returning(worker.PRText{Title: title, Objective: "o", Risk: "r", Revert: "v"})
	}
}

// Commits that reach the branch from elsewhere before the PR opens make its text out
// of date: every check runs again, then a new call writes the text the PR opens with.
// A merge of the base changes nothing the text is about, so the PR opens with it.
func TestAPROpensWithTextAboutTheWorkItHolds(t *testing.T) {
	addsWork := func(t *testing.T, f testCrew) { f.pushFromElsewhere(t, testBranch, "b.go", "package a\n") }
	mergesBase := func(t *testing.T, f testCrew) {
		f.pushFromElsewhere(t, "main", "base.go", "package a\n")
		f.updateBranch(t)
	}
	for name, c := range map[string]struct {
		opening bool // pushed as crew opens the PR, not while it waits to
		pushes  func(*testing.T, testCrew)
		title   string
		moves   []string
	}{
		"work pushed while the PR waits":       {false, addsWork, "New", []string{moveWorkChanged, "AllHeld", moveNoReview, moveHandedOver}},
		"work pushed as crew opens the PR":     {true, addsWork, "New", []string{moveWorkChanged, "AllHeld", moveNoReview, moveHandedOver}},
		"its base merged while the PR waits":   {false, mergesBase, "Old", []string{moveNoReview, moveHandedOver}},
		"its base merged as crew opens the PR": {true, mergesBase, "Old", []string{moveNoReview, moveHandedOver}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingTask(t)
			wt := gitRepo{t, task.Worktree()}
			wt.git("push", "-q", "origin", testBranch)
			var pushed string
			push := func() {
				c.pushes(t, f)
				pushed = f.originsBranch(t)
			}
			a := takingTurns(t, returnsTitled("Old"), gathersHere(wt), returnsTitled("New"))
			drive := func() {
				t.Helper()
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
			}
			if c.opening {
				f.whileRuns([]string{"gh", "pr", "list"}, push)
				drive()
			} else {
				f.fakes.gh.Down = true
				drive()
				f.fakes.gh.Down = false
				push()
			}
			drive()

			wantMoves(t, task, c.moves...)
			if pr := f.theOnePR(t, task, "main"); pr.Title != c.title || pr.Head != pushed {
				t.Errorf("the PR is %q at %s, want %q at the commit pushed from elsewhere, %s", pr.Title, pr.Head, c.title, pushed)
			}
		})
	}
}

// Work that reaches the branch while crew reads which base the PR belongs on makes
// its text out of date too, wherever it was committed.
func TestAPRsTextIsCheckedOnceItsBaseIsKnown(t *testing.T) {
	const parentPR = "https://github.com/o/r/pull/8"
	for name, commits := range map[string]func(*testing.T, testCrew, Task){
		"pushed from elsewhere": func(t *testing.T, f testCrew, _ Task) {
			f.pushFromElsewhere(t, testBranch, "b.go", "package a\n")
		},
		"committed in the worktree": func(t *testing.T, _ testCrew, task Task) {
			gitRepo{t, task.Worktree()}.commit("Add b", "b.go", "package a\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingStacked(t)
			f.set(t, f.parent(), "pr", parentPR)
			f.fakes.gh.PRs = []fakePR{{URL: parentPR, State: "OPEN", Branch: parentBranch, Base: "main"}}
			f.whileRuns([]string{"gh", "pr", "view", parentPR}, func() { commits(t, f, task) })
			a := takingTurns(t, returnsTitled("Old"), gathersHere(gitRepo{t, task.Worktree()}), returnsTitled("New"))
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if err := f.driveWith(task, a); err == nil || err.Error() != cantRunReviewing {
				t.Errorf("the driver = %v, want %s", err, cantRunReviewing)
			}
			wantMoves(t, task, "dispatch", moveWorkChanged, "AllHeld", moveOpened)
			if prs := f.fakes.gh.PRs; len(prs) != 2 || prs[1].Title != "New" {
				t.Errorf("GitHub has %+v, want the task's one PR, with the title written after the commit", prs)
			}
		})
	}
}

// While the task whose branch is the PR's base hasn't pushed it, the PR waits: its
// first push settles that, so nobody is asked.
func TestAPRWaitsForItsBasesFirstPush(t *testing.T) {
	f, task := openingTask(t)
	reportTask(t, f.Crew, "p", "002-other", false, "project: p", "status: working", "base: main", "branch: "+otherBranch)
	f.set(t, task, "base", otherBranch, "base_sha", f.tipOf(t, "main"))
	a := watched(t, agenttest.Returns(prText))
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task)
	if log := f.driveLog(t); !strings.Contains(log, "origin has no branch "+otherBranch+", the task's base") {
		t.Errorf("drive.log holds\n%s\nwant what the PR waits for", log)
	}

	gitRepo{t, task.Worktree()}.git("push", "-q", "origin", "origin/main:refs/heads/"+otherBranch)
	if err := f.driveWith(task, a); err != nil {
		t.Fatal(err)
	}
	f.theOnePR(t, task, otherBranch)
}

// Evidence recorded while the PR waits can make its body more than GitHub takes. No
// later try would open that PR, so crew asks for shorter evidence.
func TestDriverAsksForEvidenceThatFitsThePR(t *testing.T) {
	f, task := openingTask(t)
	shows := func(shows string) {
		evidence := *recordedEvidence(recordsAfter(t, task, 0))[1].Evidence()
		evidence.Shows = shows
		add(t, task, Record{Payload: &evidence})
	}
	a := watched(t, agenttest.Returns(prText))
	drive := func() {
		t.Helper()
		if err := f.driveWith(task, a); err != nil {
			t.Fatal(err)
		}
	}
	f.fakes.gh.Down = true
	drive()
	f.fakes.gh.Down = false
	shows(strings.Repeat("ok\n", 30000))
	drive()
	q := openQuestion(t, task)
	if q == nil || q.For != "lead" || !strings.Contains(q.Text, "Record shorter evidence with `crew record-evidence "+testTask+"` before you answer.") {
		t.Fatalf("the task's question is %+v, want the lead asked for shorter evidence", q)
	}

	shows("ok")
	answerOpen(t, task, "It's shorter now.")
	drive()
	f.theOnePR(t, task, "main")
	if len(a.started) != 1 {
		t.Errorf("the drivers started %d calls, want one", len(a.started))
	}
}

// What a PR's evidence links to is on the evidence repo by the time the PR is
// open.
func TestAPROpensOnceItsEvidenceIsPublished(t *testing.T) {
	f, task := openingTask(t)
	remote, clone := f.evidenceRepo(t)
	shot := clone.commit(testTask+": shot.png", "shot.png", "PNG")
	var published string
	f.whileRuns([]string{"gh", "pr", "create"}, func() { published = gitOut(t, remote, "rev-parse", "main") })
	if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err != nil {
		t.Fatal(err)
	}
	if published != shot {
		t.Errorf("the evidence repo was at %s as the PR opened, want %s", published, shot)
	}
}

// When GitHub opens the PR and its answer is lost, or crew dies as it asks, the
// next driver finds the PR on GitHub and records it: it opens no other, and makes
// no new call.
func TestDriverFindsThePRItOpenedUnawares(t *testing.T) {
	for name, loses := range map[string]func(t *testing.T, f testCrew){
		"its answer was lost": func(t *testing.T, f testCrew) { f.fakes.gh.CreateFails = "lost" },
		"it never answered": func(t *testing.T, f testCrew) {
			f.createHangs(t)
			f.whileRuns([]string{"gh", "pr", "create"}, func() { f.fakes.gh.PRs = []fakePR{openedMeanwhile(t, f)} })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := openingTask(t)
			loses(t, f)
			a := watched(t, agenttest.Returns(prText))
			for range 2 {
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
			}
			wantMoves(t, task, moveNoReview, moveHandedOver)
			f.theOnePR(t, task, "main")
			if len(a.started) != 1 {
				t.Errorf("the drivers started %d calls, want one", len(a.started))
			}
		})
	}
}

// Once the task is over, crew asks GitHub for no PR, even when it was about to: the
// branch is on origin already, so no push is left to stop it.
func TestNoPROpensForATaskAbandonedMeanwhile(t *testing.T) {
	f, task := openingTask(t)
	gitRepo{t, task.Worktree()}.git("push", "-q", "origin", testBranch)
	f.whileRuns([]string{"gh", "pr", "list"}, func() { end(t, task, Abandoned) })
	if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, "Abandon")
	if n := len(f.fakes.gh.PRs); n != 0 {
		t.Errorf("GitHub has %d PRs, want none", n)
	}
}

// GitHub's refusal goes on record even when the task ended while crew asked, so no one
// has to look for a PR should the abandon be undone.
func TestGitHubsRefusalIsRecordedForATaskAbandonedMeanwhile(t *testing.T) {
	f, task := openingTask(t)
	f.fakes.gh.CreateFails = "GraphQL: was submitted too quickly (createPullRequest)"
	f.whileRuns([]string{"gh", "pr", "create"}, func() { end(t, task, Abandoned) })
	if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, "Abandon")
	if mayHaveOpened(recordsAfter(t, task, 0)) {
		t.Error("the records say a PR may be open, want GitHub's refusal on record")
	}
}

// createHangs has gh never answer when crew asks it to open a PR, until answers
// runs.
func (f testCrew) createHangs(t *testing.T) (answers func()) {
	t.Helper()
	shorten(t, &ghLimit, 200*time.Millisecond)
	f.fakes.hang("gh", "pr", "create")
	return func() { f.fakes.hung = nil }
}

// openedMeanwhile is the PR crew's request opens on GitHub.
func openedMeanwhile(t *testing.T, f testCrew) fakePR {
	return fakePR{URL: testPR, Branch: testBranch, State: "OPEN", Draft: true, Base: "main", Head: f.originsBranch(t)}
}

// A request that may have opened a PR, with none found since, is the lead's to
// settle: crew says one may be open and waits, with no second request. The task
// then goes on with the PR the lead records, or with one crew opens when the lead
// recorded none.
func TestDriverAsksWhetherAPRIsOpen(t *testing.T) {
	stops := map[string]func(t *testing.T, f testCrew, task Task, a *watchedAgent){
		"GitHub took too long": func(t *testing.T, f testCrew, task Task, a *watchedAgent) {
			answers := f.createHangs(t)
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			answers()
		},
		"crew died as it asked": func(t *testing.T, f testCrew, task Task, a *watchedAgent) {
			f.whileRuns([]string{"gh", "pr", "create"}, runtime.Goexit)
			f.driveUntilDead(task, a)
		},
	}
	answers := map[string]func(t *testing.T, f testCrew, task Task){
		"the lead finds one": func(t *testing.T, f testCrew, task Task) {
			f.fakes.gh.PRs = []fakePR{openedMeanwhile(t, f)}
			f.set(t, task, "pr", testPR)
		},
		"the lead finds none": func(*testing.T, testCrew, Task) {},
	}
	for stop, stops := range stops {
		for answer, settle := range answers {
			t.Run(stop+", and "+answer, func(t *testing.T) {
				f, task := openingTask(t)
				a := watched(t, agenttest.Returns(prText))
				stops(t, f, task, a)
				for range 2 {
					if err := f.driveWith(task, a); err != nil {
						t.Fatal(err)
					}
				}
				wantOpeningQuestion(t, task, oneMayBeOpen)
				if len(f.fakes.gh.PRs) != 0 {
					t.Errorf("crew asked again, and opened %+v", f.fakes.gh.PRs)
				}

				settle(t, f, task)
				answerOpen(t, task, "Go on.")
				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				wantMoves(t, task, "Asked", moveAnswered, moveNoReview, moveHandedOver)
				f.theOnePR(t, task, "main")
				if len(a.started) != 1 {
					t.Errorf("the drivers started %d calls, want one", len(a.started))
				}
			})
		}
	}
}

// Each return crew can't open a PR with is refused, with every reason, and the
// next call told it. What the project's conventions don't use has to be left out,
// so no text is lost.
func TestCheckPRText(t *testing.T) {
	crews := worker.PRText{Title: "Page the list", Objective: "o", Risk: "r", Revert: "v"}
	repos := worker.PRText{Title: "Page the list", Body: "Pages.\n\n## Evidence\n\nRan it.\n"}
	noPlace := func(field string) string {
		return "the PR's text gives " + field + ", which this project's PRs have no place for: leave it out"
	}
	for name, c := range map[string]struct {
		repo bool // whose shape the text has, and the project's PRs
		edit func(r *worker.PRText)
		whys []string
	}{
		"crew's parts":                   {false, func(*worker.PRText) {}, nil},
		"the repo's body":                {true, func(*worker.PRText) {}, nil},
		"no title":                       {false, func(r *worker.PRText) { r.Title = " " }, []string{"the PR has no title (title)"}},
		"a title of two lines":           {true, func(r *worker.PRText) { r.Title = "Page\nthe list" }, []string{"the PR's title (title) is more than one line"}},
		"the longest title":              {true, func(r *worker.PRText) { r.Title = strings.Repeat("é", 256) }, nil},
		"a title too long":               {true, func(r *worker.PRText) { r.Title = strings.Repeat("é", 257) }, []string{"the PR's title (title) is longer than the 256 characters GitHub takes"}},
		"crew's parts, all empty":        {false, func(r *worker.PRText) { *r = worker.PRText{Title: "t"} }, []string{"the PR's text leaves out objective", "the PR's text leaves out risk", "the PR's text leaves out revert"}},
		"a whole body among crew's":      {false, func(r *worker.PRText) { r.Body = "b" }, []string{noPlace("body")}},
		"an Evidence section in a part":  {false, func(r *worker.PRText) { r.Revert = "v\n\n## Evidence\n\nRan it." }, []string{"the PR's text has an ## Evidence section of its own: leave it out, since crew hand-over adds the Evidence list from the recorded evidence"}},
		"no body in the repo's shape":    {true, func(r *worker.PRText) { r.Body = "" }, []string{"the PR's text leaves out body"}},
		"a Risk heading of its own":      {false, func(r *worker.PRText) { r.Objective = "o\n\n## Risk\n\nMedium risk: read the diff." }, []string{"the PR's objective has a Risk heading: crew writes the Risk section below it"}},
		"a code block left open":         {false, func(r *worker.PRText) { r.Risk, r.Notes = "r\n\n```\nls", "```\nls\n```" }, []string{"the PR's text never closes a code block in risk: what crew writes below it would show as code"}},
		"crew's parts in the repo's one": {true, func(r *worker.PRText) { r.Risk, r.Notes = "r", "n" }, []string{noPlace("risk"), noPlace("notes")}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newTestCrew(t, "git")
			text := crews
			if c.repo {
				f.setting(t, "PR_CONVENTIONS=repo")
				text = repos
			}
			c.edit(&text)
			got := ""
			if err := checkPRText(driver{Crew: f.Crew, task: f.task(t)}, nil, text); err != nil {
				got = err.Error()
			}
			if want := strings.Join(c.whys, "\n"); got != want {
				t.Errorf("crew refuses the return with\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// The body GitHub has to take is the whole one: the text a call returned, with
// crew's own lines and the evidence.
func TestCheckPRTextCountsTheWholeBody(t *testing.T) {
	f, task := openingTask(t)
	d, records := driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	text := worker.PRText{Title: "t", Objective: "o", Risk: "é", Revert: "v"}
	room := 65536 - utf8.RuneCountInString(prBodyOf(text, RiskMedium).whole(unreadWork{}, p, task, records))
	text.Risk += strings.Repeat("é", room)
	if err := checkPRText(d, records, text); err != nil {
		t.Errorf("crew refuses the longest body GitHub takes: %v", err)
	}
	text.Risk += "é"
	want := "with what crew adds to it, the PR's text makes a body 65537 characters long, and GitHub takes 65536: shorten it, or ask a question when the recorded evidence leaves it too little room"
	if err := checkPRText(d, records, text); err == nil || err.Error() != want {
		t.Errorf("checkPRText of one character more = %v, want %q", err, want)
	}
}

// crew sets a text's parts under the headings the project's PR template has.
func TestPRBodyHasTheTemplatesHeadings(t *testing.T) {
	headings := func(text string) (found []string) {
		for _, l := range uncommented(strings.Split(text, "\n")) {
			if strings.HasPrefix(l, "## ") {
				found = append(found, l)
			}
		}
		return found
	}
	template, err := os.ReadFile("../../templates/pr-body.md")
	if err != nil {
		t.Fatal(err)
	}
	body := prBodyOf(worker.PRText{Objective: "o", Risk: "r", Revert: "v", Notes: "n"}, RiskLow)
	if got, want := headings(body.Text), headings(string(template)); !slices.Equal(got, want) {
		t.Errorf("crew's PR body has the headings %q, want the template's, %q", got, want)
	}
}

// When a hand-over finds no body on record for an open PR, its text is recorded
// for the next one, which writes it. No PR opens, and no new review starts.
func TestAnOpenPRsMissingTextIsRecorded(t *testing.T) {
	f, task, sha := prTask(t)
	nothingLeftRunning(t)
	f.set(t, task, "auto_review", "")
	f.enter(t, task, worker.HandingOver{})
	f.recordAllButTheBody(t, task, sha)
	fork := gitRepo{t, task.Worktree()}.git("rev-parse", "main")
	add(t, task, Record{Payload: &AutomatedReview{Number: 1, From: fork, Fork: fork, Head: sha, Reviewers: []string{reviewerClaude}}})
	if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, "RefusedNoText", "TextRecorded", moveHandedOver)
	if b := bodyRecorded(t, task); !strings.HasPrefix(b.Text, "o\n") {
		t.Errorf("the body on record is\n%s\nwant the call's", b.Text)
	}
	if n := len(f.fakes.gh.PRs); n != 1 || !strings.Contains(f.fakes.gh.PRs[0].Body, "Medium risk: read the diff.\n\nr") {
		t.Errorf("GitHub has %d PRs, %+v, want the one, with the call's text", n, f.fakes.gh.PRs)
	}
}

// A closed PR from the task's branch, or a fork's from a branch of that name, isn't
// the task's: crew opens its own.
func TestDriverOpensAPRBesideAnOldOne(t *testing.T) {
	f, task := openingTask(t)
	closed, forks := prOpen(), prOpen()
	closed.State, closed.URL = "CLOSED", "https://github.com/o/r/pull/7"
	forks.Fork, forks.URL = true, "https://github.com/o/r/pull/8"
	f.fakes.gh.PRs = []fakePR{closed, forks}
	if err := f.driveWith(task, watched(t, agenttest.Returns(prText))); err != nil {
		t.Fatal(err)
	}
	wantMoves(t, task, moveNoReview, moveHandedOver)
	if n := len(f.fakes.gh.PRs); n != 3 || task.PR() != f.fakes.gh.PRs[2].URL {
		t.Errorf("GitHub has %d PRs and the task's is %q, want a third, the task's", n, task.PR())
	}
}

// Only GitHub's own refusal says that nothing came of a request. The errors are
// what gh printed.
func TestGithubRefused(t *testing.T) {
	for says, refused := range map[string]bool{
		"pull request create failed: GraphQL: No commits between main and agent/task (createPullRequest)":                                        true,
		"GraphQL: was submitted too quickly (createPullRequest)":                                                                                 true,
		"HTTP 401: Bad credentials (https://api.github.com/graphql)":                                                                             true,
		"HTTP 403: You have exceeded a secondary rate limit (https://api.github.com/graphql)":                                                    true,
		"HTTP 502: 502 Bad Gateway (https://api.github.com/graphql)":                                                                             false,
		"HTTP 504: 504 Gateway Timeout (https://api.github.com/graphql)":                                                                         false,
		"pull request create failed: GraphQL: Something went wrong while executing your query. Please include `C0:1` when reporting this issue.": false,
		"error connecting to api.github.com":                                                                                                     false,
		"Post \"https://api.github.com/graphql\": unexpected EOF":                                                                                false,
		"it ran past its 2m limit": false,
	} {
		if got := githubRefused(errors.New(says)); got != refused {
			t.Errorf("GitHub refused, by %q: %v, want %v", says, got, refused)
		}
	}
}

// A call that commits while it writes the PR's text is refused, since the text is
// about the branch as it was. The next one's text opens the PR.
func TestATextWrittenOverACommitIsRefused(t *testing.T) {
	f, task := openingTask(t)
	stopsAtReviewing(t)
	f.set(t, task, "auto_review", "")
	a := watched(t, agenttest.Returns(prText), agenttest.Returns(prText))
	a.starting = func(agent.Spec) error {
		if len(a.started) == 0 {
			gitRepo{t, task.Worktree()}.commit("a fix", "b.go", "package a\n")
		}
		return nil
	}
	f.driveTurns(t, task, a)
	ends := endsOf(t, task, worker.OpeningPR{})
	if len(ends) != 2 || ends[0].Outcome != callRefused || !strings.Contains(ends[0].Why, "this step changes no code") || ends[1].Outcome != callReturned {
		t.Errorf("the calls ended %+v, want the first refused for its commit and the second taken", ends)
	}
	f.theOnePR(t, task, "main")
}
