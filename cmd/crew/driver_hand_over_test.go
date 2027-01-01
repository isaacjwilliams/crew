package main

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// handedOver has the task enter HandingOver and drives it once. It gives back
// the move the hand-over made, and fails the test if it started a call. The
// driver can run no step's call, so it stops at the one the hand-over led to.
func (f testCrew) handedOver(t *testing.T, task Task) *Stepped {
	t.Helper()
	swapReading(t, func(worker.Step) reading { return nil })

	f.enter(t, task, worker.HandingOver{})
	before := len(recordsAfter(t, task, 0))
	a := watched(t)
	if err := f.driveWith(task, a); err != nil && !strings.HasSuffix(err.Error(), "'s step "+lastStep(t, task)+" yet") {
		t.Fatal(err)
	}
	if len(a.started) != 0 {
		t.Errorf("the driver started %d call(s), want none", len(a.started))
	}
	for _, r := range recordsAfter(t, task, before) {
		if s := r.Stepped(); s != nil {
			return s
		}
	}
	t.Fatalf("the hand-over made no move; drive.log holds\n%s", f.driveLog(t))
	return nil
}

// bodyOnRecord is the PR's body that recordAll records.
const bodyOnRecord = "Adds paging.\n"

// recordAll records what a hand-over of prTask's task needs: the user check, a
// body for its PR and evidence on sha.
func (f testCrew) recordAll(t *testing.T, task Task, sha string) {
	t.Helper()
	recordPRBody(t, task, bodyOnRecord)
	f.recordAllButTheBody(t, task, sha)
}

// recordAllButTheBody records the user check and evidence on sha.
func (f testCrew) recordAllButTheBody(t *testing.T, task Task, sha string) {
	t.Helper()
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	recordAllEvidence(t, task, sha, "go test ./...: ok")
	f.unlock()
}

// Each thing the hand-over's checks refuse leads to the step that settles it.
func TestEachHandOverRefusalLeadsToTheStepThatSettlesIt(t *testing.T) {
	for name, c := range map[string]struct {
		breaks func(t *testing.T, f testCrew, task Task, sha string)
		move   string
		to     worker.Step
		why    string // all the step is told, SHA being the commit the evidence ran on
	}{
		"no criteria to show evidence for": {func(t *testing.T, f testCrew, task Task, _ string) {
			brief := strings.ReplaceAll(contents(t, task.Doc), "\n- ", "\n")
			if err := os.WriteFile(task.Path, []byte(brief), 0o644); err != nil {
				t.Fatal(err)
			}
		}, moveRefusedCriteria, worker.GatheringEvidence{}, "## Acceptance criteria has no '- ' items to show evidence for"},
		"no evidence": {func(*testing.T, testCrew, Task, string) {}, "RefusedEvidence", worker.GatheringEvidence{}, "no evidence recorded for acceptance criteria 1, 2, 3 of 3"},
		"evidence not run, with no user check": {func(t *testing.T, f testCrew, task Task, sha string) {
			recordAllEvidence(t, task, sha, "ok")
		}, "RefusedEvidence", worker.GatheringEvidence{}, "evidence for acceptance criteria 3 is recorded as not run"},
		"evidence on other work": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			wt := gitRepo{t, f.worktree()}
			wt.commit("more", "b.go", "package a\n")
			wt.git("push", "-q", "origin", "HEAD:"+testBranch)
		}, "RefusedEvidence", worker.GatheringEvidence{}, "evidence for acceptance criteria 1 (on SHA), 2 (on SHA), 3 (on SHA) ran on other work than the branch has now, here and on origin"},
		"evidence the user asked to have gathered again": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			records := recordsAfter(t, task, 0)
			add(t, task, Record{Payload: &EvidenceOverruled{Evidence: recordedEvidence(records)[2].ID}})
		}, "RefusedEvidence", worker.GatheringEvidence{}, "the user asked for the checks of acceptance criteria 2 to run again"},
		"no security review at high risk": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			f.set(t, task, "risk", "high")
		}, "RefusedSecurity", worker.SecurityReviewing{}, "no security review recorded, and the task is high risk"},
		"no security review on a sensitive path": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			f.setting(t, "SENSITIVE_PATHS=a.go")
		}, "RefusedSecurity", worker.SecurityReviewing{}, "no security review recorded, and the task is high risk"},
		"a security finding still open, whatever the risk": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			add(t, task, Record{Payload: &SecurityFindings{Findings: []string{"A token in a log line."}}})
		}, "RefusedSecurity", worker.SecurityReviewing{}, "nothing on record says what was done about what its security review found"},
		"no automated review": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			f.set(t, task, "auto_review", "1")
		}, "RefusedNoReview", worker.Reviewing{Review: 1}, "automated review hasn't run for this task"},
		"no PR": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			f.set(t, task, "pr", "", "pr_mode", "ready")
		}, "RefusedNoPR", worker.OpeningPR{}, "task has no PR"},
		"no PR body": {func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAllButTheBody(t, task, sha)
		}, "RefusedNoText", worker.OpeningPR{TextOnly: true}, "no PR body recorded"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := prTask(t)
			c.breaks(t, f, task, sha)
			f.unlock()
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}
			if err := f.lock(); err != nil {
				t.Fatal(err)
			}
			defer f.unlock()

			_, _, err = driver{Crew: f.Crew, task: task}.readyToHandOver(p)
			refused, ok := errors.AsType[handOverRefusal](err)
			if !ok {
				t.Fatalf("the checks gave %v, want a refusal", err)
			}
			if want := strings.ReplaceAll(c.why, "SHA", sha[:12]); refused.why != want {
				t.Errorf("the step is told %q, want %q", refused.why, want)
			}
			if want := (stepMove{c.move, c.to}); refused.next != want {
				t.Errorf("the refusal leads to %+v, want %+v", refused.next, want)
			}
		})
	}
}

