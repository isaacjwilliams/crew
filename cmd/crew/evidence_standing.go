package main

import "slices"

// evidenceStanding says which commits' work a task's evidence counts for, which
// crew hand-over and the driver both go by. Evidence counts for the commit its
// check ran on, and for each one crew has kept it for since (EvidenceJudged).
type evidenceStanding struct {
	task    Task
	repo    string
	records []Record
	same    map[[2]string]bool // whether a commit holds the work at a tip, for each pair compared
}

func newEvidenceStanding(t Task, repo string, records []Record) evidenceStanding {
	return evidenceStanding{t, repo, records, map[[2]string]bool{}}
}

// holdsFor says whether evidence counts for the work w: one of its commits holds
// that work, wherever each starts.
func (s evidenceStanding) holdsFor(evidence Record, w branchWork) (bool, error) {
	commits := []string{evidence.Evidence().Commit}
	for _, r := range s.records {
		if v, judged := r.EvidenceJudged().verdictOn(evidence.ID); judged && v.Kept {
			commits = append(commits, r.EvidenceJudged().Commit)
		}
	}
	for _, commit := range commits {
		same, err := s.sameWork(commit, w)
		if same || err != nil {
			return same, err
		}
	}
	return false, nil
}

// whyRerun is why the check that gave evidence has to run again for the work w, as
// crew last judged it for that work, or "" when it hasn't or it kept the evidence.
func (s evidenceStanding) whyRerun(evidence Record, w branchWork) string {
	for _, r := range slices.Backward(inOrder(s.records)) {
		v, judged := r.EvidenceJudged().verdictOn(evidence.ID)
		if !judged {
			continue
		}
		if same, err := s.sameWork(r.EvidenceJudged().Commit, w); same && err == nil && !v.Kept {
			return v.Reason
		}
		return ""
	}
	return ""
}

// sameWork says whether commit holds the work w. It remembers each answer, since
// the evidence of several criteria usually names one commit.
func (s evidenceStanding) sameWork(commit string, w branchWork) (bool, error) {
	pair := [2]string{commit, w.tip}
	if same, compared := s.same[pair]; compared {
		return same, nil
	}
	then, err := workIn(s.task, s.repo, commit)
	if err != nil {
		return false, err
	}
	same, err := w.unchangedSince(s.repo, then)
	if err != nil {
		return false, err
	}
	s.same[pair] = same
	return same, nil
}

// A flaw is what rules evidence out whatever work the branch has, as crew says it
// to the PR's readers.
type flaw string

const (
	flawNotRun    flaw = "Its check didn't run." // and it's no user check
	flawFailed    flaw = "Its check failed."
	flawOverruled flaw = "The user asked for its check to run again."
)

// flawIn is evidence's flaw, or "" when it has none.
func flawIn(evidence Record, userCheck bool, records []Record) flaw {
	switch e := evidence.Evidence(); {
	case !e.Ran && !userCheck:
		return flawNotRun
	case e.Failed:
		return flawFailed
	case overruled(records, evidence):
		return flawOverruled
	}
	return ""
}
