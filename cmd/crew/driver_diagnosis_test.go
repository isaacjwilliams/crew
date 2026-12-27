package main

import (
	"testing"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

const (
	toldItsTheLast = "This is the last review the pass may run."
	owesADiagnosis = "it fixes a must fix or should fix for the last review the pass may run, but gives no `diagnosis`: say why review didn't settle, with what the pass's findings have in common, what in the brief or the design led to them, and a way out"
)

// A return owes a diagnosis only when it fixed a must fix or should fix in a commit, at
// the severity its author holds, and the pass has no review left.
func TestCheckDiagnosis(t *testing.T) {
	fixes := func(severity Severity, h worker.Handling) AutomatedReview {
		return AutomatedReview{Findings: []Finding{{Severity: severity, Outcome: FindingOutcome{Kind: OutcomeFixed, Handling: h}}}}
	}
	inCommit := inCommits("abc1234")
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
