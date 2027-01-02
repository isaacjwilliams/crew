package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// aReview is an automated review that found nothing.
var aReview = testReview{at: "2026-12-08 10:00"}

// judgedSettling is a settling that comes after an automated review, so its resolution
// is judged on the way.
func judgedSettling(t *testing.T, ready func(t *testing.T) settling) settling {
	t.Helper()
	s := ready(t)
	recordReviews(t, s.task, aReview)
	settled := slices.Index(s.steps, s.at.Name()) + 1
	s.steps = slices.Insert(s.steps, settled, "judging-resolution")
	return s
}

// verdict is what a call says of a resolution.
func verdict(needsReview bool) worker.ResolutionJudged {
	return worker.ResolutionJudged{Conflicts: "Both sides page.", Settled: "It pages both ways.", NeedsReview: needsReview, Why: "It's what each side wrote."}
}

const (
	noReview    = "No."
	needsReview = "Yes."
)

// wantVerdicts checks that crew's comments on the PR are one for each resolution, with
// what each says of needing a review.
func (f testCrew) wantVerdicts(t *testing.T, reviews ...string) {
	t.Helper()
	var got []string
	for _, c := range f.fakes.gh.Comments {
		_, answer, _ := strings.Cut(c.Body, "**Does the resolution need another review?** ")
		answer, _, _ = strings.Cut(answer, "\n")
		got = append(got, answer)
	}
	if !slices.Equal(got, reviews) {
		t.Errorf("crew's comments say of a review %q, want %q\ndrive.log:\n%s", got, reviews, f.driveLog(t))
	}
}

// Each of a verdict's texts starts a paragraph of its own, so one that's a list reads as
// a list.
func TestVerdictCommentKeepsEachTextApart(t *testing.T) {
	said := verdictComment(worker.ResolutionJudged{
		Conflicts:   "- a.go: both page\n- b.go: both sort\n",
		Settled:     "- a.go: pages both ways\n- b.go: sorts once",
		NeedsReview: true,
		Why:         "Neither side wrote b.go's sort.\n",
	})
	want := "## A conflict was settled after a review\n\n" +
		"**What conflicted**\n\n- a.go: both page\n- b.go: both sort\n\n" +
		"**How it was settled**\n\n- a.go: pages both ways\n- b.go: sorts once\n\n" +
		"**Does the resolution need another review?** Yes.\n\nNeither side wrote b.go's sort.\n"
	if said != want {
		t.Errorf("the comment is %q, want %q", said, want)
	}
}

// Once an automated review has read the branch, a call judges how a conflict was
// settled, with the resolution on origin already. With no review needed, the task goes
// on where it was going. Otherwise its evidence is gathered for one.
func TestAConflictSettledAfterAReviewIsJudged(t *testing.T) {
	for name, ready := range settlings {
		for _, needs := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, needs a review: %t", name, needs), func(t *testing.T) {
				s := judgedSettling(t, ready)
				comment, moved := noReview, moveNoReview
				if needs {
					comment, moved = needsReview, moveNeedsReview
					s.steps = append(s.steps[:slices.Index(s.steps, "judging-resolution")+1], "gathering-evidence")
					s.want = func() {} // the PR moves onto its new base at the hand-over
				}
				pushes := countPushes(t, s.f)
				var settled, onOrigin string
				a := takingTurns(t, s.f.settles(t, s.task), func() string {
					settled, onOrigin = gitRepo{t, s.f.worktree()}.git("rev-parse", "HEAD"), s.f.originsBranch(t)
					return returning(verdict(needs))
				})
				s.f.driveTurns(t, s.task, a)

				s.wantCarriedOn(t, pushes())
				s.f.wantVerdicts(t, comment)
				if onOrigin != settled {
					t.Errorf("origin's branch is at %s as the judge starts, want the resolution, %s", onOrigin, settled)
				}
				if moves := movesOf(t, s.task); !slices.Contains(moves, moved) {
					t.Errorf("the task made the moves %q, want %s", moves, moved)
				}
			})
		}
	}
}

