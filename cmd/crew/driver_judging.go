package main

// JudgingResolution, the step that reads how a conflict was settled once an automated
// review has read the branch. Its call says whether the resolution needs a review of
// its own, and crew puts that verdict on the PR before the task goes on.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// needsJudging says whether the way a call settled c has to be judged before the task
// goes on to next. It has to when an automated review has read the branch, next isn't a
// review itself, and the branch holds more than git makes of the task's own work by
// itself. That's read from the branch, not from why crew came to the conflict, since a
// call that met no conflict may have added code too.
func (d driver) needsJudging(c worker.Conflict, next worker.Step) (bool, error) {
	if _, ok := next.(worker.Reviewing); ok {
		return false, nil
	}
	reviews, err := d.task.AutomatedReviews()
	if err != nil {
		return false, err
	}
	// As for what the next review reads (nextReviewRange), only the Claude reviewer's
	// report counts as a read of the branch.
	if !slices.ContainsFunc(reviews, func(r AutomatedReview) bool { return r.reported(reviewerClaude) }) {
		return false, nil
	}
	// Where the branch as it was isn't here to compare with, canJudge has it reviewed.
	return d.workChangedSince(string(c.Was)), nil
}

// reviewWhatCantBeJudged moves the task on to a review of its branch when this machine
// can't get the commits a judge would compare (canJudge). moved is whether it did. This is
// part of the step's work, since canJudge may fetch: what a driver does next is chosen by
// reading alone (nextWork).
func (d driver) reviewWhatCantBeJudged(p taskPlace, judging worker.JudgingResolution) (moved bool, err error) {
	// Read first, so a commit made after this is new to the next step.
	head, err := branchHead(d.task)
	if err != nil {
		return false, d.moveNotRecorded(judging, err)
	}
	can, err := d.canJudge(p.records, judging)
	if err != nil || can {
		return false, err
	}
	d.printf("%s: this machine can't get the commits a judge would compare, so a review reads the branch instead\n", d.task.ID())
	return true, d.ownMoveAt(head, judging, stepMove{moveNeedsReview, judging.NeedsReview(worker.ResolutionJudged{})}, "", nil)
}

// canJudge says whether this machine has the two commits the judge's diff compares: the
// branch as it was before the conflict, and as it was settled. Once a rebase is pushed,
// only the machine that made it still has the commits it replaced. A settled branch that
// isn't here comes from origin, which had it before the task came to this step
// (readResolved). When it doesn't, the branch was rewritten there since.
func (d driver) canJudge(records []Record, judging worker.JudgingResolution) (bool, error) {
	wt, settled := d.task.Worktree(), cameToStep(records).Stepped().Head
	if !hasCommit(wt, settled) {
		if err := d.fetch(); err != nil {
			return false, err
		}
	}
	return hasCommit(wt, settled) && hasCommit(wt, string(judging.Conflict.Was)), nil
}

// resolutionTold gives JudgingResolution's call all that settling the conflict
// changed, and nothing else of the branch: how the settled branch differs from what
// git makes of the task's work, as it was before, on the base it's on now. That shows
// a merge and a rebase alike, however many commits or calls settled it.
func resolutionTold(t Task, judging worker.JudgingResolution) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	head := cameToStep(records).Stepped().Head // where settling it left the branch
	wt := t.Worktree()
	was, err := workIn(t, wt, string(judging.Conflict.Was))
	if err != nil {
		return "", err
	}
	settled, err := workIn(t, wt, head)
	if err != nil {
		return "", err
	}
	replayed, err := was.replayOnto(wt, settled.since)
	if err != nil {
		return "", err
	}
	diff, err := git(wt, "diff", "--no-color", "--no-ext-diff", "--no-textconv", replayed.tree, head)
	if err != nil {
		return "", fmt.Errorf("crew couldn't read what settling the conflict changed: %w", err)
	}
	said := "git put the two sides together with no conflict."
	if replayed.conflicted {
		said = "The files in conflict, and what git said of them:\n\n<git>\n" + replayed.said + "\n</git>"
	}
	changed := "The settled branch is what git left, with nothing changed."
	if diff != "" {
		changed = "What settling it changed from there:\n\n<diff>\n" + diff + "\n</diff>"
	}
	return fmt.Sprintf("The base's side is at `%s`, and the task's side at `%s`.\n\n%s\n\n%s", settled.since, was.tip, said, changed), nil
}

