package main

import (
	"reflect"
	"slices"
	"strings"
	"testing"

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
	f.moves(t, task, moveRefusedEvidence, worker.GatheringEvidence{})
	f.unlock()
	return f, task, then, now
}

// judging has claude judge evidence: says maps a criterion's first words to the
// answer about it. Any other criterion's check runs again.
func (f testCrew) judging(t *testing.T, says map[string]string) {
	t.Helper()
	answers := map[string]string{}
	for words, said := range says {
		answers[words] = claudeSaying(t, said)
	}
	other := claudeSaying(t, `{"decision": "RERUN", "reason": "It may have changed."}`)
	f.fakes.claude.StreamAnswers = func(prompt string) string {
		_, criterion, _ := strings.Cut(prompt, "# The criterion\n\n")
		words, _, _ := strings.Cut(criterion, "\n")
		if said, ok := answers[words]; ok {
			return said
		}
		return other
	}
}

const skipped = `{"decision": "SKIP", "reason": "It only rewords the guide."}`

// verdictsOf are what crew recorded of each time the task's evidence was judged.
func verdictsOf(t *testing.T, task Task) (judged []EvidenceJudged) {
	t.Helper()
	for _, r := range recordsAfter(t, task, 0) {
		if j := r.EvidenceJudged(); j != nil {
			judged = append(judged, *j)
		}
	}
	return judged
}

// After a change, only the checks it could affect run again. The call is told
// which those are and why, and one crew refuses doesn't have them judged again.
// The hand-over takes the evidence crew kept with the new.
func TestOnlyTheChecksAChangeCouldAffectRunAgain(t *testing.T) {
	f, task, then, now := changedSinceEvidence(t, checked)
	f.judging(t, map[string]string{"It pages.": skipped})
	before := len(recordsAfter(t, task, 0))
	evidence := checked(now)[1:]

	calls := f.driveTurns(t, task, takingTurns(t, gathers(evidence[1:]), gathers(evidence)))

	if len(calls) != 2 {
		t.Fatalf("crew made %d calls, want one refused and one more", len(calls))
	}
	told := "## The checks to run\n\n" +
		"- Criterion 2, \"It sorts.\". It may have changed.\n" +
		"- Criterion 3, \"User check: it looks right.\". Its check is the user's to make, and what it says to try may have changed.\n\n"
	if !strings.Contains(calls[0].Prompt, told) {
		t.Errorf("the call is told\n%s\nwant it to hold\n%s", calls[0].Prompt, told)
	}
	if why := "it leaves out acceptance criteria 2 of 3"; !strings.Contains(calls[1].Prompt, why) {
		t.Errorf("the next call is told\n%s\nwant it to hold\n%s", calls[1].Prompt, why)
	}
	if n := len(f.fakes.claude.Prints); n != 2 {
		t.Errorf("claude judged %d times, want once for each criterion it can judge", n)
	}
	if got, want := evidenceAfter(t, task, before), recorded(evidence); !reflect.DeepEqual(got, want) {
		t.Errorf("crew recorded %+v, want %+v", got, want)
	}
	wantMoves(t, task, moveOpened, "dispatch", moveRefusedEvidence, "AllHeldNoPR", "RefusedNoReview")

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

// With every check's evidence kept there's nothing for a call to do, so the task
// goes on without one.
func TestNoCallIsMadeWhenEveryCheckIsKept(t *testing.T) {
	f, task, _, _ := changedSinceEvidence(t, evidenceOn)
	f.judging(t, map[string]string{"It pages.": skipped, "It sorts.": skipped, "User check: it looks right.": skipped})
	if calls := f.driveTurns(t, task, takingTurns(t)); len(calls) != 0 {
		t.Errorf("crew made %d calls, want none", len(calls))
	}
	wantMoves(t, task, moveOpened, "dispatch", moveRefusedEvidence, "AllHeldNoPR", "RefusedNoReview")
}

// The check runs when the judge gives no judgement, and the PR's readers aren't
// shown what went wrong.
func TestACheckRunsWhenItsEvidenceCantBeJudged(t *testing.T) {
	f, task, _, now := changedSinceEvidence(t, evidenceOn)
	f.judging(t, map[string]string{"It pages.": "I can't tell.", "It sorts.": skipped, "User check: it looks right.": skipped})
	f.driveTurns(t, task, takingTurns(t, gathers(checked(now)[:1])))

	want := []EvidenceVerdict{
		{Criterion: 1, Reason: "Whether the change affects it couldn't be judged."},
		{Criterion: 2, Kept: true, Reason: "It only rewords the guide."},
		{Criterion: 3, Kept: true, Reason: "It only rewords the guide."},
	}
	judged := verdictsOf(t, task)
	if len(judged) != 1 || judged[0].Commit != now {
		t.Fatalf("crew recorded %+v, want one judging, of %s", judged, now)
	}
	got := slices.Clone(judged[0].Verdicts)
	for i := range got {
		got[i].Evidence = ""
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("crew recorded %+v, want %+v", got, want)
	}
	if log := f.driveLog(t); !strings.Contains(log, "I can't tell.") {
		t.Errorf("drive.log doesn't hold the judge's answer:\n%s", log)
	}
}

// Which checks are due, and which of those the judge can't be asked about.
func TestChecksDue(t *testing.T) {
	const judge = "" // the judge can say
	overrules := func(n int) func(*testing.T, testCrew, Task) {
		return func(t *testing.T, f testCrew, task Task) {
			add(t, task, Record{Payload: &EvidenceOverruled{Evidence: recordedEvidence(recordsAfter(t, task, 0))[n].ID}})
		}
	}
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
		"evidence from before the change":     {nil, judge},
		"the user asked for it":               {overrules(1), "The user asked for its check to run again."},
		"it failed":                           {evidenceWith(func(e *CriterionEvidence) { e.Failed = true }), "Its check failed."},
		"it didn't run, and is no user check": {evidenceWith(func(e *CriterionEvidence) { e.Ran = false }), "Its check didn't run."},
		"it's for other words":                {evidenceWith(func(e *CriterionEvidence) { e.Wording = "It scrolls." }), "Its evidence isn't for the criterion as it's worded now."},
		"its commit is gone":                  {evidenceWith(func(e *CriterionEvidence) { e.Commit = strings.Repeat("a", 40) }), "The commit its check ran on can't be compared with the branch."},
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
			due, err := checksDue(task, recordsAfter(t, task, 0))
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
		due, err := checksDue(task, recordsAfter(t, task, 0))
		if want := []dueCheck{{criterion: 1, why: "It has no evidence yet."}}; err != nil || !reflect.DeepEqual(due, want) {
			t.Errorf("the checks due are %+v, %v, want %+v", due, err, want)
		}
	})
}

// The user can have a kept check run again with a comment on the PR. It runs
// before the next hand-over, and its new evidence takes the kept one's place.
func TestAUsersCommentHasAKeptCheckRunAgain(t *testing.T) {
	f, task, then, now := changedSinceEvidence(t, evidenceOn)
	f.set(t, task, "auto_review", "no")
	f.judging(t, map[string]string{"It pages.": skipped, "It sorts.": skipped, "User check: it looks right.": skipped})
	if err := task.InsertBefore("## Log", roundsHeading+"\n"); err != nil {
		t.Fatal(err)
	}
	f.driveTurns(t, task, takingTurns(t))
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
	wantMoves(t, task, moveOpened, "dispatch", moveRefusedEvidence, "AllHeldNoPR", moveHandedOver,
		"Comments", "Answered", moveRefusedEvidence, "AllHeldNoPR", moveHandedOver)
}
