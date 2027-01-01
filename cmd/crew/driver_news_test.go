package main

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/isaacjwilliams/crew/cmd/crew/agent/agenttest"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// newsOfDoing is the news crew writes while do runs.
func (f testCrew) newsOfDoing(do func()) (texts []string) {
	before := len(f.newsSince(time.Time{}))
	do()
	for _, item := range f.newsSince(time.Time{})[before:] {
		texts = append(texts, item.text)
	}
	return texts
}

func wantNews(t *testing.T, news []string, want ...string) {
	t.Helper()
	if !slices.Equal(news, want) {
		t.Errorf("the news is\n%s\nwant\n%s", strings.Join(news, "\n"), strings.Join(want, "\n"))
	}
}

const handedOverWithPR = testTask + ": handed over (pr-open), " + testPR

// A handed-over task that crew moved to its base with no call has no new work
// to look at, so the news says what moved, and why.
func TestTheNewsOfABaseMoveSaysWhatMoved(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		moves func(t *testing.T, f testCrew, task Task)
		made  []string
		want  string
	}{
		"the branch": {func(t *testing.T, f testCrew, _ Task) { parentGetsCommits(t, f) },
			[]string{moveParentMoved, "Clean", moveHandedOver}, "branch moved onto " + parentBranch + " (it lacked " + parentTask + "'s latest commits)"},
		"the branch, to a base someone gave the task": {func(t *testing.T, f testCrew, task Task) {
			parentSquashMerged(t, f)
			f.otherTask(t, otherBranch)
			f.giveBase(t, task, otherBranch)
		}, []string{moveParentMoved, "Clean", moveHandedOver}, "branch moved onto " + otherBranch + " (it lacked 002-other's latest commits)"},
		"the PR": {func(t *testing.T, f testCrew, task Task) { f.prTargets(t, task, "main") },
			[]string{moveBaseChanged, "Retargeted", moveHandedOver}, "PR retargeted to " + parentBranch + " (PR targets main, not " + parentBranch + ")"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			f.moves(t, task, moveHandedOver, worker.WithUser{})
			c.moves(t, f, task)
			news := f.newsOfDoing(func() { f.followed(t, task, worker.WithUser{}, c.made...) })
			wantNews(t, news, testTask+": "+c.want+", "+task.PR())
		})
	}
}

// The base can move again before crew makes the move. The news says what moved in
// the end and why, which may not be why the task left the user.
func TestTheNewsOfABaseMoveSaysWhereItEnded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		left  func(target string) stepMove // how the task left the user, with its parent at target
		then  func(t *testing.T, f testCrew)
		moves []string
		want  string
	}{
		"the parent merges before the rebase": {
			func(target string) stepMove { return stepMove{moveParentMoved, worker.WithUser{}.ParentMoved(target)} },
			parentSquashMerged, []string{"Clean", moveHandedOver}, "main (" + parentTask + " merged)"},
		"the parent moves before the PR does": {
			func(string) stepMove { return stepMove{moveBaseChanged, worker.WithUser{}.BaseChanged(parentBranch)} },
			parentGetsCommits, []string{"Retargeted", moveHandedOver}, parentBranch + " (it lacked " + parentTask + "'s latest commits)"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := handedOverOnAParent(t)
			left := c.left(f.tipOf(t, parentBranch))
			f.moves(t, task, left.name, left.to)
			c.then(t, f)
			news := f.newsOfDoing(func() { f.followed(t, task, left.to, c.moves...) })
			wantNews(t, news, testTask+": branch moved onto "+c.want+", "+task.PR())
		})
	}
}

// A rebase from before the PR alone moved isn't what moved, whatever its clock said.
func TestTheNewsOfARetargetPassesOverAnEarlierRebase(t *testing.T) {
	t.Parallel()
	f, task, _ := handedOverOnAParent(t)
	parentGetsCommits(t, f)
	f.followed(t, task, worker.WithUser{}, moveParentMoved, "Clean", moveHandedOver)
	dateAhead(t, task, time.Hour, func(_ []Record, r Record) bool { return r.Restack() != nil })
	f.prTargets(t, task, "main")
	news := f.newsOfDoing(func() { f.followed(t, task, worker.WithUser{}, moveBaseChanged, "Retargeted", moveHandedOver) })
	wantNews(t, news, testTask+": PR retargeted to "+parentBranch+" (PR targets main, not "+parentBranch+"), "+task.PR())
}

