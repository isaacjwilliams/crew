package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// Whole passes of automated review, driven until the task waits on the user.

// handedOverTask is unreviewedTask's, handed over and waiting on the user. The pass
// after its PR was opened ran the reviews numbered up to ran, all on the branch as
// it is.
func handedOverTask(t *testing.T, limit string, ran int) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, wt := unreviewedTask(t, limit)
	if ran > 0 {
		f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
	}
	ranReviews(t, task, wt, ran)
	return f, f.enter(t, task, worker.WithUser{}), wt
}

// ranReviews records the reviews numbered up to ran, all clean and on the branch as
// it is.
func ranReviews(t *testing.T, task Task, wt gitRepo, ran int) {
	t.Helper()
	fork, head := wt.git("rev-parse", "origin/main"), wt.git("rev-parse", "HEAD")
	for n := range ran {
		add(t, task, Record{Payload: &AutomatedReview{Number: n + 1, From: fork, Fork: fork, Head: head, Reviewers: []string{reviewerClaude}}})
	}
}

// unreviewedTask is prTask's, with all a hand-over needs but a review. Its passes run
// up to limit reviews, by Claude alone.
func unreviewedTask(t *testing.T, limit string) (testCrew, Task, gitRepo) {
	t.Helper()
	nothingLeftRunning(t)
	f, task, sha := prTask(t)
	f.fakes.gh.Comments = []fakeComment{{ID: 5, Login: "isaac"}, {ID: 8, Login: "isaac"}, {ID: 9, Login: "isaac"}}
	f.recordAll(t, task, sha)
	f.reviewedByClaude(t, task, limit)
	return f, task, gitRepo{t, f.worktree()}
}

// firstRunTask is openingTask's, whose PR is to be marked ready. Its pass runs up to
// limit reviews, by Claude alone.
func firstRunTask(t *testing.T, limit string) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task := openingTask(t)
	f.reviewedByClaude(t, task, limit)
	return f, task, gitRepo{t, f.worktree()}
}

// reviewedByClaude has each of the task's passes run up to limit reviews, by Claude
// alone, and its first hand-over mark the PR ready.
func (f testCrew) reviewedByClaude(t *testing.T, task Task, limit string) {
	t.Helper()
	f.fakes.onSleep = time.Sleep // the reviewer's call waits its turn at the ledger lock
	f.fakes.gh.Login = "isaac"
	f.setting(t, "CODEX_REVIEW=no")
	f.setting(t, "AUTO_REVIEWS="+limit)
	f.set(t, task, "auto_review", "yes", "pr_mode", "ready")
}

// asked records a round with the user's requests for a review.
func asked(t *testing.T, task Task, number int, requests ...string) {
	t.Helper()
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: number, ReviewRequests: requests}})
}

// The findings of a review that isn't clean once they're fixed, and of one that is.
var (
	mustFix = worker.ReportedFinding{Title: "It crashes", Severity: "must fix", Place: "a.go:1", Text: "An empty page panics."}
	nitpick = worker.ReportedFinding{Title: "A typo", Severity: "nitpick", Place: "a.go:1", Text: "It says pgae."}
)

// reports is a reviewer's turn that finds findings.
func reports(findings ...worker.ReportedFinding) func() string {
	return func() string { return claudeReports(findings...) }
}

// settles is a turn that fixes a review's one finding, found, in a commit called
// subject.
func settles(wt gitRepo, found worker.ReportedFinding, subject string) func() string {
	return func() string {
		sha := wt.commit(subject, subject+".go", "package a\n")
		return returning(withOutcomes(agrees(Severity(found.Severity), OutcomeFixed, inCommits(sha))))
	}
}

// renames is a turn that answers comment 5 with a commit.
func renames(wt gitRepo) func() string {
	return func() string {
		wt.commit("Rename it", "renamed.go", "package a\n")
		return replying("5")()
	}
}

// drivesToTheUser drives the task with a, and checks that the task then waits on
// the user with nothing asked, after calls of steps.
func (f testCrew) drivesToTheUser(t *testing.T, task Task, a *watchedAgent, steps ...string) {
	t.Helper()
	before := len(recordsAfter(t, task, 0))
	if err := f.drive(task, a, stepPrompt); err != nil {
		t.Fatal(err)
	}
	records := recordsAfter(t, task, 0)
	var called []string
	for _, r := range records[before:] {
		if r.Called() != nil {
			called = append(called, stepOf(records, r).Step)
		}
	}
	if !slices.Equal(called, steps) {
		t.Errorf("crew called %q, want %q; drive.log holds\n%s", called, steps, f.driveLog(t))
	}
	if at, q := lastStep(t, task), openQuestion(t, task); at != "with-user" || q != nil {
		t.Errorf("the task is at %s with the question %+v, want it with the user and nothing asked", at, q)
	}
}

