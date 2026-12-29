package main

// What crew records of a review the driver ran, and what the next review reads of
// it.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// recordReview records what the reviewers returned, each finding as its reviewer
// gave it, and in the same commit makes the move from step it leads to. No finding
// has an outcome yet: AddressingReview gives each one. checkReport has passed each
// report, and this fails when branchRange refuses the range.
func (d driver) recordReview(step worker.Reviewing, reviewed worker.Reviewed) error {
	project, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	from, fork, head, err := branchRange(project.Repo(), d.task.Branch(), string(reviewed.From), string(reviewed.Fork), string(reviewed.Head))
	if err != nil {
		return err
	}
	read, err := ownPatches(d.task, from+".."+head)
	if err != nil {
		return err
	}
	return d.ownMoveAt(head, step, reviewMove(step, reviewed), "", func(add func(Payload) Record) error {
		review := AutomatedReview{Number: 1, From: from, Fork: fork, Head: head, Read: read, Reviewers: reviewed.Reviewers, Failed: reviewed.Failed,
			CodexRuns: reviewed.CodexRuns, FindingCount: len(reviewed.Findings)}
		records, err := d.task.Records()
		if err != nil {
			return err
		}
		if newest := newestReview(records); newest != nil {
			review.Number = newest.AutomatedReview().Number + 1
			if !newest.whole() {
				// The driver records a review whole, but an older one may have been
				// recorded only partway. It never counted.
				review.Number, review.Replaces = newest.AutomatedReview().Number, newest.ID
			}
		}
		id, reviews := add(&review).ID, wholeReviews(records)
		for i, f := range reviewed.Findings {
			finding := Finding{Review: id, Number: i + 1, Title: oneLine(f.Title), Severity: Severity(f.Severity),
				Reviewer: f.Reviewer, Place: f.Place, Text: f.Text, PreExisting: f.PreExisting}
			if f.Repeats != "" {
				named, err := findingRecord(d.task, reviews, f.Repeats)
				if err != nil {
					return err
				}
				finding = finding.repeating(latestOfDefect(reviews, named.ID))
			}
			add(&finding)
		}
		return nil
	})
}

// branchRange resolves a review's range and fork point in repo to full commit
// IDs, refusing any it can't resolve, and a range that isn't commits of branch:
// fork comes first, then from, then head, which branch holds, with at least
// one commit from from to head.
func branchRange(repo, branch, from, fork, head string) (fromID, forkID, headID string, err error) {
	ids := map[string]string{}
	for _, rev := range []string{from, fork, head} {
		id, _ := git(repo, "rev-parse", "--verify", "--quiet", rev+"^{commit}")
		if id == "" {
			return "", "", "", fail("crew can't find a commit '%s' in %s", rev, repo)
		}
		ids[rev] = id
	}
	ref := "refs/heads/" + branch
	if !gitOK(repo, "rev-parse", "--verify", "--quiet", ref) {
		return "", "", "", fail("crew can't find the task's branch %s in %s", branch, repo)
	}
	switch {
	case !gitOK(repo, "merge-base", "--is-ancestor", ids[head], ref):
		return "", "", "", fail("%s isn't on %s", head, branch)
	case ids[from] == ids[head]:
		return "", "", "", fail("%s..%s holds no commits", from, head)
	case !gitOK(repo, "merge-base", "--is-ancestor", ids[from], ids[head]):
		return "", "", "", fail("%s doesn't come before %s on %s", from, head, branch)
	case !gitOK(repo, "merge-base", "--is-ancestor", ids[fork], ids[from]):
		return "", "", "", fail("the fork point %s doesn't come before %s on %s", fork, from, branch)
	}
	return ids[from], ids[fork], ids[head], nil
}

// reviewMove is the move a review leads to: to AddressingReview with any finding,
// whatever its severity, and otherwise to the hand-over.
func reviewMove(step worker.Reviewing, reviewed worker.Reviewed) stepMove {
	switch {
	case len(reviewed.Findings) > 0:
		return stepMove{"Found", step.Found(reviewed)}
	case slices.Contains(reviewed.Failed, reviewerClaude):
		return stepMove{"Incomplete", step.Incomplete(reviewed)}
	}
	return stepMove{"Clean", step.Clean(reviewed)}
}

// newestReview is the review in records with the highest number, with its
// findings, or nil when there's none.
func newestReview(records []Record) *recordedReview {
	reviews := reviewRecords(records)
	if len(reviews) == 0 {
		return nil
	}
	return &reviews[len(reviews)-1]
}

// latestOfDefect is the last finding raised of the defect that the finding named, by
// its ID, is of. reviews go oldest first.
func latestOfDefect(reviews []recordedReview, named string) Finding {
	return historyOfDefect(reviews, named).latest()
}

// repeating is the finding f as a repeat of earlier. It's flipped when it's held at
// must fix or should fix after earlier was settled as not a defect.
func (f Finding) repeating(earlier Finding) Finding {
	f.Repeats = earlier.ID
	f.Flipped = f.mustOrShouldFix() && (earlier.Outcome.Kind == OutcomeNotADefect || earlier.Severity == SeverityWithdrawn)
	return f
}

// writeEarlierReviews writes the file of the PR's earlier reviews that the review
// the task entered at p gives its reviewers, and gives its path, or "" when there
// are none.
func (d driver) writeEarlierReviews(p taskPlace) (string, error) {
	text := earlierReviews(p.records)
	if text == "" {
		return "", nil
	}
	if err := os.MkdirAll(d.runsDir(d.task), 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(d.runsDir(d.task), "earlier-reviews-"+p.entry.ID+".md")
	return path, os.WriteFile(path, []byte(text), 0o644)
}

// earlierReviews tells of each whole review in records, oldest first: its findings in
// their reviewers' words, and how each was settled. Findings the author matched are
// told apart, since each has its reviewer's own words. A finding with no reviewer on
// record has no words here, since they're only in the task file.
func earlierReviews(records []Record) string {
	var reviews []string
	for _, r := range wholeReviews(records) {
		review := r.AutomatedReview()
		told := fmt.Sprintf("### Automated review %d\n- Range: `%s..%s` (fork point `%s`)\n", review.Number, review.From, review.Head, review.Fork)
		if len(r.findings) == 0 {
			told += "\nNo findings.\n"
		}
		for _, f := range r.findings {
			told += "\n" + f.forReviewers()
		}
		reviews = append(reviews, told)
	}
	return strings.Join(reviews, "\n")
}

// forReviewers tells a later review's reviewers of the finding and its settlement.
func (f recordedFinding) forReviewers() string {
	finding := f.judged()
	told := f.asRaised()
	told += "- Agreed severity: " + finding.agreed() + "\n"
	if f.outcome == nil {
		told += "- Outcome: none yet\n"
	} else {
		told += "- Outcome: " + finding.Outcome.sentence() + "\n"
	}
	if f.decided != nil {
		told += "- The user decided: " + f.decided.UserDecided().Decision + "\n"
	}
	return told
}

// asRaised tells what the finding's reviewer wrote, whatever its author made of it.
func (f recordedFinding) asRaised() string {
	raised := f.Finding()
	told := fmt.Sprintf("#### %d. [%s] %s", raised.Number, raised.Severity, raised.Title)
	if raised.Place != "" {
		told += " — `" + raised.Place + "`"
	}
	told += "\n"
	if raised.Text != "" {
		told += "- Finding:\n" + quoted(raised.Text) + "\n"
	}
	return told
}
