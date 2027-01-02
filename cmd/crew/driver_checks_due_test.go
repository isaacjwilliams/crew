package main

import (
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/agent"
	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// evidenceOn is evidence for gatheringTask's criteria that a call gathered on
// commit, the third's check run too, as if it weren't the user's.
func evidenceOn(commit string) []worker.Evidence {
	evidence := checked(commit)
	evidence[2].Ran, evidence[2].Shows = true, "Opened the list: it looks right."
	return evidence
}

// changedSinceEvidence is gatheringTask with evidence for each criterion, as a
// gathering call recorded it on the commit then, and a later commit, now, on its
// branch and on origin.
func changedSinceEvidence(t *testing.T, evidence func(commit string) []worker.Evidence) (f testCrew, task Task, then, now string) {
	t.Helper()
	f, task, wt := gatheringTask(t)
	then = wt.git("rev-parse", "HEAD")
	for _, e := range recorded(evidence(then)) {
		add(t, task, Record{Payload: &e})
	}
	now = wt.commit("Reword the guide", "guide.md", "Pages.\n")
	wt.git("push", "-q", "origin", "HEAD:"+testBranch)
	// The task comes to the step with the change made, as from Answering.
	f.moves(t, task, "Answered", worker.HandingOver{})
	f.moves(t, task, moveRefusedEvidence, worker.GatheringEvidence{})
	f.unlock()
	return f, task, then, now
}

// judging has claude judge evidence: says maps a criterion's first words to what
// claude writes about it. Any other criterion's check runs again.
func (f testCrew) judging(says map[string]string) {
	f.fakes.claude.StreamAnswers = func(prompt string) string {
		_, criterion, _ := strings.Cut(prompt, "# The criterion\n\n")
		words, _, _ := strings.Cut(criterion, "\n")
		if said, ok := says[words]; ok {
			return said
		}
		return judgement("RERUN", "It may have changed.")
	}
}

var skipped = judgement("SKIP", "It only rewords the guide.")

// After a change, only the checks it could affect run again. The call is told
// which those are and why, and one crew refuses doesn't have them judged again.
// The hand-over takes the evidence crew kept with the new.
func TestOnlyTheChecksAChangeCouldAffectRunAgain(t *testing.T) {
	t.Parallel()
	f, task, then, now := changedSinceEvidence(t, checked)
	f.judging(map[string]string{"It pages.": skipped})
	before := len(recordsAfter(t, task, 0))
	evidence := checked(now)[1:]

	calls := f.driveTurns(t, task, takingTurns(t, gathers(evidence[1:]), gathers(evidence)))

	if len(calls) != 2 {
		t.Fatalf("crew made %d calls, want one refused and one more", len(calls))
	}
	told := "## The checks to run\n\n" +
		"- Criterion 2, \"It sorts.\". It may have changed.\n" +
		"- Criterion 3, \"User check: it looks right.\". It may have changed.\n\n"
	if !strings.Contains(calls[0].Prompt, told) {
		t.Errorf("the call is told\n%s\nwant it to hold\n%s", calls[0].Prompt, told)
	}
	if why := "it leaves out acceptance criteria 2 of 3"; !strings.Contains(calls[1].Prompt, why) {
		t.Errorf("the next call is told\n%s\nwant it to hold\n%s", calls[1].Prompt, why)
	}
	if n := len(f.fakes.claude.Prints); n != 3 {
		t.Errorf("claude judged %d times, want once for each criterion, the user's check too", n)
	}
	if got, want := evidenceAfter(t, task, before), recorded(evidence); !reflect.DeepEqual(got, want) {
		t.Errorf("crew recorded %+v, want %+v", got, want)
	}
	wantMoves(t, task, moveOpened, "dispatch", "Answered", moveRefusedEvidence, "AllHeldNoPR", "RefusedNoReview")

	f.set(t, task, "auto_review", "no")
	if moved := f.handedOver(t, task); moved.Move != moveHandedOver {
		t.Errorf("the task made the move %s (%s), want %s", moved.Move, moved.Why, moveHandedOver)
	}
	for n, commit := range map[int]string{1: then, 2: now, 3: now} {
		if got := recordedEvidence(recordsAfter(t, task, 0))[n].Evidence().Commit; got != commit {
			t.Errorf("criterion %d's evidence is on %s, want %s", n, got, commit)
		}
	}
}

// The check runs when the judge gives no judgement, and the PR's readers aren't
// shown what went wrong.
func TestACheckRunsWhenItsEvidenceCantBeJudged(t *testing.T) {
	t.Parallel()
	f, task, _, now := changedSinceEvidence(t, evidenceOn)
	f.judging(map[string]string{"It pages.": turnEnds("I can't tell."), "It sorts.": skipped, "User check: it looks right.": skipped})
	before := recordedEvidence(recordsAfter(t, task, 0))
	f.driveTurns(t, task, takingTurns(t, gathers(checked(now)[:1])))

	const skip = "It only rewords the guide."
	want := EvidenceJudged{Commit: now, Verdicts: []EvidenceVerdict{
		{Criterion: 1, Wording: "It pages.", Reason: "Whether the change affects it couldn't be judged."},
		{Criterion: 2, Wording: "It sorts.", Kept: true, Reason: skip},
		{Criterion: 3, Wording: "User check: it looks right.", Kept: true, Reason: skip},
	}}
	for i := range want.Verdicts {
		want.Verdicts[i].Evidence = before[i+1].ID
	}
	judged := slices.DeleteFunc(recordsAfter(t, task, 0), func(r Record) bool { return r.EvidenceJudged() == nil })
	if len(judged) != 1 || !reflect.DeepEqual(*judged[0].EvidenceJudged(), want) {
		t.Errorf("crew recorded %+v, want one judging, %+v", judged, want)
	}
	if log := f.driveLog(t); !strings.Contains(log, agent.ErrNoResult.Error()) {
		t.Errorf("drive.log doesn't say what went wrong:\n%s", log)
	}
}

// withNoCheckDue is gatheringTask with evidence for each criterion on the work its
// branch has now.
func withNoCheckDue(t *testing.T) (testCrew, Task, gitRepo) {
	t.Helper()
	f, task, wt := gatheringTask(t)
	for _, e := range recorded(checked(wt.git("rev-parse", "HEAD"))) {
		add(t, task, Record{Payload: &e})
	}
	f.unlock()
	return f, task, wt
}

// Edits in the worktree come to the lead before the task goes on, even when all its
// evidence is current. So they come to a call, whose return crew refuses for them.
func TestEditsAreAskedAboutWhenNoCheckIsDue(t *testing.T) {
	t.Parallel()
	f, task, wt := withNoCheckDue(t)
	wt.write("b.go", "package a // someone's edit\n")

	calls := f.driveTurns(t, task, takingTurns(t, gathers([]worker.Evidence{})))

	open, err := task.OpenQuestions()
	why := "the worktree has uncommitted changes"
	if len(calls) != 1 || err != nil || len(open) != 1 || open[0].Question().Kind != QuestionEdits || !strings.HasSuffix(open[0].Question().Text, why) {
		t.Errorf("crew made %d calls, and its open questions are %+v, %v, want one call, then a question about the edits", len(calls), open, err)
	}
	wantMoves(t, task, moveOpened, "dispatch", "Asked")
}

// A call that leaves the worktree on another branch is followed by one that puts it
// back, even when no check is due. The task doesn't go on from another branch.
func TestTheWorktreeGoesBackToItsBranchWhenNoCheckIsDue(t *testing.T) {
	t.Parallel()
	f, task, wt := withNoCheckDue(t)
	wt.write("b.go", "package a // someone's edit\n")

	calls := f.driveTurns(t, task, takingTurns(t, func() string {
		wt.git("reset", "-q", "--hard")
		wt.git("switch", "-q", "-c", "elsewhere")
		return gathers([]worker.Evidence{})()
	}, func() string {
		wt.git("switch", "-q", testBranch)
		return gathers([]worker.Evidence{})()
	}))

	if why := "the worktree isn't on the task's branch"; len(calls) != 2 || !strings.Contains(calls[1].Prompt, why) {
		t.Errorf("crew made the calls %+v, want a second told that %s", calls, why)
	}
}

// The answer to a question the step asked reaches a call, which may have a check
// to run for it, even when no check is due.
func TestAnAnswerReachesACallWhenNoCheckIsDue(t *testing.T) {
	t.Parallel()
	f, task, _ := withNoCheckDue(t)
	f.asksAndIsAnswered(t, task, worker.GatheringEvidence{}, "Is the list slow enough to time?", "Yes, time it.")
	f.unlock()

	calls := f.driveTurns(t, task, takingTurns(t, gathers([]worker.Evidence{})))

	if len(calls) == 0 || !strings.Contains(calls[0].Prompt, "Yes, time it.") {
		t.Errorf("crew made the calls %+v, want the first told the answer", calls)
	}
}

// A stop, or the task's end, ends the judging that runs, with nothing recorded of it.
func TestAStopEndsTheJudging(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		while func(t *testing.T, f testCrew, task Task) (reply func() string)
		reply func(Task) string
		move  string
	}{
		"the user stops the task": {func(t *testing.T, f testCrew, task Task) func() string {
			return f.orders(t, task, doStop)
		}, func(task Task) string { return stoppedAt(task, worker.GatheringEvidence{}) }, moveStop},
		"the user ends the task": {func(t *testing.T, _ testCrew, task Task) func() string {
			end(t, task, Merged)
			return func() string { return "" }
		}, func(Task) string { return "" }, "Merged"},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _, _ := changedSinceEvidence(t, evidenceOn)
			f.fakes.hang("claude") // so only a kill ends the judge's calls
			var once sync.Once
			var reply func() string
			f.fakes.claude.OnStreamWait = func() { once.Do(func() { reply = c.while(t, f, task) }) }
			a := watched(t)
			if err := f.driveWith(task, a); err != nil || len(a.started) != 0 {
				t.Errorf("the driver says %v after %d calls of its own, want none", err, len(a.started))
			}
			wantSaid(t, reply(), c.reply(task))
			for _, r := range recordsAfter(t, task, 0) {
				if r.EvidenceJudged() != nil {
					t.Errorf("crew recorded %+v, want no judging", r.EvidenceJudged())
				}
			}
			wantMoves(t, task, moveOpened, "dispatch", "Answered", moveRefusedEvidence, c.move)
		})
	}
}