// wantReviews checks the reviews on the task's record, each as its number and the
// subject of the commit it read up to.
func wantReviews(t *testing.T, task Task, wt gitRepo, want ...string) {
	t.Helper()
	reviews, err := task.AutomatedReviews()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range reviews {
		got = append(got, fmt.Sprintf("%d: %s", r.Number, wt.git("log", "-1", "--format=%s", r.Head)))
	}
	if !slices.Equal(got, want) {
		t.Errorf("the reviews read %q, want %q", got, want)
	}
}

// A pass that fixes what it found goes on until a review is clean or its reviews
// are spent, not counting those of the pass before. Either way it's handed over,
// once the evidence is gathered again.
func TestEachEndOfAPassIsHandedOver(t *testing.T) {
	for name, c := range map[string]struct {
		second func(wt gitRepo) []func() string // the turns of the pass's second review
		calls  []string
		moves  []string
	}{
		"clean": {
			func(gitRepo) []func() string { return []func() string{reports()} },
			[]string{"reviewing"},
			[]string{"Clean: handing-over"}},
		"out of budget": {
			func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settles(wt, mustFix, "Fix 2")}
			},
			[]string{"reviewing", "addressing-review"},
			[]string{`Found: addressing-review {"review":2}`, "OutOfBudget: handing-over"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := handedOverTask(t, "2", 2)
			asked(t, task, 1, "crew review")
			before := len(recordsAfter(t, task, 0))
			turns := slices.Concat([]func() string{reports(mustFix), settles(wt, mustFix, "Fix 1")}, c.second(wt), []func() string{gathersHere(wt)})
			f.drivesToTheUser(t, task, takingTurns(t, turns...),
				slices.Concat([]string{"reviewing", "addressing-review"}, c.calls, []string{"gathering-evidence"})...)
			want := slices.Concat(
				[]string{`ReviewAsked: reviewing {"review":1}`, `Found: addressing-review {"review":1}`, `ReviewAgain: reviewing {"review":2}`},
				c.moves,
				[]string{"RefusedEvidence: gathering-evidence", "AllHeldNoPR: handing-over", "HandedOver: with-user"})
			if got := stepsSince(t, task, before); !slices.Equal(got, want) {
				t.Errorf("the task made the moves\n%q\nwant\n%q", got, want)
			}
			wantReviews(t, task, wt, "1: work", "2: work", "3: work", "4: Fix 1")
		})
	}
}

// writesPR is the turn that gives crew the text of the PR to open.
func writesPR() string { return prText }

// Once its PR is open, a first run's pass runs as many reviews as the project allows,
// with no minimum of one. A task can turn it off, but not at high risk.
func TestAFirstRunIsReviewedAsItsSettingsAllow(t *testing.T) {
	for name, c := range map[string]struct {
		limit, autoReview, risk string
		reviewed                bool
	}{
		"on":                                 {"2", "", "medium", true},
		"off for the task":                   {"2", "no", "medium", false},
		"off for the task, at high risk":     {"2", "no", "high", true},
		"none for the project":               {"0", "", "medium", false},
		"none for the project, at high risk": {"0", "", "high", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := firstRunTask(t, c.limit)
			f.set(t, task, "auto_review", c.autoReview, "risk", c.risk)
			add(t, task, Record{Payload: &SecurityReview{Findings: "Nothing found."}}) // which high risk needs
			before := len(recordsAfter(t, task, 0))
			calls, moves := []string{"opening-pr"}, []string{"NoReview: handing-over"}
			if c.reviewed {
				calls, moves = append(calls, "reviewing"), []string{`Opened: reviewing {"review":1}`, "Clean: handing-over"}
			}
			f.drivesToTheUser(t, task, takingTurns(t, writesPR, reports()), calls...)
			if got, want := stepsSince(t, task, before), append(moves, "HandedOver: with-user"); !slices.Equal(got, want) {
				t.Errorf("the task made the moves\n%q\nwant\n%q", got, want)
			}
		})
	}
}