// crew hand-over tells whoever ran it what crew drive will do about a refusal.
// The driver acts on open security findings without running the review again, and
// runs a failed check before anything is fixed.
func TestAHandOverRefusalSaysWhatCrewDriveWillDo(t *testing.T) {
	for name, c := range map[string]struct {
		record Payload
		says   string
	}{
		"a security finding still open": {&SecurityFindings{Findings: []string{"A token in a log line."}},
			"has the findings on record acted on"},
		"a failed check": {&CriterionEvidence{Criterion: 2, Ran: true, Failed: true, Shows: "1 test failed"},
			"has each check run again, and what still fails fixed"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := prTask(t)
			f.recordAll(t, task, sha)
			if e, ok := c.record.(*CriterionEvidence); ok {
				e.Commit = sha
			}
			add(t, task, Record{Payload: c.record})
			p, err := f.loadProject("p")
			if err != nil {
				t.Fatal(err)
			}

			_, _, err = driver{Crew: f.Crew, task: task}.readyToHandOver(p)
			want := ": run crew drive " + testTask + ", which " + c.says + ", then hands over"
			if err == nil || !strings.HasSuffix(err.Error(), want) {
				t.Errorf("the hand-over says %v, want it to end %q", err, want)
			}
		})
	}
}

// A refused hand-over moves the task to the step its refusal leads to, told why,
// and leaves the PR as it was, though a body is recorded for it.
func TestARefusedHandOverMovesTheTaskAndLeavesItsPR(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.set(t, task, "risk", "high")
	before := f.fakes.gh.PRs[0].Body

	moved := f.handedOver(t, task)
	why := "no security review recorded, and the task is high risk"
	if moved.Move != "RefusedSecurity" || moved.Step != "security-reviewing" || moved.Why != why {
		t.Errorf("the hand-over made the move %s to %s: %s; want RefusedSecurity to security-reviewing: %s", moved.Move, moved.Step, moved.Why, why)
	}
	if now := f.fakes.gh.PRs[0].Body; now != before {
		t.Errorf("the refused hand-over wrote the PR body\n%s", now)
	}
}

// A conflict settled since the evidence was gathered refuses none of it, while it's
// still for the work the branch has.
func TestAHandOverTakesEvidenceFromBeforeASettledConflict(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.moves(t, task, moveConflicted, worker.Resolving{Then: worker.HandingOver{}})
	f.moves(t, task, moveResolved, worker.HandingOver{})
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s: %s; want %s", moved.Move, moved.Why, moveHandedOver)
	}
}

// A task whose pr_mode is none has no PR to write a body to or mark ready, and
// needs no body recorded.
func TestATaskWithNoPRIsHandedOverWithoutABody(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAllButTheBody(t, task, sha)
	f.set(t, task, "pr", "", "pr_mode", "none")
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver || moved.Step != "with-user" {
		t.Errorf("the hand-over made the move %s to %s: %s; want %s to with-user", moved.Move, moved.Step, moved.Why, moveHandedOver)
	}
	for _, ran := range f.fakes.ran {
		if strings.HasPrefix(ran, "gh pr ") {
			t.Errorf("crew ran %q, want no gh pr command", ran)
		}
	}
}

// A hand-over that passes puts the branch and the evidence clone on origin,
// writes the PR's whole body, the one crew hand-over writes from the same
// records, and gives the task to the user. A review that read an earlier commit
// is enough.
func TestAHandOverThatPassesWritesCrewHandOversBody(t *testing.T) {
	for conventions, lists := range map[string]int{"crew": 1, "repo": 0} {
		t.Run(conventions, func(t *testing.T) {
			f, task, _ := prTask(t)
			f.setting(t, "PR_CONVENTIONS="+conventions)
			f.set(t, task, "auto_review", "1")
			recordReviews(t, task, testReview{"2026-12-08 10:00", nil, nil})
			wt := gitRepo{t, f.worktree()}
			sha := wt.commit("reworked", "a.go", "package a // reworked\n")
			f.recordAll(t, task, sha)
			remote, clone := f.evidenceRepo(t)
			published := clone.commit(testTask+": shot.png", "shot.png", "PNG")

			if moved := f.handedOver(t, task); moved.Move != moveHandedOver || moved.Step != "with-user" {
				t.Errorf("the hand-over made the move %s to %s: %s; want %s to with-user", moved.Move, moved.Step, moved.Why, moveHandedOver)
			}
			if on := (gitRepo{t, f.origin}).git("rev-parse", testBranch); on != sha {
				t.Errorf("origin's branch is at %s, want %s", on, sha)
			}
			if on := (gitRepo{t, remote}).git("rev-parse", "main"); on != published {
				t.Errorf("origin's evidence repo is at %s, want %s", on, published)
			}
			pr := f.fakes.gh.PRs[0]
			if pr.Base != "main" {
				t.Errorf("the PR targets %s, want main", pr.Base)
			}
			f.fakes.gh.PRs[0].Body = ""
			f.set(t, task, "auto_review", "no") // a first crew hand-over still refuses the review's commit
			// crew hand-over refuses a task that's still pr-open.
			f.enter(t, task, worker.HandingOver{})
			if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
				t.Fatal(err)
			}
			if want := f.fakes.gh.PRs[0].Body; pr.Body != want {
				t.Errorf("the driver wrote the body\n%s\nwant crew hand-over's\n%s", pr.Body, want)
			}
			if n := strings.Count(pr.Body, evidenceHeading); n != lists {
				t.Errorf("the body has %d Evidence lists, want %d:\n%s", n, lists, pr.Body)
			}
		})
	}
}

