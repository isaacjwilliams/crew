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

// needsJudging says whether the way a call settled c is judged before the task goes
// on to then: an automated review has read the branch, then isn't another, and the
// branch holds more than git makes of the task's own work by itself. That's read from
// the branch, not from why crew came to the conflict, since a call that met no
// conflict may have added code too.
func (d driver) needsJudging(c worker.Conflict, then worker.Step) (bool, error) {
	if _, reviews := then.(worker.Reviewing); reviews {
		return false, nil
	}
	reviews, err := d.task.AutomatedReviews()
	if err != nil {
		return false, err
	}
	if !slices.ContainsFunc(reviews, func(r AutomatedReview) bool { return r.reported(reviewerClaude) }) {
		return false, nil
	}
	same, err := d.workUnchangedSince(string(c.Was))
	if err != nil {
		return false, fmt.Errorf("crew can't tell what settling the conflict changed: %w", err)
	}
	return !same, nil
}

// A settledConflict is one whose resolution JudgingResolution's call judges.
type settledConflict struct {
	id       string // the ID of the record that sent it to be judged
	conflict worker.Conflict
	head     string // where settling it left the branch
}

// conflictInHand is the one the task is at JudgingResolution for.
func conflictInHand(records []Record) (settledConflict, error) {
	before, came := cameToStep(records)
	if before.Stepped() != nil {
		step, err := before.Stepped().Load()
		if settled, ok := step.(worker.Settling); ok && err == nil {
			return settledConflict{came.ID, settled.ToSettle(), came.Stepped().Head}, nil
		}
	}
	return settledConflict{}, errors.New("crew can't tell which resolution to judge: its records don't have the task come from settling a conflict")
}

// resolutionTold gives JudgingResolution's call all that settling the conflict
// changed, and nothing else of the branch: how the settled branch differs from what
// git makes of the task's work, as it was before, on the base it's on now. That shows
// a merge and a rebase alike, however many commits or calls settled it.
func resolutionTold(t Task) (string, error) {
	records, err := t.Records()
	if err != nil {
		return "", err
	}
	r, err := conflictInHand(records)
	if err != nil {
		return "", err
	}
	wt := t.Worktree()
	was, err := workIn(t, wt, string(r.conflict.Was))
	if err != nil {
		return "", err
	}
	settled, err := workIn(t, wt, r.head)
	if err != nil {
		return "", err
	}
	replayed, err := was.replayOnto(wt, settled.since)
	if err != nil {
		return "", err
	}
	diff, err := git(wt, "diff", "--no-color", "--no-ext-diff", replayed.tree, r.head)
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
		// Worked out once, so the move is the one the PR was told of.
		var changed bool
		got.work = func(d driver, _ CallEnded) (err error) {
			changed, err = d.postVerdict(r)
			return err
		}
		got.next = func(driver) (stepMove, []Payload, error) {
			if r.NeedsReview || changed {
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

// postVerdict puts r on the PR once origin's branch holds the resolution, and edits
// the comment it posted before a stop. changed is whether the branch's own work
// changed while the resolution was judged. That's then reviewed whatever the verdict,
// since crew can't say who changed it.
func (d driver) postVerdict(r worker.ResolutionJudged) (changed bool, err error) {
	// First, since it can bring in a commit made on origin meanwhile.
	if err := d.branchOnOrigin(); err != nil {
		return false, err
	}
	records, err := d.task.Records()
	if err != nil {
		return false, err
	}
	judged, err := conflictInHand(records)
	if err != nil {
		return false, err
	}
	changed = d.committedAtStep(records)
	onPR, me, err := d.readConversation()
	if err != nil {
		return false, err
	}
	marker := fmt.Sprintf("<!-- crew resolution: %s -->", judged.id)
	never, err := d.postComment(d.conversation(), markedComment(onPR, me, marker), commentBody(verdictComment(r, changed), marker))
	if never != "" {
		// Within what checkJudged takes, only a locked conversation is never taken.
		return false, wait{"the PR", fmt.Sprintf("crew can't say on it how the conflict was settled: %s. Unlock it, and crew carries on", never)}
	}
	return changed, err
}

// verdictComment is what the PR says of a settled conflict.
func verdictComment(r worker.ResolutionJudged, changed bool) string {
	why := strings.TrimSpace(r.Why)
	review := "No. " + why
	switch {
	case r.NeedsReview:
		review = "Yes. " + why
	case changed:
		review = "Yes: the branch changed while the resolution was being judged, and no review has read that. The resolution itself doesn't need one. " + why
	}
	return fmt.Sprintf("## A conflict was settled after a review\n\n**What conflicted:** %s\n\n**How it was settled:** %s\n\n**Does it need another review?** %s\n",
		strings.TrimSpace(r.Conflicts), strings.TrimSpace(r.Settled), review)
}