// A resolution that needs a review gets one once every check holds, whatever the task's
// budget has left.
func TestAResolutionIsReviewedWithNoReviewsLeft(t *testing.T) {
	t.Parallel()
	for name, reviews := range map[string]string{"automated review is off": "no", "the budget is spent": "1"} {
		t.Run(name, func(t *testing.T) {
			s := judgedSettling(t, settlings["a round"])
			s.f.set(t, s.task, "pr_mode", "ready", "auto_review", reviews)
			wt := gitRepo{t, s.f.worktree()}
			gather := func(returns func([]worker.Evidence) []worker.Evidence) func() string {
				return func() string { return gathers(returns(checked(wt.git("rev-parse", "HEAD"))))() }
			}
			s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task), replies(returning(verdict(true))), gather(oneFailed),
				func() string {
					wt.commit("fix the check", "b.go", "package a\n")
					return returning(worker.Fixed{Head: worker.Commit(wt.git("rev-parse", "HEAD")), Summary: "Fixed it."})
				}, gather(allHeld)))
			wantSteps(t, s.task, "merging-base 1", "resolving", "judging-resolution", "gathering-evidence", "fixing-evidence", "gathering-evidence", "reviewing")
		})
	}
}

// Which resolutions are judged is read from the branch and the records, whatever crew
// said stopped it.
func TestWhichResolutionsAreJudged(t *testing.T) {
	t.Parallel()
	noConflict := func(t *testing.T, f testCrew) {
		f.pushFromElsewhere(t, parentBranch, "other.go", "package a // the parent's third\n")
		gitRepo{t, f.worktree()}.write("sort.go", "package a // sorts both ways\n")
	}
	for name, c := range map[string]struct {
		at      worker.BaseChecked
		reviews []testReview
		stops   func(t *testing.T, f testCrew) // what stops crew's own rebase
		first   []string                       // git's arguments, before the call rebases
		next    string                         // the step after the call's
	}{
		"no conflict, and it committed changes that were left": {at: worker.Exhaling{}, reviews: []testReview{aReview}, stops: noConflict,
			first: []string{"commit", "-qam", "Sort both ways"}, next: "judging-resolution"},
		"no conflict, and it added nothing": {at: worker.Exhaling{}, reviews: []testReview{aReview}, stops: noConflict,
			first: []string{"reset", "-q", "--hard"}, next: "exhaling"},
		"a review comes next":           {at: worker.Reviewing{Review: 2}, reviews: []testReview{aReview}, stops: conflictingParent, next: "reviewing"},
		"no review has read the branch": {at: worker.Exhaling{}, stops: conflictingParent, next: "exhaling"},
		"the only review's Claude reviewer didn't report": {at: worker.Exhaling{}, reviews: []testReview{{at: aReview.at, failed: []string{reviewerClaude}}},
			stops: conflictingParent, next: "exhaling"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := baseCheckedTask(t, true)
			recordReviews(t, task, c.reviews...)
			c.stops(t, f)
			f.enter(t, task, c.at)
			f.driveTurns(t, task, takingTurns(t, func() string {
				if c.first != nil {
					gitRepo{t, f.worktree()}.git(c.first...)
				}
				return f.settles(t, task)()
			}))
			wantSteps(t, task, "resolving", c.next)
		})
	}
}