// readJudged reads the return of step's call: whether the resolution needs a review.
func readJudged(step worker.JudgingResolution) reading {
	return readResult(checkJudged, func(got *returned, r worker.ResolutionJudged) {
		got.work = func(d driver, _ CallEnded) error {
			if err := d.branchOnOrigin(); err != nil {
				return err
			}
			records, err := d.task.Records()
			if err != nil {
				return err
			}
			return d.postVerdict(cameToStep(records).ID, r)
		}
		got.next = func(d driver) (stepMove, []Payload, error) {
			records, err := d.task.Records()
			if err != nil {
				return stepMove{}, nil, err
			}
			// When the branch's own work changed while the resolution was judged, crew can't
			// say who changed it, so it's reviewed whatever the verdict.
			if r.NeedsReview || d.committedAtStep(records) {
				return stepMove{moveNeedsReview, step.NeedsReview(r)}, nil, nil
			}
			return stepMove{moveNoReview, step.NoReview(r)}, nil, nil
		}
	})
}

// maxVerdictLength is how many characters a verdict's texts may take together: half
// of what GitHub takes, so the comment crew makes of them always fits.
const maxVerdictLength = maxBodyLength / 2

// checkJudged checks that a verdict says all that the PR is told.
func checkJudged(_ driver, _ []Record, r worker.ResolutionJudged) error {
	var errs []error
	refuse := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if strings.TrimSpace(r.Conflicts) == "" {
		refuse("it doesn't say what conflicted (conflicts)")
	}
	if strings.TrimSpace(r.Settled) == "" {
		refuse("it doesn't say how the conflict was settled (settled)")
	}
	if strings.TrimSpace(r.Why) == "" {
		refuse("it doesn't say why the resolution does or doesn't need a review (why)")
	}
	if length := utf8.RuneCountInString(r.Conflicts + r.Settled + r.Why); length > maxVerdictLength {
		refuse("its conflicts, settled and why are %d characters long together, and crew takes %d", length, maxVerdictLength)
	}
	return errors.Join(errs...)
}

// postVerdict puts r on the PR, or edits the comment it posted before a stop. entry is
// the ID of the record that sent the resolution to be judged, which tells its comment
// from those on the PR's other conflicts.
func (d driver) postVerdict(entry string, r worker.ResolutionJudged) error {
	onPR, me, err := d.readConversation()
	if err != nil {
		return err
	}
	marker := fmt.Sprintf("<!-- crew resolution: %s -->", entry)
	never, err := d.postComment(d.conversation(), markedComment(onPR, me, marker), commentBody(verdictComment(r), marker))
	if never != "" {
		// Within what checkJudged takes, only a locked conversation is never taken.
		return wait{"the PR", fmt.Sprintf("crew can't say on it how the conflict was settled: %s. Unlock it, and crew carries on", never)}
	}
	return err
}

// verdictComment is what the PR says of a settled conflict. Each of the verdict's texts
// is a paragraph of its own, since it may be a list. It speaks only of the resolution:
// a change made to the branch meanwhile may have it reviewed all the same.
func verdictComment(r worker.ResolutionJudged) string {
	review := "No."
	if r.NeedsReview {
		review = "Yes."
	}
	return fmt.Sprintf("## A conflict was settled after a review\n\n**What conflicted**\n\n%s\n\n**How it was settled**\n\n%s\n\n**Does the resolution need another review?** %s\n\n%s\n",
		strings.TrimSpace(r.Conflicts), strings.TrimSpace(r.Settled), review, strings.TrimSpace(r.Why))
}