// A hand-over that git or GitHub keeps from going through waits, even after more tries
// than a refused one gets: it makes no move, so it never counts as a refusal. It goes
// through once they answer.
func TestHandOverWaitsAsLongAsGitOrGitHubFails(t *testing.T) {
	const parentPR = "https://github.com/o/r/pull/11"
	noEdits := func(t *testing.T, f testCrew) func() {
		f.fakes.gh.NoEdits = true
		return func() { f.fakes.gh.NoEdits = false }
	}
	for name, c := range map[string]struct {
		hinder func(t *testing.T, f testCrew) (clear func())
		says   string // in drive.log, what git or gh said
	}{
		"the body write": {noEdits, "Resource not accessible"},
		"the retarget": {func(t *testing.T, f testCrew) func() {
			f.fakes.gh.PRs[0].Base = "agent/old"
			return noEdits(t, f)
		}, "Resource not accessible"},
		"the read of its PR": {func(t *testing.T, f testCrew) func() {
			f.fakes.gh.Down = true
			return func() { f.fakes.gh.Down = false }
		}, "couldn't read the PR"},
		"the read of its parent's PR": {func(t *testing.T, f testCrew) func() {
			f.set(t, f.parent(), "pr", parentPR) // GitHub has no such PR yet
			return func() {
				f.fakes.gh.PRs = append(f.fakes.gh.PRs, fakePR{URL: parentPR, Branch: parentBranch, State: "OPEN", Base: "main"})
			}
		}, "couldn't read " + parentTask + "'s PR"},
		"the fetch": {func(t *testing.T, f testCrew) func() {
			wt := gitRepo{t, f.worktree()}
			cutOff(wt)
			return func() { f.reconnect(wt) }
		}, "gone"},
		"the push of the branch": {func(t *testing.T, f testCrew) func() {
			gitRepo{t, f.worktree()}.git("commit", "-q", "--allow-empty", "-m", "not pushed")
			return f.refusePushes(t)
		}, "pushes are paused"},
		"the push of the evidence": {func(t *testing.T, f testCrew) func() {
			remote, clone := f.evidenceRepo(t)
			clone.commit(testTask+": shot.png", "shot.png", "PNG")
			cutOff(clone)
			return func() { clone.git("remote", "set-url", "origin", remote) }
		}, "gone"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, body := handedOverOnAParent(t)
			f.fakes.gh.PRs[0].Body = "as it was"
			clear := c.hinder(t, f)
			f.enter(t, task, worker.HandingOver{})
			before, a := len(recordsAfter(t, task, 0)), watched(t)

			for range maxTries + 1 {
				if err := f.driveWith(task, a); err != nil {
					t.Fatalf("a hand-over that has to wait = %v, want no failure", err)
				}
			}
			if added := recordsAfter(t, task, before); len(added) != 0 {
				t.Errorf("the waiting hand-over recorded %+v, want nothing", added)
			}
			if pr := f.fakes.gh.PRs[0]; pr.Body != "as it was" {
				t.Errorf("the waiting hand-over wrote the PR body\n%s", pr.Body)
			}
			if log := f.driveLog(t); !strings.Contains(log, "handing-over waits on ") || !strings.Contains(log, c.says) {
				t.Errorf("drive.log holds\n%s\nwant the hand-over's wait, with %q in it", log, c.says)
			}

			clear()
			if err := f.driveWith(task, a); err != nil {
				t.Fatal(err)
			}
			if at := lastStep(t, task); at != "with-user" {
				t.Errorf("once they answer, the task is at %s, want with-user; drive.log holds\n%s", at, f.driveLog(t))
			}
			if pr := f.fakes.gh.PRs[0]; pr.Body != body || pr.Base != parentBranch {
				t.Errorf("the PR targets %s, with the body\n%s\nwant %s, with\n%s", pr.Base, pr.Body, parentBranch, body)
			}
			if len(a.started) != 0 {
				t.Errorf("the driver started %d call(s), want none", len(a.started))
			}
		})
	}
}