// The judge is told all that settling the conflict changed, however many commits it
// took, and nothing else of the branch. SINCE is the base's commit, WAS the
// branch's before, and START the one the task's own work started from.
func TestResolutionToldHoldsAllThatSettlingChanged(t *testing.T) {
	t.Parallel()
	aMerge := func(t *testing.T) (testCrew, Task) {
		f, task, _, _ := roundsConflict(t)
		return f, task
	}
	rebaseOn := func(stops func(t *testing.T, f testCrew)) func(t *testing.T) (testCrew, Task) {
		return func(t *testing.T) (testCrew, Task) {
			f, task, _, _ := stackedConflict(t, stops)
			return f, task
		}
	}
	// conflict is what the judge is told of a conflict in file, with diff the lines
	// that differ from what git left there.
	conflict := func(file, diff string) string {
		return "The files in conflict, and what git said of them:\n\n<git>\n" + file + "\n\nAuto-merging " + file +
			"\nCONFLICT (add/add): Merge conflict in " + file + "\n</git>\n\nWhat settling it changed from there:\n\n<diff>" + diff + "\n</diff>"
	}
	const merged = `
diff --git a/a.go b/a.go
--- a/a.go
+++ b/a.go
@@ -1,6 +1 @@
-<<<<<<< SINCE
-package a // the base pages its own way
-||||||| START
-=======
-package a
->>>>>>> WAS
+package a // pages both ways`
	const rebased = `
diff --git a/page.go b/page.go
--- a/page.go
+++ b/page.go
@@ -1,6 +1 @@
-<<<<<<< SINCE
-package a // the parent pages its own way
-||||||| START
-=======
 package a // pages
->>>>>>> WAS`
	const fixed = `
diff --git a/fix.go b/fix.go
new file mode 100644
--- /dev/null
+++ b/fix.go
@@ -0,0 +1 @@
+package a // neither side's`
	settle := func(wt gitRepo, c worker.Conflict) { wt.settle(c) }
	andMore := func(wt gitRepo, c worker.Conflict) {
		wt.settle(c)
		wt.commit("Make the checks pass", "fix.go", "package a // neither side's\n")
	}
	for name, c := range map[string]struct {
		ready  func(t *testing.T) (testCrew, Task)
		settle func(wt gitRepo, c worker.Conflict)
		want   string
	}{
		"a merge":                     {aMerge, settle, conflict("a.go", merged)},
		"a merge and a commit after":  {aMerge, andMore, conflict("a.go", merged+fixed)},
		"a rebase":                    {rebaseOn(conflictingParent), settle, conflict("page.go", rebased)},
		"a rebase and a commit after": {rebaseOn(conflictingParent), andMore, conflict("page.go", fixed+rebased)},
		"a rebase that dropped a merge's change": {rebaseOn(func(t *testing.T, f testCrew) {
			f.changeInAMerge(t)
			parentRebased(t, f)
		}), settle, "git put the two sides together with no conflict.\n\nWhat settling it changed from there:\n\n<diff>" + `
diff --git a/merged.go b/merged.go
deleted file mode 100644
--- a/merged.go
+++ /dev/null
@@ -1 +0,0 @@
-package a // made in the merge
</diff>`},
	} {
		t.Run(name, func(t *testing.T) {
			f, task := c.ready(t)
			wt, settles := gitRepo{t, f.worktree()}, f.toSettle(t, task)
			c.settle(wt, settles)
			judging := worker.JudgingResolution{Conflict: settles, Then: worker.HandingOver{}}
			told, err := resolutionTold(f.enter(t, task, judging), judging)
			if err != nil {
				t.Fatal(err)
			}
			told = regexp.MustCompile(`(?m)^index .*\n`).ReplaceAllString(told, "")
			told = regexp.MustCompile(`(?m)^(-\|{7}) .*$`).ReplaceAllString(told, "$1 START")
			told = strings.NewReplacer(string(settles.Onto), "SINCE", string(settles.Was), "WAS").Replace(told)
			want := "The base's side is at `SINCE`, and the task's side at `WAS`.\n\n" + c.want
			if told != want {
				t.Errorf("the judge is told\n%s\nwant\n%s", told, want)
			}
		})
	}
}

// The judge's call is given the resolution, with what each of the calls that settled it
// changed.
func TestTheJudgeIsGivenWhatEveryCallSettled(t *testing.T) {
	t.Parallel()
	f, task, wt, settles := roundsConflict(t)
	recordReviews(t, task, aReview)
	a := watched(t)
	a.starting = func(agent.Spec) error {
		switch len(a.started) {
		case 0:
			wt.settle(settles)
			a.Then(agenttest.Exits())
		case 1:
			head := wt.commit("Make the checks pass", "fix.go", "package a // neither side's\n")
			a.Then(agenttest.Returns(returning(worker.Resolved{Head: worker.Commit(head)})))
		default:
			a.Then(agenttest.EndsWith(limitOver))
		}
		return nil
	}
	calls := f.driveTurns(t, task, a)
	prompt := calls[len(calls)-1].Prompt
	for _, line := range []string{"+package a // pages both ways", "+package a // neither side's"} {
		if !strings.Contains(prompt, "\n"+line+"\n") {
			t.Errorf("the judge's prompt is\n%s\nwant it to hold the line %q", prompt, line)
		}
	}
}

