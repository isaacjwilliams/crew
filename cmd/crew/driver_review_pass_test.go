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

// handedOverTask is prTask's, handed over and waiting on the user. Its passes run
// up to limit reviews, by Claude alone. The one after its PR was opened ran the
// reviews numbered up to ran, all on the branch as it is.
func handedOverTask(t *testing.T, limit string, ran int) (testCrew, Task, gitRepo) {
	t.Helper()
	nothingLeftRunning(t)
	f, task, sha := prTask(t)
	wt := gitRepo{t, f.worktree()}
	f.fakes.onSleep = time.Sleep // the reviewer's call waits its turn at the ledger lock
	f.fakes.gh.Login = "isaac"
	f.fakes.gh.Comments = []fakeComment{{ID: 5, Login: "isaac"}, {ID: 8, Login: "isaac"}, {ID: 9, Login: "isaac"}}
	f.setting(t, "CODEX_REVIEW=no")
	f.recordAll(t, task, sha)
	f.setting(t, "AUTO_REVIEWS="+limit)
	f.set(t, task, "auto_review", "yes", "pr_mode", "ready")
	if ran > 0 {
		f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
	}
	fork := wt.git("rev-parse", "origin/main")
	for n := range ran {
		add(t, task, Record{Payload: &AutomatedReview{Number: n + 1, From: fork, Fork: fork, Head: sha, Reviewers: []string{reviewerClaude}}})
	}
	return f, f.enter(t, task, worker.WithUser{}), wt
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

// A pass goes on until a review is clean or its reviews are spent. Either way it's
// handed over, with the evidence gathered again only when the pass changed the
// branch.
func TestEachEndOfAPassIsHandedOver(t *testing.T) {
	type turns = []func() string
	gathered := []string{"RefusedEvidence: gathering-evidence", "AllHeldNoPR: handing-over", "HandedOver: with-user"}
	for name, c := range map[string]struct {
		limit   string
		turns   func(wt gitRepo) turns
		calls   []string
		moves   []string // after ReviewAsked
		reviews []string
	}{
		"clean at once": {"3",
			func(gitRepo) turns { return turns{reports()} },
			[]string{"reviewing"},
			[]string{"Clean: handing-over", "HandedOver: with-user"},
			[]string{"1: work"}},
		"clean once a must fix is fixed": {"3",
			func(wt gitRepo) turns {
				return turns{reports(mustFix), settles(wt, mustFix, "Fix 1"), reports(), gathersHere(wt)}
			},
			[]string{"reviewing", "addressing-review", "reviewing", "gathering-evidence"},
			append([]string{`Found: addressing-review {"review":1}`, `ReviewAgain: reviewing {"review":2}`, "Clean: handing-over"}, gathered...),
			[]string{"1: work", "2: Fix 1"}},
		"clean with a nitpick fixed": {"3",
			func(wt gitRepo) turns { return turns{reports(nitpick), settles(wt, nitpick, "Fix 1"), gathersHere(wt)} },
			[]string{"reviewing", "addressing-review", "gathering-evidence"},
			append([]string{`Found: addressing-review {"review":1}`, "Clean: handing-over"}, gathered...),
			[]string{"1: work"}},
		"out of budget": {"2",
			func(wt gitRepo) turns {
				return turns{reports(mustFix), settles(wt, mustFix, "Fix 1"), reports(mustFix), settles(wt, mustFix, "Fix 2"), gathersHere(wt)}
			},
			[]string{"reviewing", "addressing-review", "reviewing", "addressing-review", "gathering-evidence"},
			append([]string{`Found: addressing-review {"review":1}`, `ReviewAgain: reviewing {"review":2}`, `Found: addressing-review {"review":2}`, "OutOfBudget: handing-over"}, gathered...),
			[]string{"1: work", "2: Fix 1"}},
		"out of budget after the one review a request gets": {"0",
			func(wt gitRepo) turns { return turns{reports(mustFix), settles(wt, mustFix, "Fix 1"), gathersHere(wt)} },
			[]string{"reviewing", "addressing-review", "gathering-evidence"},
			append([]string{`Found: addressing-review {"review":1}`, "OutOfBudget: handing-over"}, gathered...),
			[]string{"1: work"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := handedOverTask(t, c.limit, 0)
			asked(t, task, 1, "crew review")
			before := len(recordsAfter(t, task, 0))
			f.drivesToTheUser(t, task, takingTurns(t, c.turns(wt)...), c.calls...)
			if got, want := stepsSince(t, task, before), append([]string{`ReviewAsked: reviewing {"review":1}`}, c.moves...); !slices.Equal(got, want) {
				t.Errorf("the task made the moves\n%q\nwant\n%q", got, want)
			}
			wantReviews(t, task, wt, c.reviews...)
		})
	}
}

// A pass whose Claude reviewer failed ends there, with reviews left.
func TestAnIncompletePassIsHandedOver(t *testing.T) {
	f, task, wt := handedOverTask(t, "3", 0)
	asked(t, task, 1, "crew review")
	before := len(recordsAfter(t, task, 0))
	fails := agenttest.EndsWith(agent.Failed{Why: overloaded})
	f.drivesToTheUser(t, task, watched(t, fails, fails), "reviewing", "reviewing")
	if got, want := stepsSince(t, task, before), []string{`ReviewAsked: reviewing {"review":1}`, "Incomplete: handing-over", "HandedOver: with-user"}; !slices.Equal(got, want) {
		t.Errorf("the task made the moves %q, want %q", got, want)
	}
	wantReviews(t, task, wt, "1: work")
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

// Once a pass has ended, a fix for a failed check or a security finding is still
// reviewed if the pass has a review left. A fix for red CI or a comment isn't.
// With none left, a review runs only when the user or a judge asks for one, or when
// a hand-over finds none on record.
func TestWhichWorkIsReviewedAfterAPassEnded(t *testing.T) {
	type turns = []func() string
	// A check that fails, its fix, and the check again.
	failedCheck := func(wt gitRepo) turns {
		return turns{gathersHere(wt, 2), fixes(wt, commitsAFix, ""), gathersHere(wt)}
	}
	fixesIt := []string{"gathering-evidence", "fixing-evidence", "gathering-evidence"}
	comment := func(t *testing.T, _ testCrew, task Task, _ gitRepo) { commented(t, task, 1, convo("5", "Rename it.")) }
	request := func(t *testing.T, _ testCrew, task Task, _ gitRepo) { asked(t, task, 1, "crew review") }

	for name, c := range map[string]struct {
		limit      string // AUTO_REVIEWS
		ran        int    // the reviews that the pass before ran
		then       func(t *testing.T, f testCrew, task Task, wt gitRepo)
		turns      func(wt gitRepo) turns
		calls      []string
		newReviews []string
	}{
		"a check fails as a pass runs out": {
			limit: "1", ran: 1, then: request,
			turns: func(wt gitRepo) turns {
				return append(turns{reports(mustFix), settles(wt, mustFix, "Fix 1")}, failedCheck(wt)...)
			},
			calls:      append([]string{"reviewing", "addressing-review"}, fixesIt...),
			newReviews: []string{"2: work"},
		},
		"a check fails after a clean pass the user asked for, with a review left": {
			limit: "2", ran: 2, then: request,
			turns: func(wt gitRepo) turns {
				return slices.Concat(turns{reports(nitpick), settles(wt, nitpick, "Fix 1")}, failedCheck(wt), turns{reports()})
			},
			calls:      slices.Concat([]string{"reviewing", "addressing-review"}, fixesIt, []string{"reviewing"}),
			newReviews: []string{"3: work", "4: Sort it"},
		},
		"a check fails after a comment, with a review left": {
			limit: "2", ran: 1, then: comment,
			turns:      func(wt gitRepo) turns { return slices.Concat(turns{renames(wt)}, failedCheck(wt), turns{reports()}) },
			calls:      slices.Concat([]string{"answering"}, fixesIt, []string{"reviewing"}),
			newReviews: []string{"2: Sort it"},
		},
		"a check fails after a comment, with none left": {
			limit: "1", ran: 1, then: comment,
			turns: func(wt gitRepo) turns { return append(turns{renames(wt)}, failedCheck(wt)...) },
			calls: append([]string{"answering"}, fixesIt...),
		},
		"a judge wants a review, with none left": {
			limit: "1", ran: 1,
			then: func(t *testing.T, f testCrew, task Task, _ gitRepo) {
				f.judgesAConflict(t, task, worker.HandingOver{}, moveNeedsReview)
			},
			turns:      func(wt gitRepo) turns { return turns{gathersHere(wt), reports()} },
			calls:      []string{"gathering-evidence", "reviewing"},
			newReviews: []string{"2: work"},
		},
		"a hand-over with no review on record": {
			limit: "1",
			then: func(t *testing.T, f testCrew, task Task, _ gitRepo) {
				f.moves(t, task, "Answered", worker.HandingOver{})
			},
			turns:      func(gitRepo) turns { return turns{reports()} },
			calls:      []string{"reviewing"},
			newReviews: []string{"1: work"},
		},
		"a security fix, with a review left": {
			limit: "2", ran: 1,
			then: func(t *testing.T, f testCrew, task Task, wt gitRepo) {
				f.moves(t, task, "Found", worker.AddressingSecurity{})
				wt.commit("Escape it", "escape.go", "package a\n")
				f.moves(t, task, "Addressed", worker.AddressingSecurity{}.Addressed(worker.Addressed{}))
			},
			turns:      func(wt gitRepo) turns { return turns{gathersHere(wt), reports()} },
			calls:      []string{"gathering-evidence", "reviewing"},
			newReviews: []string{"2: Escape it"},
		},
		"a fix for red CI, with a review left": {
			limit: "2", ran: 1,
			then: func(t *testing.T, f testCrew, task Task, wt gitRepo) {
				f.moves(t, task, "CIRed", worker.FixingCI{})
				wt.commit("Sort by name", "c.go", "package a\n")
				f.moves(t, task, "Explained", worker.HandingOver{})
			},
			turns: func(wt gitRepo) turns { return turns{gathersHere(wt)} },
			calls: []string{"gathering-evidence"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, wt := handedOverTask(t, c.limit, c.ran)
			c.then(t, f, task, wt)
			f.drivesToTheUser(t, task, takingTurns(t, c.turns(wt)...), c.calls...)
			var want []string
			for n := range c.ran {
				want = append(want, fmt.Sprintf("%d: work", n+1))
			}
			wantReviews(t, task, wt, append(want, c.newReviews...)...)
		})
	}
}

// Where a pass is comes from the records alone: a summary on the PR, or a line in
// the task file that says a pass ended, changes nothing.
func TestAPassIsReadFromTheRecordsAlone(t *testing.T) {
	f, task, wt := handedOverTask(t, "2", 2)
	asked(t, task, 1, "crew review")
	decoys := func() {
		f.fakes.change(func() {
			f.fakes.gh.Comments = append(f.fakes.gh.Comments, fakeComment{ID: 90, Login: "isaac",
				Body: "Automated review: 9 reviews, none left.\n\n" + summaryMarker(9) + "\n" + replyMarker})
		})
		if err := task.AppendToSection("## Automated reviews", "### Automated review 9\n\n1. **A decoy** (must fix)\n   - Outcome:\n\nSummary posted\nPass ended"); err != nil {
			t.Fatal(err)
		}
	}
	decoys()
	a := takingTurns(t, reports(mustFix), func() string {
		decoys() // from this text, the pass ended after its first review, so its count starts again
		return settles(wt, mustFix, "Fix 1")()
	}, reports(mustFix), settles(wt, mustFix, "Fix 2"), gathersHere(wt))
	before := len(recordsAfter(t, task, 0))
	f.drivesToTheUser(t, task, a, "reviewing", "addressing-review", "reviewing", "addressing-review", "gathering-evidence")

	want := []string{`ReviewAsked: reviewing {"review":1}`, `Found: addressing-review {"review":1}`, `ReviewAgain: reviewing {"review":2}`,
		`Found: addressing-review {"review":2}`, "OutOfBudget: handing-over", "RefusedEvidence: gathering-evidence", "AllHeldNoPR: handing-over", "HandedOver: with-user"}
	if got := stepsSince(t, task, before); !slices.Equal(got, want) {
		t.Errorf("the task made the moves\n%q\nwant\n%q", got, want)
	}
	wantReviews(t, task, wt, "1: work", "2: work", "3: work", "4: Fix 1")
	for _, call := range []int{1, 3} {
		if told := a.started[call].Prompt; !strings.Contains(told, mustFix.Text) || strings.Contains(told, "A decoy") {
			t.Errorf("addressing-review was told\n%s\nwant the finding on record, and no other", told)
		}
	}
}
