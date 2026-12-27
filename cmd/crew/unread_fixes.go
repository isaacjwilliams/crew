package main

// The fixes no automated review has read, which a hand-over names to the user: those
// made after the last review of the PR, before the task was handed over.

import (
	"fmt"
	"slices"
	"strings"

	"github.com/isaacjwilliams/crew/cmd/crew/worker"
)

// recordsCommits says whether crew keeps the commits made in step on the move out of
// it, for a hand-over to name while no review has read them. Someone may commit at any
// step, one that only checks the work or waits for an answer included, so it's every
// step but those whose commits the user hears of another way.
func recordsCommits(step worker.Step) bool {
	switch s := step.(type) {
	case worker.FixingCI, worker.Answering:
		return false // they go to the user without a review by design
	case worker.WithUser:
		return false // the user has the PR
	case worker.MergingBase, worker.Restacking, worker.Retargeting, worker.Resolving, worker.ResolvingRestack:
		return false // they bring the branch up to its base, and JudgingResolution tells of a resolution
	case worker.Blocked:
		return recordsCommits(s.Then)
	case worker.BaseQuestion:
		return recordsCommits(s.Then)
	case worker.Stopped:
		return recordsCommits(s.Then)
	}
	return true
}

// committedIn are the commits made in the step the task is in that no review it ran has
// read, up to head, the branch's now, oldest first. There are none when they left the
// branch's own work as it was, as a clean merge of its base does, since that leaves
// nothing to read. Nor are there any to list when this clone lacks the head they start
// from, as it can on another host.
func (d driver) committedIn(records []Record, head string) ([]SteppedCommit, error) {
	wt, since := d.task.Worktree(), readOrEntered(records)
	if !gitOK(wt, "cat-file", "-e", since+"^{commit}") {
		d.warn("crew can't list the commits made since %s: this clone lacks it", shortSHA(since))
		return nil, nil
	}
	if same, err := d.workUnchangedSince(since); err == nil && same {
		return nil, nil
	}
	// A rebase crew made in the step rewrote the commits from before it, which aren't the
	// step's. So go back from head: where a rebase made the commits below, go on from the
	// ones it was made from.
	var commits []SteppedCommit
	for _, restack := range slices.Backward(items(records, kindRestack)) {
		if isAncestor(wt, since, head) {
			break
		}
		made := rebasedCommit(restack)
		if !isAncestor(wt, made, head) || isAncestor(wt, made, since) {
			continue // it was given up, or made before the step
		}
		after, err := d.ownCommits(made, head)
		if err != nil {
			return nil, err
		}
		commits, head = append(after, commits...), restack.Record.Restack().From
	}
	first, err := d.ownCommits(since, head)
	return append(first, commits...), err
}

// readOrEntered is the head the step the task is in was entered at, or the one a review
// has read since.
func readOrEntered(records []Record) string {
	for _, r := range slices.Backward(inOrder(records)) {
		if review := r.AutomatedReview(); review != nil && !review.noneReported() {
			return review.Head
		}
		if r.Stepped() != nil {
			return r.Stepped().Head
		}
	}
	return ""
}

// ownCommits are the branch's own commits after since, up to head, oldest first:
// those it doesn't have from its base.
func (d driver) ownCommits(since, head string) ([]SteppedCommit, error) {
	wt := d.task.Worktree()
	out, err := git(wt, "log", "--reverse", "--format=%H%x00%s", since+".."+head)
	if err != nil {
		return nil, fmt.Errorf("crew couldn't list the commits made since %s: %w", since, err)
	}
	var commits []SteppedCommit
	for line := range strings.Lines(out) {
		sha, subject, _ := strings.Cut(strings.TrimRight(line, "\n"), "\x00")
		if !heldByBase(d.task, wt, sha) {
			commits = append(commits, SteppedCommit{sha, subject})
		}
	}
	return commits, nil
}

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

// unreadFixes are the fixes made since the PR's last automated review.
type unreadFixes struct {
	review int // the last review's number
	fixes  []unreadFix
	// diagnosis is why review didn't settle, when the last review's pass ran out of
	// budget while still fixing.
	diagnosis string
	// noIDs is why the fixes are listed without their commits' IDs, if they are.
	noIDs string
}

// An unreadFix is a commit no review has read, and what it was for, if crew knows.
type unreadFix struct {
	SteppedCommit
	purposes []string
}