// A verdict says all that the PR is told, or it's refused.
func TestCheckJudged(t *testing.T) {
	for name, c := range map[string]struct {
		returns worker.ResolutionJudged
		whys    []string
	}{
		"all of it": {verdict(true), nil},
		"nothing": {worker.ResolutionJudged{Conflicts: " ", Settled: "\n"}, []string{
			"it doesn't say what conflicted (conflicts)",
			"it doesn't say how the conflict was settled (settled)",
			"it doesn't say why the resolution does or doesn't need a review (why)"}},
		"more than a comment holds": {worker.ResolutionJudged{Conflicts: strings.Repeat("a", 32000), Settled: strings.Repeat("b", 768), Why: "c"},
			[]string{"its conflicts, settled and why are 32769 characters long together, and crew takes 32768"}},
	} {
		t.Run(name, func(t *testing.T) { wantRefusal(t, checkJudged(driver{}, nil, c.returns), c.whys...) })
	}
}

// A refused verdict says nothing on the PR. The next call is told why, and its own
// verdict stands.
func TestARefusedVerdictIsJudgedAgain(t *testing.T) {
	t.Parallel()
	s := judgedSettling(t, settlings["a round"])
	incomplete := verdict(false)
	incomplete.Why = ""
	calls := s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task), replies(returning(incomplete)), replies(returning(verdict(true)))))
	if why := "it doesn't say why the resolution does or doesn't need a review (why)"; !strings.Contains(calls[2].Prompt, why) {
		t.Errorf("the next call is told\n%s\nwant %q in it", calls[2].Prompt, why)
	}
	s.f.wantVerdicts(t, needsReview)
}

// Wherever crew is killed once the judge has returned, the next driver carries on: the
// judge isn't called again, and the PR has its verdict once.
func TestAVerdictIsPostedOnceAfterAStop(t *testing.T) {
	for _, landed := range []bool{false, true} {
		for nth, stopped := 1, true; stopped; nth++ {
			t.Run(fmt.Sprintf("at write %d, landed: %t", nth, landed), func(t *testing.T) {
				s := judgedSettling(t, settlings["a round"])
				pushes := countPushes(t, s.f)
				returned := false
				a := takingTurns(t, s.f.settles(t, s.task), func() string {
					returned = true
					return returning(verdict(false))
				})
				writes := 0
				k := s.f.killWhen(t, func(string) bool {
					if returned && len(a.started) == 2 { // up to the next step's call
						writes++
					}
					return writes == nth
				}, landed)
				err := s.f.drive(s.task, a, stepPrompt)
				if stopped = k.dead; stopped {
					k.clear()
					s.f.driveTurns(t, s.task, a)
				} else if err != nil {
					t.Fatal(err)
				}
				s.wantCarriedOn(t, pushes())
				s.f.wantVerdicts(t, noReview)
				if judged := endsOf(t, s.task, worker.JudgingResolution{}); len(judged) != 1 {
					t.Errorf("the judge's calls ended %+v, want one", judged)
				}
			})
		}
	}
}

// While crew can't put a verdict on the PR, the task waits, with the reason in
// drive.log. Once it can, the verdict is there with no second call.
func TestAVerdictWaitsForThePR(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		// stops keeps crew from posting, from before the conflict is settled or while the
		// judge reads.
		stops  func(t *testing.T, f testCrew) (mends func())
		before bool
		why    string
	}{
		"origin and GitHub are out of reach": {func(t *testing.T, f testCrew) func() { return f.goAway(t) }, false, "origin"},
		"origin refuses the push":            {func(t *testing.T, f testCrew) func() { return f.refusePushes(t) }, true, "pushes are paused"},
		"GitHub is out of reach": {func(_ *testing.T, f testCrew) func() {
			f.fakes.change(func() { f.fakes.gh.Down = true })
			return func() { f.fakes.change(func() { f.fakes.gh.Down = false }) }
		}, false, "error connecting to api.github.com"},
		"the PR's conversation is locked": {func(_ *testing.T, f testCrew) func() {
			f.fakes.gh.Refuses = func(string) string { return "gh: Unable to create comment because issue is locked. (HTTP 403)" }
			return func() { f.fakes.gh.Refuses = nil }
		}, false, "the PR's conversation is locked. Unlock it"},
	} {
		t.Run(name, func(t *testing.T) {
			s := judgedSettling(t, settlings["a round"])
			var mends func()
			stop := func(now bool) {
				if now {
					mends = c.stops(t, s.f)
				}
			}
			a := takingTurns(t, func() string {
				stop(c.before)
				return s.f.settles(t, s.task)()
			}, func() string {
				stop(!c.before)
				return returning(verdict(false))
			})
			s.f.driveTurns(t, s.task, a)
			s.f.wantVerdicts(t)
			waitsAt := "judging-resolution"
			if c.before {
				waitsAt = "resolving"
			}
			if at := lastStep(t, s.task); at != waitsAt || !strings.Contains(s.f.driveLog(t), c.why) {
				t.Errorf("the task is at %s, want it to wait at %s, with %q in drive.log:\n%s", at, waitsAt, c.why, s.f.driveLog(t))
			}
			mends()
			s.f.driveTurns(t, s.task, a)
			s.f.wantVerdicts(t, noReview)
			if judged := endsOf(t, s.task, worker.JudgingResolution{}); len(judged) != 1 {
				t.Errorf("the judge's calls ended %+v, want one", judged)
			}
			s.want()
		})
	}
}