// However a first run's pass ends, the task is handed over with nothing asked. The PR
// is marked ready unless the pass ran out of reviews while still fixing, whatever the
// gates needed after it.
func TestEachEndOfAFirstRunsPassIsHandedOver(t *testing.T) {
	settled := []string{"RefusedEvidence", "AllHeldNoPR", moveHandedOver}
	gateFixed := []string{"RefusedEvidence", "SomeFailed", "Fixed", "AllHeldNoPR", moveHandedOver}
	for name, c := range map[string]struct {
		limit string
		turns func(wt gitRepo) []func() string // after the PR's text
		calls []string
		moves []string
		draft bool
	}{
		"clean, once it fixed what it found": {"2",
			func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settles(wt, mustFix, "Fix 1"), reports(), gathersHere(wt)}
			},
			[]string{"reviewing", "addressing-review", "reviewing", "gathering-evidence"},
			slices.Concat([]string{"Found", "ReviewAgain", "Clean"}, settled), false},
		"still fixing": {"1",
			func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settles(wt, mustFix, "Fix 1"), gathersHere(wt)}
			},
			[]string{"reviewing", "addressing-review", "gathering-evidence"},
			slices.Concat([]string{"Found", "OutOfBudget"}, settled), true},
		"still fixing, then a gate failed": {"1",
			func(wt gitRepo) []func() string {
				return []func() string{reports(mustFix), settles(wt, mustFix, "Fix 1"), gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
			},
			[]string{"reviewing", "addressing-review", "gathering-evidence", "fixing-evidence", "gathering-evidence"},
			slices.Concat([]string{"Found", "OutOfBudget"}, gateFixed), true},
		"clean, then a gate failed": {"1",
			func(wt gitRepo) []func() string {
				return []func() string{reports(nitpick), settles(wt, nitpick, "Fix 1"), gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
			},
			[]string{"reviewing", "addressing-review", "gathering-evidence", "fixing-evidence", "gathering-evidence"},
			slices.Concat([]string{"Found", "Clean"}, gateFixed), false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := firstRunTask(t, c.limit)
			before := len(recordsAfter(t, task, 0))
			turns := append([]func() string{writesPR}, c.turns(wt)...)
			f.drivesToTheUser(t, task, takingTurns(t, turns...), append([]string{"opening-pr"}, c.calls...)...)
			var moves []string
			for _, r := range recordsAfter(t, task, before) {
				if s := r.Stepped(); s != nil {
					moves = append(moves, s.Move)
				}
			}
			if want := append([]string{moveOpened}, c.moves...); !slices.Equal(moves, want) {
				t.Errorf("the task made the moves %q, want %q", moves, want)
			}
			if draft := f.fakes.gh.PRs[0].Draft; draft != c.draft {
				t.Errorf("the PR is a draft: %t, want %t", draft, c.draft)
			}
		})
	}
}

// With pr_mode none, a first run has nothing to review or mark ready.
func TestAFirstRunWithNoPRIsHandedOverUnreviewed(t *testing.T) {
	f, task, wt := unreviewedTask(t, "2")
	f.fakes.gh.PRs = nil
	f.set(t, task, "pr", "", "pr_mode", "none")
	f.enter(t, task, worker.GatheringEvidence{})
	f.drivesToTheUser(t, task, takingTurns(t, gathersHere(wt)), "gathering-evidence")
	wantSteps(t, task, "handing-over", "with-user")
	wantReviews(t, task, wt)
	for _, ran := range f.fakes.ran {
		if strings.HasPrefix(ran, "gh pr ") {
			t.Errorf("crew ran %q, want no gh pr command", ran)
		}
	}
}

// When a check fails on what a clean pass changed, its fix is reviewed while the
// pass has a review left.
func TestAFailedChecksFixIsReviewedAfterACleanPass(t *testing.T) {
	f, task, wt := handedOverTask(t, "2", 0)
	asked(t, task, 1, "crew review")
	f.drivesToTheUser(t, task,
		takingTurns(t, reports(nitpick), settles(wt, nitpick, "Fix 1"), gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt), reports()),
		"reviewing", "addressing-review", "gathering-evidence", "fixing-evidence", "gathering-evidence", "reviewing")
	wantReviews(t, task, wt, "1: work", "2: Sort it")
}