// Which checks are due, and which of those the judge can't be asked about.
func TestChecksDue(t *testing.T) {
	t.Parallel()
	const judge = "" // the judge can say
	evidenceWith := func(change func(e *CriterionEvidence)) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, f testCrew, task Task) {
			e := *recordedEvidence(recordsAfter(t, task, 0))[1].Evidence()
			change(&e)
			add(t, task, Record{Payload: &e})
		}
	}
	for name, c := range map[string]struct {
		but  func(*testing.T, testCrew, Task) // to criterion 1's evidence
		want string                           // why criterion 1's check runs
	}{
		"evidence from before the change": {nil, judge},
		"evidence with a flaw":            {evidenceWith(func(e *CriterionEvidence) { e.Failed = true }), string(flawFailed)},
		"it's for other words":            {evidenceWith(func(e *CriterionEvidence) { e.Wording = "It scrolls." }), "The criterion's words may have changed since its evidence."},
		"its commit is gone":              {evidenceWith(func(e *CriterionEvidence) { e.Commit = strings.Repeat("a", 40) }), "The commit its evidence is from can't be compared with the branch."},
		"there's no PR to say it on": {func(t *testing.T, f testCrew, task Task) {
			f.set(t, task, "pr", "", "pr_mode", "none")
		}, "There's no PR to say on that its evidence is from an earlier commit."},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _, _ := changedSinceEvidence(t, evidenceOn)
			if c.but != nil {
				c.but(t, f, task)
				f.unlock()
			}
			due, err := checksDue(f.projectOf(t, task), task, recordsAfter(t, task, 0))
			if err != nil {
				t.Fatal(err)
			}
			if len(due) != 3 || due[0].criterion != 1 || due[0].why != c.want {
				t.Errorf("the checks due are %+v, want all three, the first since %q", due, c.want)
			}
		})
	}
	t.Run("one with no evidence, and the others' on the branch's work", func(t *testing.T) {
		f, task, sha := prTask(t)
		for _, e := range recorded(checked(sha)[1:]) {
			add(t, task, Record{Payload: &e})
		}
		if err := cmdUserCheck(f.Crew, []string{testTask, "3", "Only the user can judge the look."}); err != nil {
			t.Fatal(err)
		}
		due, err := checksDue(f.projectOf(t, task), task, recordsAfter(t, task, 0))
		if want := []dueCheck{{criterion: 1, words: "It pages.", why: "It has no evidence yet."}}; err != nil || !reflect.DeepEqual(due, want) {
			t.Errorf("the checks due are %+v, %v, want %+v", due, err, want)
		}
	})
}