// movesOffTheRebase moves the task here from the machine that rebased its branch. This one
// can't get the branch as it was before, at was, since origin has only the rebase.
func (s settling) movesOffTheRebase(t *testing.T, was string) {
	t.Helper()
	s.f.movesHere(t, s.task)
	s.f.forgets(t, was)
}

// forgets has the clone drop what none of its branches hold, commit included.
func (f testCrew) forgets(t *testing.T, commit string) {
	t.Helper()
	clone := gitRepo{t, f.repo}
	clone.git("reflog", "expire", "--expire=now", "--expire-unreachable=now", "--all")
	clone.git("gc", "-q", "--prune=now")
	if gitOK(clone.repo, "cat-file", "-e", commit) {
		t.Fatalf("this machine still has %s", commit)
	}
}

// Once a rebase is on origin, a machine the task moves to can't get the branch as it was
// before, which a judge would need. The task is then reviewed with no verdict.
func TestAResolutionIsReviewedWhereItCantBeJudged(t *testing.T) {
	t.Parallel()
	for name, pushedByHand := range map[string]bool{
		"moved at the judging step":                                   false,
		"moved at the settling step, after a push crew couldn't make": true,
	} {
		t.Run(name, func(t *testing.T) {
			s := judgedSettling(t, settlings["a restack"])
			wt := gitRepo{t, s.f.worktree()}
			was := wt.git("rev-parse", "HEAD")
			accept := func() {}
			if pushedByHand {
				accept = s.f.refusePushes(t)
			}
			s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task)))
			accept()
			wt.git("push", "-q", "--force", "origin", testBranch)
			s.movesOffTheRebase(t, was)

			s.f.driveTurns(t, s.task, takingTurns(t))
			wantSteps(t, s.task, "restacking", "resolving-restack", "judging-resolution", "gathering-evidence")
			wantLastMoves(t, s.task, moveNeedsReview)
		})
	}
}

// When the settled branch was rewritten on origin before the task moved here, nothing can
// bring the commit it was settled at. The task is reviewed rather than left waiting.
func TestAResolutionRewrittenOnOriginIsReviewed(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		ready    func(t *testing.T) settling
		rewrites func(t *testing.T, s settling)
	}{
		"a merge, whose earlier commits are still here": {settlings["a round"], func(t *testing.T, s settling) {
			wt := gitRepo{t, s.f.worktree()}
			wt.amend("b.go", "package a\n")
			wt.git("push", "-q", "--force", "origin", testBranch)
		}},
		"a move, onto a parent rebased since": {func(t *testing.T) settling {
			f, task := baseCheckedTask(t, true)
			conflictingParent(t, f)
			f.enter(t, task, worker.WithUser{})
			return settling{f: f, task: task, at: worker.ResolvingRestack{}}
		}, func(t *testing.T, s settling) {
			parentRebased(t, s.f)
			s.f.moveBranch(t, s.task, "origin/"+parentBranch)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s := judgedSettling(t, c.ready)
			s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task)))
			settled := gitRepo{t, s.f.worktree()}.git("rev-parse", "HEAD")
			c.rewrites(t, s)
			s.f.movesHere(t, s.task)
			s.f.forgets(t, settled)

			s.f.driveTurns(t, s.task, takingTurns(t))
			wantLastMoves(t, s.task, moveNeedsReview)
		})
	}
}

