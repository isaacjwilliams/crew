package main

import "testing"

// Evidence counts for the work its check ran on, and for each work crew has kept
// it for. Its check has to run again only when crew's newest judging of it was for
// the work the branch has now.
func TestTheWorkEvidenceCountsFor(t *testing.T) {
	t.Parallel()
	const ranOn, later, latest = 0, 1, 2 // the branch's commits, each with other work
	type judging struct {
		on   int
		kept bool
	}
	for name, c := range map[string]struct {
		judgings []judging
		now      int
		holds    bool
		rerun    bool
	}{
		"the work its check ran on":              {nil, ranOn, true, false},
		"other work":                             {nil, later, false, false},
		"work it was kept for":                   {[]judging{{later, true}}, later, true, false},
		"work after what it was kept for":        {[]judging{{later, true}}, latest, false, false},
		"work it was kept for, other work since": {[]judging{{later, true}, {latest, false}}, later, true, false},
		"work its check is to run on":            {[]judging{{later, false}}, later, false, true},
		"work after what its check was to run on": {
			[]judging{{later, false}}, latest, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			f, task, sha := prTask(t)
			wt := gitRepo{t, f.worktree()}
			commits := []string{sha, wt.commit("more work", "b.go", "package a\n"), wt.commit("yet more", "c.go", "package a\n")}
			evidence := add(t, task, Record{Payload: &CriterionEvidence{Criterion: 1, Commit: sha, Ran: true, Shows: "ok"}})
			for _, j := range c.judgings {
				add(t, task, Record{Payload: &EvidenceJudged{Commit: commits[j.on], Verdicts: []EvidenceVerdict{
					{Criterion: 1, Wording: "It pages.", Evidence: evidence.ID, Kept: j.kept, Reason: "b.go may matter."}}}})
			}
			now, err := workIn(task, wt.repo, commits[c.now])
			if err != nil {
				t.Fatal(err)
			}
			standing := newEvidenceStanding(task, wt.repo, recordsAfter(t, task, 0))
			if holds, err := standing.holdsFor(evidence, now); holds != c.holds || err != nil {
				t.Errorf("holdsFor = %v, %v, want %v", holds, err, c.holds)
			}
			why, rerun := standing.whyRerun(evidence, now)
			if rerun != c.rerun || rerun && why != "b.go may matter." {
				t.Errorf("whyRerun = %q, %v, want %v, with the judge's reason", why, rerun, c.rerun)
			}
		})
	}
}

func TestFlawInEvidence(t *testing.T) {
	overrule := []Record{{ID: "bbbbbbbb", Payload: &EvidenceOverruled{Evidence: "aaaaaaaa"}}}
	for name, c := range map[string]struct {
		evidence  CriterionEvidence
		userCheck bool
		records   []Record
		want      flaw
	}{
		"its check held":                  {CriterionEvidence{Ran: true}, false, nil, ""},
		"its check didn't run":            {CriterionEvidence{}, false, nil, flawNotRun},
		"a user check that didn't run":    {CriterionEvidence{}, true, nil, ""},
		"its check failed":                {CriterionEvidence{Ran: true, Failed: true}, false, nil, flawFailed},
		"the user had its check rerun":    {CriterionEvidence{Ran: true}, false, overrule, flawOverruled},
		"the user had a user check rerun": {CriterionEvidence{}, true, overrule, flawOverruled},
	} {
		t.Run(name, func(t *testing.T) {
			if got := flawIn(Record{ID: "aaaaaaaa", Payload: &c.evidence}, c.userCheck, c.records); got != c.want {
				t.Errorf("flawIn = %q, want %q", got, c.want)
			}
		})
	}
}