// A driver stopped once GitHub has the body, before its move is committed,
// leaves the next one the move to make, and the body as one hand-over writes it.
func TestAHandOverStoppedBeforeItsMoveIsMadeOnce(t *testing.T) {
	for _, conventions := range []string{"crew", "repo"} {
		t.Run(conventions, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.setting(t, "PR_CONVENTIONS="+conventions)
			f.set(t, task, "status", "working")
			if err := cmdHandOver(f.Crew, []string{testTask}); err != nil {
				t.Fatal(err)
			}
			f.unlock()
			body := f.fakes.gh.PRs[0].Body
			f.fakes.gh.PRs[0].Body = "as it was"
			f.enter(t, task, worker.HandingOver{})
			entered := len(recordsAfter(t, task, 0))

			f.whileRuns([]string{"gh", "pr", "edit"}, func() { failWrite(t, task.RecordsPath(), 1) })
			if err := f.driveWith(task, watched(t)); err == nil || !strings.Contains(err.Error(), "couldn't record its move from handing-over") {
				t.Fatalf("the driver says %v, want that it couldn't record its move", err)
			}
			if got := f.fakes.gh.PRs[0].Body; got != body {
				t.Fatalf("the driver was stopped with the PR's body\n%s\nwant it written\n%s", got, body)
			}

			if err := f.driveWith(task, watched(t)); err != nil {
				t.Fatal(err)
			}
			moves := recordsAfter(t, task, entered)
			if len(moves) != 1 || moves[0].Stepped() == nil || moves[0].Stepped().Move != moveHandedOver {
				t.Errorf("the two runs recorded %+v, want the one move %s", moves, moveHandedOver)
			}
			if got := f.fakes.gh.PRs[0].Body; got != body {
				t.Errorf("the PR's body is\n%s\nwant\n%s", got, body)
			}
		})
	}
}

// The body follows the records: evidence recorded while GitHub takes the body
// is in the one the task is handed over with.
func TestAHandOverWritesTheBodyAgainWhenTheRecordsChange(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.whileRuns([]string{"gh", "pr", "edit"}, func() { recordAllEvidence(t, task, sha, "go test -race ./...: ok") })
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s, want %s", moved.Move, moveHandedOver)
	}
	if body := f.fakes.gh.PRs[0].Body; !strings.Contains(body, "go test -race") {
		t.Errorf("the PR's body lacks the newest evidence:\n%s", body)
	}
}

// The lead can change the task's base while GitHub takes the body. The base check
// then runs again, so the user never gets a PR on the old base.
func TestAHandOverChecksTheBaseAgainWhenItChanges(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	gitRepo{t, f.repo}.git("push", "-q", "origin", "main:refs/heads/release")
	f.whileRuns([]string{"gh", "pr", "edit", testPR, "--body-file"}, func() {
		other := f.another()
		defer other.unlock()
		if err := cmdSet(other, []string{testTask, "base", "release"}); err != nil {
			t.Error(err)
		}
	})
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s: %s; want %s", moved.Move, moved.Why, moveHandedOver)
	}
	if on := f.fakes.gh.PRs[0].Base; on != "release" {
		t.Errorf("the task was handed over with its PR on %s, want release", on)
	}
}

// draftToHandOver is prTask's, with all its hand-over needs, a draft PR and pr_mode
// ready.
func draftToHandOver(t *testing.T) (testCrew, Task) {
	t.Helper()
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.set(t, task, "pr_mode", "ready")
	f.fakes.gh.PRs[0].Draft = true
	return f, task
}

// The first hand-over that passes marks the PR ready, when pr_mode says so and
// automated review didn't end with a fix that needed another review.
func TestWhichHandOverMarksThePRReady(t *testing.T) {
	fixing := testReview{at: "2026-12-20 10:00", findings: []testFinding{{Finding: Finding{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "It crashes"}, outcome: "fixed in abc1234"}}}
	fixedInTests := testReview{at: "2026-12-20 10:00", findings: []testFinding{handled(Finding{Reviewer: reviewerCodex, Severity: SeverityMustFix, Title: "It crashes"}, OutcomeFixed, inTests("abc1234"))}}
	fixedInTestsIncomplete := fixedInTests
	fixedInTestsIncomplete.failed = []string{reviewerClaude}
	clean := testReview{at: "2026-12-20 11:00"}
	incomplete := testReview{at: "2026-12-20 11:00", failed: []string{reviewerClaude}}
	reviewed := func(reviews ...testReview) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, _ testCrew, task Task) { recordReviews(t, task, reviews...) }
	}
	for name, c := range map[string]struct {
		setUp     func(t *testing.T, f testCrew, task Task)
		wantDraft bool // after the hand-over
	}{
		"the first":                     {func(*testing.T, testCrew, Task) {}, false},
		"the first, with pr_mode draft": {func(t *testing.T, f testCrew, task Task) { f.set(t, task, "pr_mode", "draft") }, true},
		"after a driver's":              {func(t *testing.T, f testCrew, task Task) { f.moves(t, task, moveHandedOver, worker.WithUser{}) }, true},
		"after crew hand-over's": {func(t *testing.T, _ testCrew, task Task) {
			if err := task.SetStatus(PROpen, "crew hand-over"); err != nil {
				t.Fatal(err)
			}
		}, true},
		"a refused one":                                 {func(t *testing.T, f testCrew, task Task) { f.set(t, task, "risk", "high") }, true},
		"after a pass still fixing":                     {reviewed(fixing), true},
		"after a clean pass since that one":             {reviewed(fixing, clean), false},
		"after an incomplete pass":                      {reviewed(incomplete), false},
		"after a fix whose next review was incomplete":  {reviewed(fixing, incomplete), true},
		"after a pass that ended on a fix in tests":     {reviewed(fixedInTests), false},
		"after a fix in tests for an incomplete review": {reviewed(fixedInTestsIncomplete), true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := draftToHandOver(t)
			c.setUp(t, f, task)
			f.handedOver(t, task)
			if draft := f.fakes.gh.PRs[0].Draft; draft != c.wantDraft {
				t.Errorf("the PR is a draft: %t, want %t", draft, c.wantDraft)
			}
		})
	}
}