// unreadIn are the fixes that records say no automated review of t's PR has read. A
// review that no reviewer finished read nothing, so the one before it is the last. A
// PR no review has read has none of these: all of it is unread.
func unreadIn(t Task, records []Record) unreadFixes {
	reviews := map[string]AutomatedReview{} // by the review's record
	fixedFor := map[string][]string{}       // the findings each commit fixed, by its full SHA (branchHas)
	for _, r := range wholeReviews(records) {
		review := r.judged()
		reviews[r.ID] = review
		for _, f := range review.Findings {
			for _, c := range f.Outcome.Commits {
				fixedFor[string(c)] = append(fixedFor[string(c)], f.titleWithSeverity())
			}
		}
	}
	var last AutomatedReview
	var unread unreadFixes
	working := ""     // the step the task was last at, but for a wait: a commit made while it waits is for that step too
	beforeChecks := 0 // how many fixes there were when checks last failed
	ordered := inOrder(records)
	for i, r := range ordered {
		if review, ok := reviews[r.ID]; ok && !review.noneReported() {
			last, unread, beforeChecks = review, unreadFixes{review: review.Number}, 0
		}
		s := r.Stepped()
		if s == nil {
			continue
		}
		if unread.review > 0 {
			for _, c := range s.Commits {
				unread.fixes = append(unread.fixes, unreadFix{c, whatFor(working, fixedFor[c.Commit])})
			}
		}
		switch s.Move {
		case moveSomeFailed:
			beforeChecks = len(unread.fixes)
		case moveFixedOutsideCode: // the commits since then left the branch's own work as it was, so there's nothing to read
			unread.fixes = unread.fixes[:beforeChecks]
		case moveOutOfBudget: // the call it ends returned the diagnosis, which is kept nowhere else
			addressed, _, _ := lastResult[worker.ReviewAddressed](ordered[:i], worker.AddressingReview{})
			unread.diagnosis = addressed.Diagnosis
		}
		if !isWait(s.Step) {
			working = s.Step
		}
	}
	if !unread.any() {
		return unreadFixes{}
	}
	unread.noIDs = whyNoIDs(t, last.Head, unread.fixes)
	return unread
}

// whyNoIDs says why the commit IDs of fixes, made after the head the last review read,
// may lead nowhere on t's PR. It's empty when the branch here still holds them all.
func whyNoIDs(t Task, reviewed string, fixes []unreadFix) string {
	head, err := branchHead(t)
	if err != nil { // as after crew cleanup
		return "This machine no longer has the branch"
	}
	lacks := func(commit string) bool { return !isAncestor(t.Worktree(), commit, head) }
	if lacks(reviewed) || slices.ContainsFunc(fixes, func(f unreadFix) bool { return lacks(f.Commit) }) {
		return "The branch has been rebased since"
	}
	return ""
}

// isWait says whether the step with this name does no work: the task waits there for an
// answer or a release, and then goes on with the step it was at.
func isWait(step string) bool {
	switch step {
	case worker.Blocked{}.Name(), worker.BaseQuestion{}.Name(), worker.Stopped{}.Name():
		return true
	}
	return false
}

// whatFor is what a commit made in the step with this name was for, given the
// findings it fixed.
func whatFor(step string, findings []string) []string {
	switch step {
	case worker.FixingEvidence{}.Name():
		return []string{"for a check that failed"}
	case worker.AddressingSecurity{}.Name():
		return []string{"for the security review"}
	}
	return findings
}

const (
	unreadHeading    = "No automated review read"
	diagnosisHeading = "Why review didn't settle"
)

// any says whether there's something to tell the user: a diagnosis is, even when crew
// couldn't list the fixes it came with (committedIn).
func (u unreadFixes) any() bool { return len(u.fixes) > 0 || u.diagnosis != "" }

// intro begins the list of the fixes.
func (u unreadFixes) intro() string {
	if len(u.fixes) == 0 {
		return fmt.Sprintf("No automated review has read what was done after review %d, the last one to finish.", u.review)
	}
	these, listed := "these fixes", "they're"
	if len(u.fixes) == 1 {
		these, listed = "this fix", "it's"
	}
	intro := fmt.Sprintf("No automated review has read %s, made after review %d, the last one to finish.", these, u.review)
	if u.noIDs != "" {
		intro += fmt.Sprintf(" %s, so %s listed without a commit ID.", u.noIDs, listed)
	}
	return intro
}

// lines name each fix: its commit, with its ID unless noIDs says why not, and what it
// was for.
func (u unreadFixes) lines() []string {
	var lines []string
	for _, f := range u.fixes {
		line := f.Subject
		if u.noIDs == "" {
			line = shortSHA(f.Commit) + " " + line
		}
		lines = append(lines, withWhy(line, strings.Join(f.purposes, "; ")))
	}
	return lines
}

// markdown tells of the fixes on the PR and in crew show, which each put a heading
// above it. The diagnosis is quoted, so no Markdown in it changes how the rest reads.
func (u unreadFixes) markdown() string {
	text := u.intro()
	if len(u.fixes) > 0 {
		text += "\n\n- " + strings.Join(u.lines(), "\n- ")
	}
	if u.diagnosis != "" {
		text += "\n\n**" + diagnosisHeading + "**\n\n" + blockquote(strings.TrimSpace(u.diagnosis))
	}
	return text
}

// news tells the lead of the fixes, on one line.
func (u unreadFixes) news() string {
	text := u.intro()
	if len(u.fixes) > 0 {
		text += " " + strings.Join(u.lines(), "; ") + "."
	}
	if u.diagnosis != "" {
		text += " " + diagnosisHeading + ": " + u.diagnosis
	}
	return oneLine(text)
}

func init() { registerView("## "+unreadHeading, withUnreadFixes) }

// withUnreadFixes shows the fixes no review has read, just before the Log.
func withUnreadFixes(t Task, ls []string) []string {
	records, err := t.Records()
	if err != nil {
		return ls // questionsNote says crew can't read them
	}
	unread := unreadIn(t, records)
	if !unread.any() {
		return ls
	}
	return withRecorded(ls, "## "+unreadHeading, strings.Split(unread.markdown(), "\n"), "")
}
