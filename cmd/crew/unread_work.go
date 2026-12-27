package main

// The commits no automated review has read, which a hand-over names to the user: what the
// branch holds that no review of the PR read, less what was made for CI or for comments,
// or to bring the branch up to its base.

import (
	"fmt"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// An unreadPlace is where a hand-over names the commits no review has read.
type unreadPlace int

const (
	inPRBody unreadPlace = iota
	inSummary
	inLeadsNews
)

// unreadPlaceFor is that place in p. A project that follows its repo's own PR
// conventions keeps them out of the body, where they'd look foreign. They go in the
// last pass's summary then, or to the lead when the project wants no summary.
func unreadPlaceFor(p *Project) unreadPlace {
	switch {
	case !p.FollowsRepoPRConventions():
		return inPRBody
	case p.PostsReviewSummary():
		return inSummary
	}
	return inLeadsNews
}

// unreadWork is what a hand-over tells of the work no automated review has read.
type unreadWork struct {
	review  int // the last review's number
	commits []unreadCommit
	// unrecorded is a review recorded before crew kept what each one reads, when that
	// leaves crew not knowing whether some of the branch's other commits have been read.
	unrecorded int
	// diagnosis is why review didn't settle, when the last review's pass ran out of
	// budget while still fixing.
	diagnosis string
	// rebased: the branch no longer holds the head the last review read, so no commit
	// is named by its ID.
	rebased bool
}

// An unreadCommit is a commit no review has read, with the findings it fixed.
type unreadCommit struct {
	commit, subject string
	findings        []string
}

// unreadIn is the work on t's branch that no automated review of its PR has read. A
// review that no reviewer finished read nothing, so the one before it is the last. A PR
// no review has read has nothing to tell apart: all of it is unread. Nor has a task the driver
// never ran, which has no step on record to say what each commit was made for.
//
// Once crew cleanup has removed the branch, only the diagnosis is left to tell.
func unreadIn(t Task, records []Record) (unreadWork, error) {
	since, ok := sinceLastReview(records)
	if !ok {
		return unreadWork{}, nil
	}
	unread := unreadWork{review: since.review.Number, diagnosis: since.diagnosis}
	if t.Worktree() == "" {
		return unread, nil
	}
	head, err := branchHead(t)
	if err != nil {
		return unreadWork{}, fmt.Errorf("crew couldn't read %s's branch: %w", t.ID(), err)
	}
	unread.rebased = !isAncestor(t.Worktree(), since.review.Head, head)

	own, err := ownPatches(t, head, "--no-merges") // a merge brings the branch up to its base
	if err != nil {
		return unreadWork{}, err
	}
	read, unrecorded := patchesRead(records)
	notRead := patchesNotIn(read, own)
	if len(notRead) == 0 {
		return unread, nil
	}
	forCIOrComments, err := madeForCIOrComments(t, since.steps, head)
	if err != nil {
		return unreadWork{}, err
	}
	var toName []Patch
	for _, p := range patchesNotIn(forCIOrComments, notRead) {
		// What came after the last review is unread whatever the earlier ones read.
		if unrecorded > 0 && (unread.rebased || isAncestor(t.Worktree(), p.Commit, since.review.Head)) {
			unread.unrecorded = unrecorded
			continue
		}
		toName = append(toName, p)
	}
	unread.commits, err = withFindingsFixed(t, toName, recordedReviews(records))
	return unread, err
}

// A sinceReview is the last review that finished, and what's on record since.
type sinceReview struct {
	review AutomatedReview
	steps  []*Stepped
	// diagnosis is why review didn't settle, when the review's pass ran out of budget.
	diagnosis string
}

// sinceLastReview is false when no review has finished, or the driver never ran the task.
func sinceLastReview(records []Record) (since sinceReview, ok bool) {
	reviews := map[string]AutomatedReview{} // by the review's record
	for _, r := range wholeReviews(records) {
		reviews[r.ID] = r.judged()
	}
	driven := false
	ordered := inOrder(records)
	for i, r := range ordered {
		if review, ok := reviews[r.ID]; ok && !review.noneReported() {
			since = sinceReview{review: review}
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		driven = true
		since.steps = append(since.steps, s)
		if s.Move == moveOutOfBudget { // the call it ends returned the diagnosis, which is kept nowhere else
			addressed, _, _ := lastResult[worker.ReviewAddressed](ordered[:i], worker.AddressingReview{})
			since.diagnosis = addressed.Diagnosis
		}
	}
	return since, driven && since.review.Number > 0
}

// madeForCIOrComments are the patches the branch gained at those of steps whose work goes
// to the user without a review, by design. The branch was at a step's Head as it began and
// at the next one's as it ended, or at head for the last. When crew can't load the step, or
// this clone lacks one of those heads, as it can after a rebase on another host, what was
// made then is named with the rest: no review has read it either.
func madeForCIOrComments(t Task, steps []*Stepped, head string) ([]Patch, error) {
	var made []Patch
	for i, s := range steps {
		began, ended := s.Head, head
		if i+1 < len(steps) {
			ended = steps[i+1].Head
		}
		step, err := s.Load()
		if err != nil || !skipsReview(step) || began == ended || !hasCommit(t.Worktree(), began) || !hasCommit(t.Worktree(), ended) {
			continue
		}
		before, err := ownPatches(t, began)
		if err != nil {
			return nil, err
		}
		after, err := ownPatches(t, ended)
		if err != nil {
			return nil, err
		}
		made = append(made, patchesNotIn(before, after)...)
	}
	return made, nil
}

// skipsReview says whether what's committed at step goes to the user without a review: it
// works on red CI or on comments, or waits to go on with that.
func skipsReview(step worker.Step) bool {
	switch s := step.(type) {
	case worker.FixingCI, worker.Answering:
		return true
	case worker.Blocked:
		return skipsReview(s.Then)
	case worker.BaseQuestion:
		return skipsReview(s.Then)
	case worker.Stopped:
		return skipsReview(s.Then)
	}
	return false
}

// withFindingsFixed are the commits of patches, each with the findings of reviews it fixed. A
// finding's outcome names the commit as it was when it was made, so they're matched by
// what they change.
func withFindingsFixed(t Task, patches []Patch, reviews []AutomatedReview) ([]unreadCommit, error) {
	fixedBy := map[string][]string{} // the findings, by the full SHA of the commit that fixed them
	var named []string
	for _, review := range reviews {
		for _, f := range review.Findings {
			for _, c := range f.Outcome.Commits {
				fixedBy[string(c)] = append(fixedBy[string(c)], f.titleWithSeverity())
				named = append(named, string(c))
			}
		}
	}
	findings := map[string][]string{} // by what fixed them
	if len(named) > 0 {
		fixing, err := patchesOf(t.Worktree(), append([]string{"--no-walk", "--ignore-missing"}, named...)...)
		if err != nil {
			return nil, err
		}
		for _, p := range fixing {
			findings[p.ID] = append(findings[p.ID], fixedBy[p.Commit]...)
		}
	}
	var commits []unreadCommit
	for _, p := range patches {
		subject, err := git(t.Worktree(), "show", "-s", "--format=%s", p.Commit)
		if err != nil {
			return nil, fmt.Errorf("crew couldn't read commit %s: %w", p.Commit, err)
		}
		commits = append(commits, unreadCommit{p.Commit, subject, findings[p.ID]})
	}
	return commits, nil
}

const (
	unreadHeading    = "What automated review may not have read"
	diagnosisHeading = "Why review didn't settle"
)

// any says whether there's something to tell the user: a diagnosis is, even when no
// commit is left to name.
func (u unreadWork) any() bool {
	return len(u.commits) > 0 || u.diagnosis != "" || u.unrecorded > 0
}

// intro begins the list of the commits. With none to list it introduces the diagnosis, or
// is empty when crew doesn't know what's been read.
func (u unreadWork) intro() string {
	these, listed := "these commits as they are now", "they're"
	switch {
	case len(u.commits) == 0 && u.unrecorded > 0:
		return ""
	case len(u.commits) == 0:
		return fmt.Sprintf("No automated review has read what was done after review %d, the last one to finish.", u.review)
	case len(u.commits) == 1:
		these, listed = "this commit as it is now", "it's"
	}
	intro := fmt.Sprintf("No automated review has read %s. Review %d was the last one to finish.", these, u.review)
	if u.rebased {
		intro += fmt.Sprintf(" The branch has been rebased since, so %s listed without a commit ID.", listed)
	}
	return intro
}

// unknown says that crew can't tell whether the commits it doesn't list have been read,
// when it can't.
func (u unreadWork) unknown() string {
	if u.unrecorded == 0 {
		return ""
	}
	these := "all"
	if len(u.commits) > 0 {
		these = "the rest"
	}
	return fmt.Sprintf("Whether automated review has read %s of this PR isn't known: review %d was recorded before crew kept what each one reads.", these, u.unrecorded)
}

// lines name each commit, without its ID after a rebase, and the findings it fixed.
func (u unreadWork) lines() []string {
	var lines []string
	for _, c := range u.commits {
		line := c.subject
		if !u.rebased {
			line = shortSHA(c.commit) + " " + line
		}
		lines = append(lines, withWhy(line, strings.Join(c.findings, "; ")))
	}
	return lines
}

// markdown tells of the commits on the PR and in crew show, which each put a heading
// above it. The diagnosis is quoted, so no Markdown in it changes how the rest reads.
func (u unreadWork) markdown() string {
	parts := []string{u.intro()}
	if len(u.commits) > 0 {
		parts = append(parts, "- "+strings.Join(u.lines(), "\n- "))
	}
	parts = append(parts, u.unknown())
	if u.diagnosis != "" {
		parts = append(parts, "**"+diagnosisHeading+"**", blockquote(strings.TrimSpace(u.diagnosis)))
	}
	return joinSaid(parts, "\n\n")
}

// news tells the lead of the commits, on one line.
func (u unreadWork) news() string {
	parts := []string{u.intro()}
	if len(u.commits) > 0 {
		parts = append(parts, strings.Join(u.lines(), "; ")+".")
	}
	parts = append(parts, u.unknown())
	if u.diagnosis != "" {
		parts = append(parts, diagnosisHeading+": "+u.diagnosis)
	}
	return oneLine(sentences(parts...))
}

func init() { registerView("## "+unreadHeading, withUnreadWork) }

// withUnreadWork shows the commits no review has read, just before the Log.
func withUnreadWork(t Task, ls []string) []string {
	records, err := t.Records()
	if err != nil {
		return ls // questionsNote says crew can't read them
	}
	unread, err := unreadIn(t, records)
	switch {
	case err != nil:
		return withRecorded(ls, "## "+unreadHeading, []string{err.Error()}, "")
	case !unread.any():
		return ls
	}
	return withRecorded(ls, "## "+unreadHeading, strings.Split(unread.markdown(), "\n"), "")
}