// A resolution origin never took is only on the machine that settled it. Where the task
// moves next, the user is asked before the conflict is settled again. Here origin's
// branch looks settled, since it was updated from the base on GitHub, but it lacks what
// the call made of an edit in the worktree.
func TestAResolutionLostWithItsMachineIsAskedAbout(t *testing.T) {
	t.Parallel()
	s := judgedSettling(t, settlings["a round"])
	wt := gitRepo{t, s.f.worktree()}
	wt.git("fetch", "-q", "origin")
	wt.git("checkout", "-q", "--detach")
	wt.mergeKeepingBoth("origin/main")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	wt.git("checkout", "-q", testBranch)
	wt.write("a.go", "package a // an edit\n")
	accept := s.f.refusePushes(t)
	var settled string
	settles := func() string {
		wt.git("reset", "-q", "--hard", "origin/"+testBranch)
		settled = wt.commit("keep the edit", "edit.go", "package a // an edit\n")
		return returning(worker.Resolved{Head: worker.Commit(settled)})
	}
	a := takingTurns(t, settles, settles, replies(returning(verdict(false))))
	s.f.driveTurns(t, s.task, a)
	s.f.movesHere(t, s.task)
	s.f.forgets(t, settled)

	s.f.driveTurns(t, s.task, a)
	open, err := s.task.OpenQuestions()
	if err != nil || len(open) != 1 || open[0].Question().For != "user" || !strings.Contains(open[0].Question().Text, "settled at "+settled) {
		t.Fatalf("the open questions are %+v, %v, want the user asked about %s; drive.log:\n%s", open, err, settled, s.f.driveLog(t))
	}
	accept()
	answerOpen(t, s.task, "That machine is gone.")
	s.f.driveTurns(t, s.task, a)
	if !strings.Contains(a.started[1].Prompt, "That machine is gone.") {
		t.Errorf("the next call isn't told the answer:\n%s", a.started[1].Prompt)
	}
	s.f.wantVerdicts(t, noReview)
}

// A verdict that waits for GitHub is posted, and crew goes by it, on a machine that
// couldn't have judged the resolution itself.
func TestAKeptVerdictIsPostedWhereItCantBeJudged(t *testing.T) {
	t.Parallel()
	s := judgedSettling(t, settlings["a restack"])
	was := gitRepo{t, s.f.worktree()}.git("rev-parse", "HEAD")
	s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task), func() string {
		s.f.fakes.change(func() { s.f.fakes.gh.Down = true })
		return returning(verdict(false))
	}))
	s.f.wantVerdicts(t)
	s.f.fakes.change(func() { s.f.fakes.gh.Down = false })
	s.movesOffTheRebase(t, was)

	s.f.driveWith(s.task, takingTurns(t)) // up to the hand-over, whose evidence names a commit that's gone too
	s.f.wantVerdicts(t, noReview)
	wantSteps(t, s.task, "restacking", "resolving-restack", "judging-resolution", "handing-over")
}

// While this machine lacks the settled branch itself, and origin is out of reach, crew
// can't tell yet whether it can judge the resolution. It waits, and the resolution is
// judged once origin is back.
func TestAResolutionWaitsForOriginToBeJudged(t *testing.T) {
	t.Parallel()
	s := judgedSettling(t, settlings["a round"])
	wt := gitRepo{t, s.f.worktree()}
	s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task)))
	settled := wt.git("rev-parse", "HEAD")
	wt.git("reset", "-q", "--hard", "HEAD~1") // as if another machine had settled it
	wt.git("update-ref", "-d", "refs/remotes/origin/"+testBranch)
	cutOff(wt)
	s.f.forgets(t, settled)

	a := takingTurns(t, replies(returning(verdict(false))))
	s.f.driveTurns(t, s.task, a)
	if at := lastStep(t, s.task); at != "judging-resolution" || !strings.Contains(s.f.driveLog(t), "judging-resolution waits on origin") {
		t.Errorf("the task is at %s, want it to wait at judging-resolution for the settled branch; drive.log:\n%s", at, s.f.driveLog(t))
	}
	s.f.reconnect(wt)
	s.f.driveTurns(t, s.task, a)
	s.f.wantVerdicts(t, noReview)
	wantSteps(t, s.task, s.steps...)
}