// When someone else moved the branch to its base first, crew moved nothing, so it's
// told as a hand-over.
func TestABaseMoveCrewDidntMakeIsAHandOver(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	restacking := worker.Restacking{Target: f.tipOf(t, parentBranch)}
	f.moves(t, task, moveHandedOver, worker.WithUser{})
	f.moves(t, task, moveParentMoved, restacking)
	news := f.newsOfDoing(func() { f.followed(t, task, restacking, "Clean", moveHandedOver) })
	wantNews(t, news, testTask+": handed over (pr-open), "+task.PR())
}

// Nor did crew move the branch when it was stopped after its rebase was made, before
// the branch took it, and someone else then moved the branch.
func TestARebaseTheBranchNeverTookIsntNews(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.moves(t, task, moveHandedOver, worker.WithUser{})
	parentGetsCommits(t, f)
	tip := f.tipOf(t, parentBranch)
	restacking := worker.Restacking{Target: tip}
	f.moves(t, task, moveParentMoved, restacking)
	f.killAt(t, `"rebased":{`, true).drive(task)
	wt := gitRepo{t, f.worktree()}
	wt.git("switch", "-q", testBranch)
	wt.git("commit", "-q", "--amend", "-m", "by hand")
	f.moveBranch(t, task, tip)
	news := f.newsOfDoing(func() { f.followed(t, task, restacking, "Clean", moveHandedOver) })
	wantNews(t, news, testTask+": handed over (pr-open), "+task.PR())
}

// The news names the parent crew rebased the task onto, though the parent has
// another branch by the hand-over.
func TestTheNewsOfABaseMoveNamesTheParentOfThen(t *testing.T) {
	f, task, _ := handedOverOnAParent(t)
	f.moves(t, task, moveHandedOver, worker.WithUser{})
	parentGetsCommits(t, f)
	restacking := worker.Restacking{Target: f.tipOf(t, parentBranch)}
	f.moves(t, task, moveParentMoved, restacking)
	f.killAt(t, `"Clean"`, false).drive(task)
	f.set(t, f.parent(), "branch", "agent/renamed")
	news := f.newsOfDoing(func() { f.followed(t, task, restacking, "Clean", moveHandedOver) })
	wantNews(t, news, testTask+": branch moved onto "+parentBranch+" (it lacked "+parentTask+"'s latest commits), "+task.PR())
}

// A move to the base that took a call has work to look at, so it's told as a
// hand-over.
func TestABaseMoveThatTookACallIsAHandOver(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	f.moves(t, task, moveHandedOver, worker.WithUser{})
	f.moves(t, task, moveParentMoved, worker.Restacking{Target: sha})
	returnedCall(t, task, worker.GatheringEvidence{}, worker.Return[worker.Gathered]{Result: &worker.Gathered{Evidence: checked(sha)}})
	wantNews(t, f.newsOfDoing(func() { f.handedOver(t, task) }), handedOverWithPR)
}

// The news of a question says who is to answer it, and what it's about.
func TestTheNewsOfAQuestionSaysWhoAnswersIt(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{}, "goal: 004-dates")
	news := f.newsOfDoing(func() { f.driveWith(task, watched(t, agenttest.Returns(asks))) })
	wantNews(t, news, testTask+": waits on the goal lead (question)")
}