// GitHub never marks a closed PR ready, so the first hand-over doesn't wait for it to.
func TestATaskWhosePRWasClosedIsHandedOver(t *testing.T) {
	f, task := draftToHandOver(t)
	f.fakes.gh.PRs[0].State = "CLOSED"
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s: %s; want %s", moved.Move, moved.Why, moveHandedOver)
	}
}

// While GitHub won't mark the PR ready, however many drivers ask, the task isn't
// handed over and nothing is recorded, a refusal least of all. The next driver to
// get an answer does both.
func TestAHandOverWaitsForThePRToBeMarkedReady(t *testing.T) {
	for name, c := range map[string]struct {
		hinder func(t *testing.T, f testCrew) (clear func())
		says   string // in drive.log
	}{
		"GitHub refuses": {func(_ *testing.T, f testCrew) func() {
			f.fakes.gh.NotReady = true
			return func() { f.fakes.gh.NotReady = false }
		}, "Resource not accessible"},
		"GitHub doesn't answer": {func(t *testing.T, f testCrew) func() {
			shorten(t, &readyLimit, 50*time.Millisecond)
			f.fakes.hang("gh", "pr", "ready")
			return func() { f.fakes.hung = nil }
		}, "handing-over waits on GitHub: "},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := draftToHandOver(t)
			clear := c.hinder(t, f)
			f.enter(t, task, worker.HandingOver{})
			before, a := len(recordsAfter(t, task, 0)), watched(t)
			for range maxRefusals + 1 {
				if err := f.driveWith(task, a); err != nil {
					t.Fatalf("a hand-over that has to wait = %v, want no failure", err)
				}
			}
			if added := recordsAfter(t, task, before); len(added) != 0 {
				t.Errorf("the waiting hand-over recorded %+v, want nothing", added)
			}
			if log := f.driveLog(t); !strings.Contains(log, c.says) {
				t.Errorf("drive.log holds\n%s\nwant %q in it", log, c.says)
			}

			clear()
			f.drivesToTheUser(t, task, a)
			if f.fakes.gh.PRs[0].Draft {
				t.Error("the PR is a draft once GitHub answers, want it ready")
			}
		})
	}
}

// Wherever a first hand-over is stopped once its checks passed, the next driver
// leaves the PR ready and the task with the user.
func TestAStoppedFirstHandOverStillMarksThePRReady(t *testing.T) {
	for name, stop := range map[string]func(t *testing.T, f testCrew, task Task){
		"as it writes the PR's body": func(_ *testing.T, f testCrew, _ Task) {
			f.whileRuns([]string{"gh", "pr", "edit"}, runtime.Goexit)
		},
		"as it marks the PR ready": func(_ *testing.T, f testCrew, _ Task) {
			f.whileRuns([]string{"gh", "pr", "ready"}, runtime.Goexit)
		},
		"once the PR is ready, before its move": func(t *testing.T, f testCrew, task Task) {
			f.whileRuns([]string{"gh", "pr", "ready"}, func() { failWrite(t, task.RecordsPath(), 1) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := draftToHandOver(t)
			f.enter(t, task, worker.HandingOver{})
			stop(t, f, task)
			a := watched(t)
			f.driveUntilDead(task, a) // its error, when it isn't dead, is the write's
			if at := lastStep(t, task); at != "handing-over" {
				t.Fatalf("the stopped hand-over left the task at %s, want handing-over", at)
			}
			f.drivesToTheUser(t, task, a)
			if f.fakes.gh.PRs[0].Draft {
				t.Error("the PR is still a draft, want it ready")
			}
		})
	}
}

// openQuestion is the task's one open question, or nil when it has none.
func openQuestion(t *testing.T, task Task) *Question {
	t.Helper()
	open, err := task.OpenQuestions()
	if err != nil {
		t.Fatal(err)
	}
	switch len(open) {
	case 0:
		return nil
	case 1:
		return open[0].Question()
	}
	t.Fatalf("the task has %d open questions, want one at most", len(open))
	return nil
}

// The third refused hand-over asks the lead, before the step it leads to has a
// call. A hand-over that passed, or an answer, starts the count again. One refused
// for the evidence that a review's fixes staled isn't counted.
func TestTheThirdRefusedHandOverAsksTheLead(t *testing.T) {
	refused := func(t *testing.T, f testCrew, task Task) {
		t.Helper()
		if moved := f.handedOver(t, task); moved.Move != moveRefusedEvidence {
			t.Fatalf("the hand-over made the move %s, want %s", moved.Move, moveRefusedEvidence)
		}
	}
	for name, c := range map[string]struct {
		between func(t *testing.T, f testCrew, task Task) // after two refusals
		asks    bool
	}{
		"three in a row":              {func(*testing.T, testCrew, Task) {}, true},
		"a passing hand-over between": {func(t *testing.T, f testCrew, task Task) { f.moves(t, task, moveHandedOver, worker.WithUser{}) }, false},
		"an answered question between": {func(t *testing.T, f testCrew, task Task) {
			f.asksAndIsAnswered(t, task, worker.GatheringEvidence{}, "Which browser?", "Any.")
		}, false},
		"a review's fixes between": {func(t *testing.T, f testCrew, task Task) {
			f.moves(t, task, "Found", worker.Reviewing{Review: 1}.Found(worker.Reviewed{}))
			refused(t, f, task)
		}, true},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := prTask(t)
			refused(t, f, task)
			refused(t, f, task)
			if q := openQuestion(t, task); q != nil {
				t.Fatalf("crew asked %q after two refusals", q.Text)
			}
			c.between(t, f, task)
			refused(t, f, task)

			q := openQuestion(t, task)
			if !c.asks {
				if q != nil {
					t.Errorf("crew asked %q, want no question", q.Text)
				}
				return
			}
			if q == nil || q.Kind != QuestionHandOver || q.For != "lead" || strings.Count(q.Text, "no evidence recorded for acceptance criteria 1, 2, 3 of 3") != 3 {
				t.Fatalf("crew asked %+v, want the lead asked about the three refusals", q)
			}
			if at := lastStep(t, task); at != "blocked" {
				t.Errorf("the task is at %s, want blocked, on the answer", at)
			}
		})
	}
}