// A call can come to the step for the answer to a question, with no check due.
func TestNoCheckIsAskedForWhenNoneIsDue(t *testing.T) {
	f, task, sha := prTask(t)
	for _, e := range recorded(evidenceOn(sha)) {
		add(t, task, Record{Payload: &e})
	}
	if told, err := checksDueTold(f.projectOf(t, task), task); !strings.HasPrefix(told, "None: ") || err != nil {
		t.Errorf("the call is told %q, %v, want that no check is due", told, err)
	}
	if err := checkGathered(driver{Crew: f.Crew, task: task}, recordsAfter(t, task, 0), worker.Gathered{}); err != nil {
		t.Errorf("crew refuses a return without evidence: %v", err)
	}
}

// The user can have a kept check run again with a comment on the PR. It runs
// before the next hand-over, and its new evidence takes the kept one's place.
func TestAUsersCommentHasAKeptCheckRunAgain(t *testing.T) {
	t.Parallel()
	f, task, then, now := changedSinceEvidence(t, evidenceOn)
	f.set(t, task, "auto_review", "no")
	f.judging(map[string]string{"It pages.": skipped, "It sorts.": skipped, "User check: it looks right.": skipped})
	if err := task.InsertBefore("## Log", roundsHeading+"\n"); err != nil {
		t.Fatal(err)
	}
	f.driveTurns(t, task, takingTurns(t)) // every check is kept, so no call is made
	commented(t, task, 1, convo("5", "I don't trust criterion 1's evidence. Run it again."))
	before := recordedEvidence(recordsAfter(t, task, 0))[1].Evidence()

	calls := f.driveTurns(t, task, takingTurns(t, func() string {
		return returning(worker.Answered{Replies: repliesTo("5"), CheckAgain: []int{1}})
	}, gathers(checked(now)[:1])))

	if told := "## The checks to run\n\n- Criterion 1, \"It pages.\". The user asked for its check to run again.\n\n"; len(calls) != 2 || !strings.Contains(calls[1].Prompt, told) {
		t.Fatalf("crew made %d calls, want one that answers and one told\n%s", len(calls), told)
	}
	after := recordedEvidence(recordsAfter(t, task, 0))[1].Evidence()
	if before.Commit != then || after.Commit != now {
		t.Errorf("criterion 1's evidence went from %s to %s, want %s to %s", before.Commit, after.Commit, then, now)
	}
	wantMoves(t, task, moveOpened, "dispatch", "Answered", moveRefusedEvidence, "AllHeldNoPR", moveHandedOver,
		"Comments", "Answered", moveRefusedEvidence, "AllHeldNoPR", moveHandedOver)
}