// crew feedback, reading the whole PR again, finds nothing new in a verdict.
func TestFeedbackReadsNoVerdict(t *testing.T) {
	t.Parallel()
	s := judgedSettling(t, settlings["a round"])
	s.f.fakes.gh.Login = "me"
	s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task), replies(returning(verdict(true)))))
	s.f.wantVerdicts(t, needsReview)
	before, err := s.task.ReviewRounds()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmdFeedback(s.f.Crew, []string{testTask, "--since", "1970-01-01T00:00:00Z"}); exitCode(err) != 3 {
		t.Errorf("crew feedback = %v, want exit 3 for nothing new", err)
	}
	if rounds, err := s.task.ReviewRounds(); err != nil || len(rounds) != len(before) {
		t.Errorf("the task has %d rounds after it (%v), want the %d it had", len(rounds), err, len(before))
	}
}

// What a judging call commits, or leaves for the next call to deal with, is reviewed
// though the resolution needs no review, however the call ended. The commit stays on
// the branch, here and on origin. A call that changed nothing owes no review.
func TestAChangeMadeWhileJudgingIsReviewed(t *testing.T) {
	t.Parallel()
	commits := func(_ *testing.T, wt gitRepo) { wt.commit("a fix", "b.go", "package a\n") }
	edits := func(_ *testing.T, wt gitRepo) { wt.write("b.go", "package a\n") }
	nothing := func(*testing.T, gitRepo) {}
	for name, c := range map[string]struct {
		does    func(t *testing.T, wt gitRepo)
		ends    agenttest.Outcome
		dies    bool // its driver dies while it runs
		asked   bool // crew asks the lead about the edits
		changed bool // the branch's own work, by the end
	}{
		"it committed and returned":                {does: commits, ends: agenttest.Returns(returning(verdict(false))), changed: true},
		"it committed and asked a question":        {does: commits, ends: agenttest.Returns(asks), changed: true},
		"it committed and died":                    {does: commits, ends: agenttest.Exits(), changed: true},
		"it committed and met a usage limit":       {does: commits, ends: agenttest.EndsWith(limitOver), changed: true},
		"it left edits and returned":               {does: edits, ends: agenttest.Returns(returning(verdict(false))), asked: true, changed: true},
		"it left edits and died":                   {does: edits, ends: agenttest.Exits(), asked: true, changed: true},
		"it left edits and met a usage limit":      {does: edits, ends: agenttest.EndsWith(limitOver), asked: true, changed: true},
		"it committed, and its driver died":        {does: commits, ends: agenttest.Exits(), dies: true, changed: true},
		"it left edits, and its driver died":       {does: edits, ends: agenttest.Exits(), dies: true, asked: true, changed: true},
		"it changed nothing, and its driver died":  {does: nothing, ends: agenttest.Exits(), dies: true},
		"it changed nothing and died":              {does: nothing, ends: agenttest.Exits()},
		"it changed nothing and met a usage limit": {does: nothing, ends: agenttest.EndsWith(limitOver)},
	} {
		t.Run(name, func(t *testing.T) {
			s := judgedSettling(t, settlings["a round"])
			wt := gitRepo{t, s.f.worktree()}
			settle := s.f.settles(t, s.task)
			resolved := ""
			a := watched(t)
			a.starting = func(spec agent.Spec) error {
				switch n := len(a.started); {
				case n == 0:
					a.Then(agenttest.Returns(settle()))
					resolved = wt.git("rev-parse", "HEAD")
				case n == 1:
					c.does(t, wt)
					a.Then(c.ends)
					if c.dies {
						a.leavesNextCall(func() {})
					}
				case strings.Contains(spec.Prompt, "Commit it."):
					wt.git("add", "-A")
					wt.git("commit", "-qm", "a fix")
					a.Then(agenttest.Returns(returning(verdict(false))))
				case lastStep(t, s.task) == "judging-resolution":
					a.Then(agenttest.Returns(returning(verdict(false))))
				default:
					a.Then(agenttest.EndsWith(limitOver))
				}
				return nil
			}
			if err := s.f.driveUntilDead(s.task, a); err != nil {
				t.Fatal(err)
			}
			// The usage limit, or the driver's death, ended that drive at the step.
			if lastStep(t, s.task) == "judging-resolution" {
				s.f.driveTurns(t, s.task, a)
			}
			if c.asked {
				if left := wt.git("status", "--porcelain"); !strings.Contains(left, "b.go") {
					t.Errorf("the worktree holds %q as crew asks, want the call's edit", left)
				}
				answerOpen(t, s.task, "Commit it.")
				s.f.driveTurns(t, s.task, a)
			}

			move := moveNoReview
			if c.changed {
				move = moveNeedsReview
			}
			s.f.wantVerdicts(t, noReview) // which speaks only of the resolution
			wantLastMoves(t, s.task, move)
			head := wt.git("rev-parse", "HEAD")
			if onOrigin := s.f.originsBranch(t); onOrigin != head || (head != resolved) != c.changed || !holds(wt.repo, "HEAD", resolved) {
				t.Errorf("the branch is at %s here and %s on origin, want both past the resolution, %s: %t", head, onOrigin, resolved, c.changed)
			}
			if left := wt.git("status", "--porcelain"); left != "" {
				t.Errorf("the worktree holds %q, want nothing", left)
			}
		})
	}
}

