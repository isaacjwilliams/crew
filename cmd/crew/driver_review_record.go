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
// report, and this fails when the range is one crew automated-review would refuse.
func (d driver) recordReview(step worker.Reviewing, reviewed worker.Reviewed) error {
	project, err := d.loadProject(d.task.Project())
	if err != nil {
		return err
	}
	from, fork, head, err := branchRange(project.Repo(), d.task.Branch(), string(reviewed.From), string(reviewed.Fork), string(reviewed.Head))
	if err != nil {
		return err
	}
	return d.ownMoveWith(step, reviewMove(step, reviewed), "", func(add func(Payload) Record) error {
		review := AutomatedReview{Number: 1, From: from, Fork: fork, Head: head, Reviewers: reviewed.Reviewers, Failed: reviewed.Failed,
			CodexRuns: reviewed.CodexRuns, FindingCount: len(reviewed.Findings)}
		records, err := d.task.Records()
		if err != nil {
			return err
		}
		if newest := newestReview(records); newest != nil {
			review.Number = newest.AutomatedReview().Number + 1
			if !newest.whole() {
				// The skill stopped partway through recording it, so it never counted.
				review.Number, review.Replaces = newest.AutomatedReview().Number, newest.ID
			}
		}
		id, reviews, judged := add(&review).ID, wholeReviews(records), recordedReviews(records)
		for i, f := range reviewed.Findings {
			finding := Finding{Review: id, Number: i + 1, Title: oneLine(f.Title), Severity: Severity(f.Severity),
				Reviewer: f.Reviewer, Place: f.Place, Text: f.Text, PreExisting: f.PreExisting}
			if f.Repeats != "" {
				named, err := findingRecord(d.task, reviews, f.Repeats)
				if err != nil {
					return err
				}
				finding = finding.repeating(latestOfDefect(judged, named.ID))
			}
			add(&finding)
		}
		return nil
	})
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

// latestOfDefect is the last finding raised of the defect that the finding named, by
// its ID, is about, since how that one was settled is what stands. When the last
// review to raise it has several matched findings of it, that's the first of them.
// Findings are of one defect when one repeats the other or the author matched them,
// however many steps that takes. A mark the author rejected doesn't count: judged leaves it out.
// reviews go oldest first.
func latestOfDefect(reviews []AutomatedReview, named string) Finding {
	latest := map[string]Finding{} // a finding's ID → the last finding raised of its defect
	for _, review := range reviews {
		for _, f := range review.Findings {
			var superseded []string // the last findings, before f, of the defects it repeats
			for _, one := range f.ofDefect() {
				if last, repeats := latest[one.Repeats]; repeats {
					superseded = append(superseded, last.ID)
				}
				latest[one.ID] = f
			}
			for id, last := range latest {
				if slices.Contains(superseded, last.ID) {
					latest[id] = f
				}
			}
		}
	}
	return latest[named]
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
// told apart, since each has its reviewer's own words. A finding crew finding recorded
// has no words here, since they're only in the task file. The format is the one the
// pr-review skill's step 3 gives, less a withdrawn finding's replies, which no
// record holds: change both.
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
	told := fmt.Sprintf("#### %d. [%s] %s", finding.Number, finding.ReviewerSeverity, finding.Title)
	if finding.Place != "" {
		told += " — `" + finding.Place + "`"
	}
	told += "\n"
	if finding.Text != "" {
		told += "- Finding:\n" + quoted(finding.Text) + "\n"
	}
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