// Through a whole run, from its first step, the hand-over alone is news. A
// task's first says how many findings were declined, and where to read why.
func TestARunsOnlyNewsIsItsHandOver(t *testing.T) {
	t.Parallel()
	f, task, _ := evidenceCrew(t)
	wt := gitRepo{t, task.Worktree()}
	f.enter(t, task, worker.Implementing{})
	if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
		t.Fatal(err)
	}
	news := f.newsOfDoing(func() {
		f.driveTurns(t, task, takingTurns(t,
			func() string {
				return returning(worker.Implemented{Purpose: "paging", Head: wt.commits("change")[0], NoPin: "all new"})
			},
			replies(exhaled(0, 0, "")),
			replies(foundTwo), fixing(wt),
			replies(foundTwo), replies(returning(worker.Addressed{Taken: []worker.Taken{}, Declined: []worker.Declined{{Finding: 1, Why: "It holds."}, {Finding: 2, Why: "It holds."}}})),
			func() string { return gathers(checked(wt.git("rev-parse", "HEAD")))() }))
	})
	wantMoves(t, task, "Implemented", "Exhaled", "Under", "Found", "Addressed", "Found", "AllDeclined", "AllHeldNoPR", moveHandedOver)
	wantNews(t, news, testTask+": handed over (pr-open); findings declined: 1 from the casual observer, 2 from the security review (`crew show "+testTask+"` gives the reasons)")

	later := f.newsOfDoing(func() { f.handedOver(t, task) })
	wantNews(t, later, testTask+": handed over (pr-open)")
}

// A driver stopped as it hands a task over loses no news. Before the move is on
// record, the next driver hands over and tells of it; after, a tick does, with
// no driver. Neither tells it again.
func TestAStopLosesNoNews(t *testing.T) {
	for name, landed := range map[string]bool{"before the move is on record": false, "after the move is on record": true} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := prTask(t)
			f.recordAll(t, task, sha)
			f.enter(t, task, worker.HandingOver{})
			news := f.newsOfDoing(func() {
				t.Cleanup(func() { rename = os.Rename })
				rename = func(old, new string) error {
					b, _ := os.ReadFile(old)
					if new != task.RecordsPath() || !strings.Contains(string(b), `"move":"`+moveHandedOver+`"`) {
						return os.Rename(old, new)
					}
					if landed {
						os.Rename(old, new)
					}
					runtime.Goexit()
					return nil
				}
				f.driveUntilDead(task, watched(t))
				rename = os.Rename
				if early := f.newsSince(time.Time{}); len(early) != 0 {
					t.Fatalf("the stopped driver told %v, want it stopped before", early)
				}
				if !landed {
					if err := f.driveWith(task, watched(t)); err != nil {
						t.Fatal(err)
					}
				}
				f.tick(t)
				f.tick(t)
			})
			wantNews(t, news, handedOverWithPR)
			if owed, _ := filepath.Glob(f.path("news", "owed", "*")); len(owed) != 0 {
				t.Errorf("the news %v is still owed", owed)
			}
		})
	}
}

// A move crew couldn't commit isn't news.
func TestAMoveThatIsntCommittedIsntNews(t *testing.T) {
	f := newTestCrew(t, "git")
	task := f.taskAt(t, worker.Observing{})
	a := watched(t, agenttest.Returns(asks))
	a.during = func() { uncommittable["git refuses the commit"].breaks(t, f) }
	wantNews(t, f.newsOfDoing(func() { f.driveWith(task, a) }))
	if owed, _ := filepath.Glob(f.path("news", "owed", "*")); len(owed) != 0 {
		t.Errorf("the news %v is still owed", owed)
	}
}

// News that can't be written waits for a tick.
func TestNewsThatCantBeWrittenIsToldLater(t *testing.T) {
	f, task, sha := prTask(t)
	f.recordAll(t, task, sha)
	// A directory in the place of the day's file, so the write fails.
	today := f.path("news", time.Now().Format(newsDay)+".log")
	if err := os.MkdirAll(today, 0o755); err != nil {
		t.Fatal(err)
	}
	news := f.newsOfDoing(func() {
		f.handedOver(t, task)
		if err := os.Remove(today); err != nil {
			t.Fatal(err)
		}
		f.tellAllOwedNews()
	})
	wantNews(t, news, handedOverWithPR)
}