// The comments that wait beside a request, in its round or in one of their own,
// are answered and handed over first. The review reads what they changed.
func TestCommentsAreAnsweredBeforeTheReviewAskedForWithThem(t *testing.T) {
	comments, requests := []UserComment{convo("5", "Rename it.")}, []string{"comment 8", "crew review"}
	for name, c := range map[string]struct {
		rounds              []Round
		answered, reviewing string
	}{
		"in one round":      {[]Round{{Number: 1, Comments: comments, ReviewRequests: requests}}, "answering 1", "reviewing 1"},
		"the comment first": {[]Round{{Number: 1, Comments: comments}, {Number: 2, ReviewRequests: requests}}, "answering 1", "reviewing 2"},
		"the request first": {[]Round{{Number: 1, ReviewRequests: requests}, {Number: 2, Comments: comments}}, "answering 2", "reviewing 1"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := handedOverTask(t, "3", 1)
			for _, r := range c.rounds {
				recordRounds(t, task, testRound{"2026-12-20 16:00", r})
			}
			f.drivesToTheUser(t, task, takingTurns(t, renames(wt), gathersHere(wt), reports()), "answering", "gathering-evidence", "reviewing")
			wantSteps(t, task, "with-user", c.answered, "handing-over", "gathering-evidence", "handing-over", "with-user", c.reviewing, "handing-over", "with-user")
			wantReviews(t, task, wt, "1: work", "2: Rename it")
		})
	}
}

// Another request has a pass of its own, though it comes from where the last did.
// One made during a pass waits for that pass to end.
func TestAnotherRequestHasAPassOfItsOwn(t *testing.T) {
	twice := []string{"reviewing 1", "handing-over", "with-user", "reviewing 2", "handing-over", "with-user"}
	for name, requests := range map[string][2]string{
		"crew review twice": {"crew review", "crew review"},
		"two PR comments":   {"comment 8", "comment 9"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := handedOverTask(t, "3", 0)
			for i, request := range requests {
				asked(t, task, i+1, request)
				f.drivesToTheUser(t, task, takingTurns(t, reports()), "reviewing")
			}
			wantSteps(t, task, twice...)
			wantReviews(t, task, wt, "1: work", "2: work")
		})
	}
	t.Run("the second during the first's pass", func(t *testing.T) {
		f, task, wt := handedOverTask(t, "3", 0)
		asked(t, task, 1, "crew review")
		f.drivesToTheUser(t, task, takingTurns(t, func() string {
			asked(t, task, 2, "crew review")
			return claudeReports()
		}, reports()), "reviewing", "reviewing")
		wantSteps(t, task, twice...)
		wantReviews(t, task, wt, "1: work", "2: work")
	})
}

// A driver that dies during the review leaves the next one to finish that pass,
// not to start another.
func TestARequestIsTakenUpOnceThoughItsDriverDied(t *testing.T) {
	f, task, wt := handedOverTask(t, "3", 0)
	asked(t, task, 1, "crew review")
	a := watched(t, agenttest.EndsWith(agent.Failed{Why: overloaded}), agenttest.Returns(claudeReports()))
	f.leaveACall(t, task, a, func() {})
	f.drivesToTheUser(t, task, a, "reviewing")
	wantSteps(t, task, "reviewing 1", "handing-over", "with-user")
	wantReviews(t, task, wt, "1: work")
}

// Rounds of other kinds before, between and during the requests a pass takes up
// are each taken up once.
func TestRoundsAroundARequestAreEachTakenUpOnce(t *testing.T) {
	f, task, wt := handedOverTask(t, "3", 1)
	// The section crew ci-fix writes goesRed's round under.
	if err := task.AppendToSection("## Review rounds", ""); err != nil {
		t.Fatal(err)
	}
	conflict := BaseConflict{Base: "main", At: "abc1234"}
	recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: 1, Conflict: conflict}})
	asked(t, task, 2, "crew review")
	red := shortSHA(wt.git("rev-parse", "HEAD"))
	f.goesRed(t, task, 7) // round 3
	asked(t, task, 4, "comment 8")

	turns, _ := fixesRedCI(wt, red)
	turns = append(turns, func() string {
		commented(t, task, 5, convo("5", "Rename it."))
		recordRounds(t, task, testRound{"2026-12-20 16:00", Round{Number: 6, Conflict: conflict}})
		return claudeReports()
	}, replying("5"))
	f.drivesToTheUser(t, task, takingTurns(t, turns...), "fixing-ci", "gathering-evidence", "reviewing", "answering")
	wantSteps(t, task, "with-user",
		"merging-base 1", "handing-over", "with-user",
		"fixing-ci 3", "handing-over", "gathering-evidence", "handing-over", "with-user",
		"reviewing 4", "handing-over", "with-user",
		"merging-base 6", "handing-over", "with-user",
		"answering 5", "handing-over", "with-user")
	wantReviews(t, task, wt, "1: work", "2: Sort by name")
}