// Only evidence refused after a review's fixes was staled by them, and not once it
// was gathered again or the user had the task since.
func TestStaledByReview(t *testing.T) {
	addressing := Stepped{Step: worker.AddressingReview{}.Name(), Move: "Found"}
	gathering := Stepped{Step: worker.GatheringEvidence{}.Name(), Move: moveRefusedEvidence}
	handingOver := Stepped{Step: worker.HandingOver{}.Name(), Move: "Clean"}
	for name, c := range map[string]struct {
		before []Stepped
		move   string
		want   bool
	}{
		"evidence, after a review's fixes": {[]Stepped{addressing, handingOver}, moveRefusedEvidence, true},
		"evidence, after a review's fixes and a clean review": {
			[]Stepped{addressing, {Step: worker.Reviewing{}.Name(), Move: "ReviewAgain"}, handingOver}, moveRefusedEvidence, true},
		"evidence, with no review":                     {[]Stepped{handingOver}, moveRefusedEvidence, false},
		"evidence, gathered since a review's fixes":    {[]Stepped{addressing, handingOver, gathering, handingOver}, moveRefusedEvidence, false},
		"evidence, handed over since a review's fixes": {[]Stepped{addressing, handingOver, {Step: worker.WithUser{}.Name(), Move: moveHandedOver}, handingOver}, moveRefusedEvidence, false},
		"the PR's text, after a review's fixes":        {[]Stepped{addressing, handingOver}, "RefusedNoText", false},
	} {
		var records testRecords
		for _, s := range append(c.before, Stepped{Step: "refused-to", Move: c.move}) {
			records.add(t, "2026-12-20 16:00", &s)
		}
		if got := staledByReview(records, records[len(records)-1]); got != c.want {
			t.Errorf("%s: staled by the review %t, want %t", name, got, c.want)
		}
	}
}

// Acceptance criteria that can't be shown to hold are the lead's to rewrite, so
// crew asks at the first refusal. A goal's task asks its goal lead.
func TestAHandOverRefusedForTheBriefAsksAtOnce(t *testing.T) {
	for goal, asks := range map[string]string{"": "lead", "001-goal": "goal-lead"} {
		t.Run(asks, func(t *testing.T) {
			f, task, _ := prTask(t)
			f.set(t, task, "goal", goal)
			brief := strings.ReplaceAll(contents(t, task.Doc), "\n- ", "\n")
			if err := os.WriteFile(task.Path, []byte(brief), 0o644); err != nil {
				t.Fatal(err)
			}
			if moved := f.handedOver(t, task); moved.Move != moveRefusedCriteria || moved.Step != "gathering-evidence" {
				t.Errorf("the hand-over made the move %s to %s, want %s to gathering-evidence", moved.Move, moved.Step, moveRefusedCriteria)
			}
			if q := openQuestion(t, task); q == nil || q.For != asks || !strings.Contains(q.Text, "has no '- ' items") {
				t.Errorf("crew asked %+v, want the %s asked about the criteria", q, asks)
			}
		})
	}
}

