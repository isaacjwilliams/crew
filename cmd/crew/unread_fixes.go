package main

// The fixes no automated review has read, which a hand-over names to the user: what the
// branch holds that no review of the PR read, less what was made for CI or for comments,
// or to bring the branch up to its base.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// An unreadPlace is where a hand-over names the fixes no review has read.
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

// unreadFixes are the fixes on the PR that no automated review has read.
type unreadFixes struct {
	review int // the last review's number
	fixes  []unreadFix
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

// An unreadFix is a commit no review has read, with the findings it fixed.
type unreadFix struct {
	commit, subject string
	findings        []string
}

// unreadIn are the fixes on t's branch that no automated review of its PR has read. A
// review that no reviewer finished read nothing, so the one before it is the last. A PR
// no review has read has none of these: all of it is unread. Nor has a task the driver
// never ran, which has no step on record to say what each commit was made for.
//
// Once crew cleanup has removed the branch, only the diagnosis is left to tell.
func unreadIn(t Task, records []Record) (unreadFixes, error) {
	reviews := map[string]AutomatedReview{} // by the review's record
	for _, r := range wholeReviews(records) {
		reviews[r.ID] = r.judged()
	}
	var last AutomatedReview
	var unread unreadFixes
	driven, stayed := false, []stay(nil) // the steps since the last review
	ordered := inOrder(records)
	for i, r := range ordered {
		if review, ok := reviews[r.ID]; ok && !review.noneReported() {
			last, unread, stayed = review, unreadFixes{review: review.Number}, nil
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		driven = true
		if s.Move == moveOutOfBudget { // the call it ends returned the diagnosis, which is kept nowhere else
			addressed, _, _ := lastResult[worker.ReviewAddressed](ordered[:i], worker.AddressingReview{})
			unread.diagnosis = addressed.Diagnosis
		}
		if len(stayed) > 0 {
			stayed[len(stayed)-1].left = s.Head
		}
		stayed = append(stayed, stay{at: s, entered: s.Head})
	}
	if unread.review == 0 || !driven {
		return unreadFixes{}, nil
	}
	if t.Worktree() == "" {
		return unread, nil
	}
	head, err := branchHead(t)
	if err != nil {
		return unreadFixes{}, fmt.Errorf("crew couldn't read %s's branch: %w", t.ID(), err)
	}
	if len(stayed) > 0 {
		stayed[len(stayed)-1].left = head
	}
	unread.rebased = !isAncestor(t.Worktree(), last.Head, head)

	read, unrecorded := patchesRead(records)
	patches, err := ownPatches(t, head, "--no-merges") // a merge brings the branch up to its base
	if err != nil {
		return unreadFixes{}, err
	}
	elsewhere, err := madeForCIOrComments(t, stayed)
	if err != nil {
		return unreadFixes{}, err
	}
	var left []Patch
	for _, p := range patchesNotIn(elsewhere, patchesNotIn(read, patches)) {
		// What came after the last review is unread whatever the earlier ones read.
		if unrecorded > 0 && (unread.rebased || isAncestor(t.Worktree(), p.Commit, last.Head)) {
			unread.unrecorded = unrecorded
			continue
		}
		left = append(left, p)
	}
	unread.fixes, err = fixesOf(t, left, recordedReviews(records))
	return unread, err
}

// A stay is the task's time at a step: the branch's head as it entered, and as it left.
type stay struct {
	at            *Stepped
	entered, left string
}

// madeForCIOrComments are the patches the branch gained while the task was at a step whose
// work goes to the user without a review, by design. A head this clone lacks, as it can
// after a rebase on another host, leaves nothing to compare: what was made then is named
// with the rest, since no review has read it either.
func madeForCIOrComments(t Task, stayed []stay) ([]Patch, error) {
	var made []Patch
	for _, s := range stayed {
		step, err := s.at.Load()
		if err != nil || !skipsReview(step) || !hasCommit(t.Worktree(), s.entered) || !hasCommit(t.Worktree(), s.left) {
			continue
		}
		before, err := ownPatches(t, s.entered)
		if err != nil {
			return nil, err
		}
		after, err := ownPatches(t, s.left)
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

// fixesOf are the commits of patches, each with the findings of reviews it fixed. A
// finding's outcome names the commit as it was when it was made, so they're matched by
// what they change.
func fixesOf(t Task, patches []Patch, reviews []AutomatedReview) ([]unreadFix, error) {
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
	var fixes []unreadFix
	for _, p := range patches {
		subject, err := git(t.Worktree(), "show", "-s", "--format=%s", p.Commit)
		if err != nil {
			return nil, fmt.Errorf("crew couldn't read commit %s: %w", p.Commit, err)
		}
		fixes = append(fixes, unreadFix{p.Commit, subject, findings[p.ID]})
	}
	return fixes, nil
}

const (
	unreadHeading    = "What automated review may not have read"
	diagnosisHeading = "Why review didn't settle"
)

// any says whether there's something to tell the user: a diagnosis is, even when no fix
// is left on the branch.
func (u unreadFixes) any() bool {
	return len(u.fixes) > 0 || u.diagnosis != "" || u.unrecorded > 0
}

// intro begins the list of the fixes. With none to list it introduces the diagnosis, or
// is empty when crew doesn't know what's been read.
func (u unreadFixes) intro() string {
	these, listed := "these commits as they are now", "they're"
	switch {
	case len(u.fixes) == 0 && u.unrecorded > 0:
		return ""
	case len(u.fixes) == 0:
		return fmt.Sprintf("No automated review has read what was done after review %d, the last one to finish.", u.review)
	case len(u.fixes) == 1:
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
func (u unreadFixes) unknown() string {
	if u.unrecorded == 0 {
		return ""
	}
	return fmt.Sprintf("Whether automated review has read the rest of this PR isn't known: review %d was recorded before crew kept what each one reads.", u.unrecorded)
}

// lines name each fix: its commit, without its ID after a rebase, and the findings it
// fixed.
func (u unreadFixes) lines() []string {
	var lines []string
	for _, f := range u.fixes {
		line := f.subject
		if !u.rebased {
			line = shortSHA(f.commit) + " " + line
		}
		lines = append(lines, withWhy(line, strings.Join(f.findings, "; ")))
	}
	return lines
}

// markdown tells of the fixes on the PR and in crew show, which each put a heading
// above it. The diagnosis is quoted, so no Markdown in it changes how the rest reads.
func (u unreadFixes) markdown() string {
	parts := []string{u.intro()}
	if len(u.fixes) > 0 {
		parts = append(parts, "- "+strings.Join(u.lines(), "\n- "))
	}
	parts = append(parts, u.unknown())
	if u.diagnosis != "" {
		parts = append(parts, "**"+diagnosisHeading+"**", blockquote(strings.TrimSpace(u.diagnosis)))
	}
	return joinSaid(parts, "\n\n")
}

// news tells the lead of the fixes, on one line.
func (u unreadFixes) news() string {
	parts := []string{u.intro()}
	if len(u.fixes) > 0 {
		parts = append(parts, strings.Join(u.lines(), "; ")+".")
	}
	parts = append(parts, u.unknown())
	if u.diagnosis != "" {
		parts = append(parts, diagnosisHeading+": "+u.diagnosis)
	}
	return oneLine(joinSaid(parts, " "))
}

// joinSaid joins the parts that say something.
func joinSaid(parts []string, sep string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), sep)
}

func init() { registerView("## "+unreadHeading, withUnreadFixes) }

// withUnreadFixes shows the fixes no review has read, just before the Log.
func withUnreadFixes(t Task, ls []string) []string {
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