// Someone may commit while GitHub takes the verdict. That's reviewed too.
func TestAChangeMadeWhileTheVerdictIsPostedIsReviewed(t *testing.T) {
	t.Parallel()
	s := judgedSettling(t, settlings["a round"])
	wt := gitRepo{t, s.f.worktree()}
	s.f.fakes.gh.Posted = func() {
		s.f.fakes.gh.Posted = nil
		wt.commit("a fix", "b.go", "package a\n")
	}
	s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task), replies(returning(verdict(false)))))
	s.f.wantVerdicts(t, noReview)
	wantSteps(t, s.task, "merging-base 1", "resolving", "judging-resolution", "gathering-evidence")
	if head := wt.git("rev-parse", "HEAD"); head != s.f.originsBranch(t) || wt.git("show", "HEAD:b.go") != "package a" {
		t.Errorf("the branch is at %s here and %s on origin, want both at the commit", head, s.f.originsBranch(t))
	}
}

// A commit made just as crew decides that no review is needed is new to the next step.
// Its evidence is gathered for a review, whether that step is GatheringEvidence or a
// hand-over, which refuses the evidence as it was.
func TestAChangeMadeAsTheMoveIsDecidedIsReviewed(t *testing.T) {
	t.Parallel()
	for name, moves := range map[string][]string{
		"a round":   {moveNoReview, moveCommitted},
		"a restack": {moveNoReview, moveRefusedEvidence, moveCommitted},
	} {
		t.Run(name, func(t *testing.T) {
			s := judgedSettling(t, settlings[name])
			s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task)))
			d := driver{Crew: s.f.Crew, task: s.task}
			place, err := d.current()
			if err != nil {
				t.Fatal(err)
			}
			got, err := readingOf(place.step)(json.RawMessage(returning(verdict(false))))
			if err != nil {
				t.Fatal(err)
			}
			err = d.leave(place.step, nil, nil, func(string) (stepMove, []Payload, error) {
				move, results, err := got.next(d)
				gitRepo{t, s.f.worktree()}.commit("a fix", "b.go", "package a\n")
				return move, results, err
			})
			if err != nil {
				t.Fatal(err)
			}
			s.f.driveTurns(t, s.task, takingTurns(t))
			wantLastMoves(t, s.task, moves...)
		})
	}
}

// A judging call on another host may have pushed a commit that no record here tells of.
// What origin's branch gained is reviewed.
func TestAChangeFromAJudgeOnAnotherHostIsReviewed(t *testing.T) {
	t.Parallel()
	s := judgedSettling(t, settlings["a round"])
	wt := gitRepo{t, s.f.worktree()}
	s.f.driveTurns(t, s.task, takingTurns(t, s.f.settles(t, s.task)))
	judging := cameToStep(recordsAfter(t, s.task, 0))
	add(t, s.task, Record{Payload: &Called{Step: judging.ID, Model: agent.Light, Session: "theirs", Fresh: true, Host: "elsewhere", Head: wt.git("rev-parse", "HEAD")}})
	s.f.pushFromElsewhere(t, testBranch, "b.go", "package a\n")

	s.f.driveTurns(t, s.task, takingTurns(t, replies(returning(verdict(false)))))
	s.f.wantVerdicts(t, noReview)
	wantSteps(t, s.task, "merging-base 1", "resolving", "judging-resolution", "gathering-evidence")
	if head := wt.git("rev-parse", "HEAD"); head != s.f.originsBranch(t) || wt.git("show", "HEAD:b.go") != "package a" {
		t.Errorf("the branch is at %s here and %s on origin, want both at the other host's commit", head, s.f.originsBranch(t))
	}
}