// A commit made while the hand-over waited has the step the refusal led to entered
// again. crew still asks before that step's call.
func TestARefusedHandOverIsAskedAboutAfterACommit(t *testing.T) {
	f, task, _ := prTask(t)
	f.enter(t, task, worker.HandingOver{})
	f.asksItsBase(t, task, worker.HandingOver{})
	brief := strings.ReplaceAll(contents(t, task.Doc), "\n- ", "\n")
	if err := os.WriteFile(task.Path, []byte(brief), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRepo{t, f.worktree()}.commit("a fix", "b.go", "package a\n")
	answerOpen(t, task, "Keep its base.")
	a := watched(t)
	f.driveTurns(t, task, a)
	if q := openQuestion(t, task); q == nil || q.Kind != QuestionHandOver || len(a.started) != 0 {
		t.Errorf("after %d calls crew asked %+v, want the lead asked about the refusal before any call", len(a.started), q)
	}
	wantLastMoves(t, task, moveRefusedCriteria, moveCommitted, "Asked")
}

// A stop that comes before crew asks about a refused hand-over only delays the
// question until the task is released.
func TestARefusedHandOverIsAskedAboutAfterAStop(t *testing.T) {
	f, task, _ := prTask(t)
	f.enter(t, task, worker.HandingOver{})
	refused := stepMove{moveRefusedCriteria, worker.GatheringEvidence{}}
	if err := (driver{Crew: f.Crew, task: task}).ownMove(worker.HandingOver{}, refused, "it has no criteria"); err != nil {
		t.Fatal(err)
	}
	a := watched(t)
	f.stopAndRelease(t, task, a)
	f.driveTurns(t, task, a)
	if q := openQuestion(t, task); q == nil || q.Kind != QuestionHandOver || !strings.Contains(q.Text, "it has no criteria") || len(a.started) != 0 {
		t.Errorf("after %d calls crew asked %+v, want the lead asked about the refusal before any call", len(a.started), q)
	}
}

// The step a refused hand-over leads to is done again, so its call gets the
// step's own prompt, though the session it resumes had that before. With it come
// what crew refused the hand-over for, and the lead's answer once there's one.
func TestARefusedHandOversStepIsToldWhy(t *testing.T) {
	step := worker.GatheringEvidence{}
	swapReading(t, func(s worker.GatheringEvidence) reading { // its own would refuse to leave the evidence out
		return readAs(func(r worker.Gathered) stepMove { return stepMove{"AllHeldNoPR", s.AllHeldNoPR(r)} })
	})
	f, task, _ := prTask(t)
	f.enter(t, task, step)
	gathered := try{outcome: agenttest.Returns(`{"result":{"evidence":[]}}`)} // and records nothing, so each hand-over is refused
	asks := try{outcome: agenttest.Returns(asks)}

	calls := f.driveTries(t, task, []try{gathered, gathered, gathered, asks}, "Record it.")
	records := recordsAfter(t, task, 0)
	refusal, _ := newest(records, func(r Record) bool { return r.Stepped() != nil && r.Stepped().Move == "RefusedEvidence" })
	why := reasonTold(refusal.Stepped().Why)
	refused := items(records, kindQuestion)[0].Question()
	if refused.Kind != QuestionHandOver {
		t.Fatalf("the first question is %+v, want the refused hand-over's", refused)
	}
	wantMade(t, calls, []made{
		{"a", callReturned, pickUpTaskTold(task) + "\n\n" + told(step)},
		{"a", callReturned, told(step, why)},
		{"a", callReturned, told(step, why)},
		{"a", callReturned, told(step, why, answerTold(refused.Text, "Record it."))},
	})
}

// Each hand-over writes the whole PR body, in place of what the PR had: the
// worker's recorded part, then the Evidence list from the newest records, in
// either PR convention. The body is recorded as an older crew did.
func TestEachHandOverWritesThePRBodyFromTheRecords(t *testing.T) {
	for convention, recorded := range map[string]string{
		"crew": "Adds paging.\n",
		"repo": "## What\n\nAdds paging.\n\n## Evidence\n\n- `go test ./...` passes.\n\nCloses #12\n\n",
	} {
		t.Run(convention, func(t *testing.T) {
			f, task, sha := prTask(t)
			f.setting(t, "PR_CONVENTIONS="+convention)
			if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
				t.Fatal(err)
			}
			recordOlderPRBody(t, task, recorded)
			handsOverWritingTheRecords := func() string {
				t.Helper()
				if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
					t.Fatalf("the hand-over made the move %s: %s; want %s", moved.Move, moved.Why, moveHandedOver)
				}
				records, err := task.Records()
				if err != nil {
					t.Fatal(err)
				}
				p, err := f.ledgerProject("p")
				if err != nil {
					t.Fatal(err)
				}
				want, _ := prBody(p, task, records)
				got := f.fakes.gh.PRs[0].Body
				if got != want {
					t.Errorf("the PR's body is\n%s\nwant\n%s", got, want)
				}
				return got
			}
			recordAllEvidence(t, task, sha, "go test ./...: ok")
			handsOverWritingTheRecords()

			// New work, and evidence for it: the next hand-over writes the list again.
			next := gitRepo{t, f.worktree()}.commit("more work", "b.go", "package a\n")
			gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
			recordAllEvidence(t, task, next, "go test ./... -run Sort: ok")
			if body := handsOverWritingTheRecords(); strings.Contains(body, sha[:12]) {
				t.Errorf("the PR's body still lists the older evidence:\n%s", body)
			}
		})
	}
}

