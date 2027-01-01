package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const (
	toldItsTheLast = "This is the last review the pass may run."
	owesADiagnosis = "it fixes a must fix or should fix for the last review the pass may run, but gives no `diagnosis`: say why review didn't settle, with what the pass's findings have in common, what in the brief or the design led to them, and a way out"
)

// Only the call for the last review its pass may run is told to diagnose why review
// didn't settle. It's given what the pass's reviews found and how each finding was
// settled. A return that fixed a must fix and gives no diagnosis goes back to it.
func TestTheLastReviewsCallSaysWhyReviewDidntSettle(t *testing.T) {
	t.Parallel()
	f, task, wt := unreviewedTask(t, "2")
	f.enter(t, task, worker.OpeningPR{})
	f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
	keepsItsApproach := func() string {
		r := withOutcomes(agrees(SeverityMustFix, OutcomeFixed, inCommits(wt.commit("Fix 1", "fix-1.go", "package a\n"))))
		r.Outcomes[0].Approach = worker.Approach{Decided: "kept", Why: "one caller makes an empty page"}
		return returning(r)
	}
	var fix2 string
	a := takingTurns(t, reports(mustFix), keepsItsApproach,
		reports(worker.ReportedFinding{Title: "It hangs", Severity: "should fix", Place: "a.go:1", Text: "An empty page loops."}),
		func() string {
			fix2 = wt.commit("Fix 2", "fix-2.go", "package a\n")
			return returning(withOutcomes(agrees(SeverityShouldFix, OutcomeFixed, inCommits(fix2))))
		},
		func() string {
			return returning(diagnosed(withOutcomes(agrees(SeverityShouldFix, OutcomeFixed, inCommits(fix2))), whyFor("Fix 2")))
		},
		gathersHere(wt))
	f.drivesToTheUser(t, task, a, "reviewing", "addressing-review", "reviewing", "addressing-review", "addressing-review", "gathering-evidence")

	first, last, again := a.started[1].Prompt, a.started[3].Prompt, a.started[4].Prompt
	if strings.Contains(first, toldItsTheLast) {
		t.Errorf("with a review left, the call was told\n%s\nwant nothing of a last review", first)
	}
	fix1 := wt.shortSHAOf("Fix 1")
	for _, told := range []string{
		toldItsTheLast,
		"It hangs", // the review in hand
		`- finding 1.1, "It crashes", held at must fix. Its outcome: fixed in ` + fix1 + "; approach kept: one caller makes an empty page.",
		"`crew show " + testTask + "` has each finding in full",
	} {
		if !strings.Contains(last, told) {
			t.Errorf("the last review's call was told\n%s\nwant %q in it", last, told)
		}
	}
	if !strings.Contains(again, owesADiagnosis) {
		t.Errorf("after a return with no diagnosis, the call was told\n%s\nwant %q in it", again, owesADiagnosis)
	}
	if body := f.fakes.gh.PRs[0].Body; !strings.Contains(body, diagnosedBy("Fix 2")) {
		t.Errorf("the PR's body is\n%s\nwant the diagnosis whole in it", body)
	}
}

