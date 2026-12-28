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
	// unrecorded is a review whose record doesn't say what it read, when that leaves crew
	// not knowing whether some of the branch's other commits have been read.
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
// The task's own work comes after starts too, the commits a restack has moved it onto that
// aren't on record yet.
//
// Once crew cleanup has removed the branch, only the diagnosis is left to tell.
func unreadIn(t Task, records []Record, starts ...string) (unreadWork, error) {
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

	revs := []string{head, "--no-merges"} // a merge brings the branch up to its base
	for _, start := range starts {
		revs = append(revs, "^"+start)
	}
	own, err := ownPatches(t, revs...)
	if err != nil {
		return unreadWork{}, err
	}
	read, unrecorded := patchesRead(records)
	notRead := patchesNotIn(read, own)
	if len(notRead) == 0 {
		return unread, nil
	}
	forCIOrComments, err := madeForCIOrComments(t, since.steps, head, own)
	if err != nil {
		return unreadWork{}, err
	}
	var toName []Patch
	for _, p := range notRead {
		if forCIOrComments[p.Commit] {
			continue
		}
		// What came after the last review is unread whatever the earlier ones read.
		if unrecorded > 0 && (unread.rebased || isAncestor(t.Worktree(), p.Commit, since.review.Head)) {
			unread.unrecorded = unrecorded
			continue
		}
		toName = append(toName, p)
	}
	unread.commits, err = withFindingsFixed(t, toName, own, recordedReviews(records))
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

// madeForCIOrComments says which of the branch's commits (own) were made at a step that
// works on red CI or on comments. That work goes to the user without a review, by design.
//
// A step's commits are those the branch gained between its Head and the next step's, or
// head for the last. Some can't be told: crew may not load the step, or this clone may lack
// one of those heads after a rebase on another host. They're named as unread, which they are.
func madeForCIOrComments(t Task, steps []*Stepped, head string, own []Patch) (map[string]bool, error) {
	made := map[string]bool{}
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
		now := counterparts(after, own)
		for _, p := range patchesNotIn(before, after) {
			if commit, ok := now[p.Commit]; ok {
				made[commit] = true
			}
		}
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
	case worker.Stopped:
		return skipsReview(s.Then)
	}
	return false
}

// withFindingsFixed are the commits of patches, each with the findings of reviews it fixed. A
// finding's outcome names the commit as it was when it was made, and own, the branch's
// commits, holds it as it is now.
func withFindingsFixed(t Task, patches, own []Patch, reviews []AutomatedReview) ([]unreadCommit, error) {
	now := map[string]string{}        // the commit on the branch, or "" if it's gone, by the one an outcome names
	findings := map[string][]string{} // by the commit on the branch
	for _, review := range reviews {
		for _, f := range review.Findings {
			for _, c := range f.Outcome.Commits {
				fix := string(c)
				if _, looked := now[fix]; !looked && hasCommit(t.Worktree(), fix) {
					then, err := ownPatches(t, fix) // the branch as it was when the fix was made
					if err != nil {
						return nil, err
					}
					now[fix] = counterparts(then, own)[fix]
				}
				findings[now[fix]] = append(findings[now[fix]], f.titleWithSeverity())
			}
		}
	}
	var commits []unreadCommit
	for _, p := range patches {
		subject, err := git(t.Worktree(), "show", "-s", "--format=%s", p.Commit)
		if err != nil {
			return nil, fmt.Errorf("crew couldn't read commit %s: %w", p.Commit, err)
		}
		commits = append(commits, unreadCommit{p.Commit, subject, findings[p.Commit]})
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
	return fmt.Sprintf("Whether automated review has read %s of this PR isn't known: the record of review %d doesn't say what it read.", these, u.unrecorded)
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