// The repo's PR conventions shape the body, and change nothing of what a
// hand-over refuses.
func TestAHandOverRefusesTheSameUnderEitherPRConvention(t *testing.T) {
	t.Setenv("GIT_AUTHOR_DATE", "2026-12-08T10:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-12-08T10:00:00Z")
	for name, breaks := range map[string]func(t *testing.T, f testCrew, task Task, sha string){
		"no evidence": func(t *testing.T, _ testCrew, task Task, _ string) { recordPRBody(t, task, bodyOnRecord) },
		"no automated review": func(t *testing.T, f testCrew, task Task, sha string) {
			f.recordAll(t, task, sha)
			f.set(t, task, "auto_review", "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			refused := map[string]handOverRefusal{}
			for _, convention := range []string{"crew", "repo"} {
				f, task, sha := prTask(t)
				f.setting(t, "PR_CONVENTIONS="+convention)
				breaks(t, f, task, sha)
				_, _, err := f.readyToHandOver(t, task)
				r, ok := errors.AsType[handOverRefusal](err)
				if !ok {
					t.Fatalf("with PR_CONVENTIONS=%s the checks gave %v, want a refusal", convention, err)
				}
				refused[convention] = r
			}
			if crew, repo := refused["crew"], refused["repo"]; crew.why != repo.why || crew.next != repo.next {
				t.Errorf("PR_CONVENTIONS=crew refuses with %q and repo with %q, want the same", crew.why, repo.why)
			}
		})
	}
}

// readyToHandOver makes the hand-over's checks as the driver does, with the
// ledger locked.
func (f testCrew) readyToHandOver(t *testing.T, task Task) (prBodyEdit, reviewStanding, error) {
	t.Helper()
	f.unlock()
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.lock(); err != nil {
		t.Fatal(err)
	}
	defer f.unlock()
	return driver{Crew: f.Crew, task: task}.readyToHandOver(p)
}

// A file on SENSITIVE_PATHS raises the task's risk at its hand-over, which
// turns its automated review back on. The line crew logs says nothing of the
// pre-PR passes, which are behind a task being handed over, even one that
// opens no PR.
func TestAHandOverRaisesTheRiskAndTurnsAutomatedReviewBackOn(t *testing.T) {
	f, task, sha := evidenceCrew(t)
	gitRepo{t, f.worktree()}.git("push", "-q", "origin", "HEAD:"+testBranch)
	f.set(t, task, "risk", "medium", "pre_pr_review", "no")
	f.recordAll(t, task, sha)
	f.setting(t, "SENSITIVE_PATHS=a.go")
	f.readyToHandOver(t, task)
	if task.Risk() != RiskHigh || task.AutomatedReviewOff() {
		t.Errorf("the task is %s risk with automated review off: %t; want high, and on", task.Risk(), task.AutomatedReviewOff())
	}
	if want := "risk → high: touches a.go; automated review back on"; !logged(task, want) {
		t.Errorf("the task's Log holds %+v, want %q", task.LogEntries(), want)
	}
}

// A hand-over that can't tell whether the task changed a sensitive path doesn't
// pass, nor send a step after anything.
func TestAHandOverThatCantCheckSensitivePathsDoesntPass(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.setting(t, "SENSITIVE_PATHS=':(nosuchmagic)db'")
	_, _, err := f.readyToHandOver(t, task)
	if _, refused := errors.AsType[handOverRefusal](err); refused || err == nil || !strings.Contains(err.Error(), "couldn't check SENSITIVE_PATHS") {
		t.Errorf("the checks gave %v, want that SENSITIVE_PATHS couldn't be checked", err)
	}
}

// Evidence on a commit that's only here doesn't pass: the PR's links to it
// would lead nowhere.
func TestAHandOverRefusesEvidenceOnWorkOriginDoesntHave(t *testing.T) {
	f, task, _ := prTask(t)
	sha := gitRepo{t, f.worktree()}.commit("more work", "b.go", "package a\n")
	f.recordAll(t, task, sha)
	_, _, err := f.readyToHandOver(t, task)
	if err == nil || !strings.Contains(err.Error(), "ran on work the branch on origin doesn't have yet") {
		t.Errorf("the checks gave %v, want the evidence refused for work origin doesn't have", err)
	}
}

// While a hand-over writes the PR body, no other crew command gets the task's
// worktree, so nothing else edits the PR meanwhile.
func TestAHandOverHoldsTheWorktreeWhileItWritesThePRBody(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	p, err := f.loadProject("p")
	if err != nil {
		t.Fatal(err)
	}
	var taken error
	f.whileRuns([]string{"gh", "pr", "edit"}, func() {
		held, err := f.another().worktreeLock(p, task)
		if err == nil {
			held.Close()
		}
		taken = err
	})
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the hand-over made the move %s, want %s", moved.Move, moveHandedOver)
	}
	var waits *exitError
	if !errors.As(taken, &waits) || waits.code != exitNotYet {
		t.Errorf("taking the worktree lock while the hand-over wrote the PR body = %v, want it to exit %d", taken, exitNotYet)
	}
}