// A return owes a diagnosis only when the pass has no review left and what it fixed needs
// one: a must fix or should fix, at the severity its author holds, fixed in a commit. A fix
// in tests alone needs one only when the Claude reviewer didn't report.
func TestCheckDiagnosis(t *testing.T) {
	t.Parallel()
	fixes := func(severity Severity, h worker.Handling) AutomatedReview {
		return AutomatedReview{Findings: []Finding{{Severity: severity, Outcome: FindingOutcome{Kind: OutcomeFixed, Handling: h}}}}
	}
	inCommit := inCommits("abc1234")
	claudeFailed := fixes(SeverityMustFix, inTests("abc1234"))
	claudeFailed.Failed = []string{reviewerClaude}
	for name, c := range map[string]struct {
		limit   string
		settled AutomatedReview
		gives   string
		owes    bool
	}{
		"a must fix fixed":                    {"1", fixes(SeverityMustFix, inCommit), "", true},
		"a should fix fixed":                  {"1", fixes(SeverityShouldFix, inCommit), "", true},
		"a blank diagnosis":                   {"1", fixes(SeverityMustFix, inCommit), " \n", true},
		"a diagnosis":                         {"1", fixes(SeverityMustFix, inCommit), "Each finding is an empty page.", false},
		"a review left":                       {"2", fixes(SeverityMustFix, inCommit), "", false},
		"only a nitpick fixed":                {"1", fixes(SeverityNitpick, inCommit), "", false},
		"fixed in tests alone":                {"1", fixes(SeverityMustFix, inTests("abc1234")), "", false},
		"in tests alone, but Claude failed":   {"1", claudeFailed, "", true},
		"only the PR's description corrected": {"1", fixes(SeverityMustFix, inDescription), "", false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, _ := addressingTask(t, nil, Finding{Reviewer: reviewerClaude, Severity: SeverityMustFix, Title: "A crash"})
			f.setting(t, "AUTO_REVIEWS="+c.limit)
			err := driver{Crew: f.Crew, task: task}.checkDiagnosis(c.settled, worker.ReviewAddressed{Diagnosis: c.gives})
			if !c.owes {
				if err != nil {
					t.Errorf("crew refused it: %v", err)
				}
				return
			}
			wantRefusal(t, err, owesADiagnosis)
		})
	}
}

// A driver stopped once the diagnosis is on record leaves the next one to carry on from
// there: the review isn't addressed again, and the PR carries the note once.
func TestAStopAfterTheDiagnosisAsksForNoOther(t *testing.T) {
	killedAt := func(text string, landed bool) func(*testing.T, testCrew, func()) {
		return func(t *testing.T, f testCrew, drive func()) {
			k := f.killAt(t, text, landed)
			drive()
			if !k.dead {
				t.Fatalf("crew wasn't killed at %s", text)
			}
			k.clear()
		}
	}
	// Where the note goes matters only to the stops around the hand-over that writes it.
	early := only(crewsWithSummary)
	for where, c := range map[string]struct {
		stop     func(t *testing.T, f testCrew, drive func())
		settings map[string]noteSetting
	}{
		"once the diagnosis is on record":      {killedAt(`"diagnosis":`, true), early},
		"before the move to the evidence":      {killedAt(`"move":"RefusedEvidence"`, false), early},
		"after the move to the evidence":       {killedAt(`"move":"RefusedEvidence"`, true), early},
		"before the move back to handing over": {killedAt(`"move":"AllHeldNoPR"`, false), early},
		"after the move back to handing over":  {killedAt(`"move":"AllHeldNoPR"`, true), early},
		"once the PR has the note":             {killedAt(`"move":"`+moveHandedOver+`"`, false), noteSettings},
		"once the task is handed over":         {killedAt(`"move":"`+moveHandedOver+`"`, true), noteSettings},
	} {
		for setting, s := range c.settings {
			t.Run(where+", "+setting, func(t *testing.T) {
				f, task, wt := unreviewedTask(t, "1")
				f.tells(t, s.settings)
				f.enter(t, task, worker.OpeningPR{})
				f.moves(t, task, moveOpened, worker.Reviewing{Review: 1})
				a := takingTurns(t, reports(mustFix), settlesTheLast(wt, mustFix, "Fix 1"), gathersHere(wt))
				c.stop(t, f, func() { f.driveUntilDead(task, a) })

				if err := f.driveWith(task, a); err != nil {
					t.Fatal(err)
				}
				addressed := slices.DeleteFunc(stepsCalled(t, task), func(step string) bool { return step != "addressing-review" })
				if at := lastStep(t, task); len(addressed) != 1 || at != "with-user" {
					t.Errorf("the review was addressed %d times and the task is at %s, want once, and with the user; drive.log holds\n%s", len(addressed), at, f.driveLog(t))
				}
				s.wantNote(t, f, task, wt, "No automated review has read this commit as it is now. Review 1 was the last one to finish.\n\n- <Fix 1> — [must fix] It crashes"+diagnosedBy("Fix 1"))
			})
		}
	}
}
